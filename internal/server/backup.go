package server

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/pki"
)

// This file saves all that a server knows in one file, and makes a server from
// such a file again. People's workspaces are not part of it, since they are on
// the machines.

// Snapshot says what a backup holds. It comes first in the file.
type Snapshot struct {
	Format   int       `json:"format"`
	Version  string    `json:"version"`  // Of the CompuFab that made it.
	Database int       `json:"database"` // How many migrations it has seen.
	At       time.Time `json:"at"`
}

const backupFormat = 1

const (
	upgradeCopy  = "before-upgrade.db" // The database as it was before the last upgrade.
	replacedCopy = "replaced.db"       // The one that was there before another was restored.
)

// stoppable makes a long copy end with its context.
type stoppable struct {
	ctx context.Context
	r   io.Reader
	w   io.Writer
}

func (s stoppable) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.r.Read(p)
}

func (s stoppable) Write(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.w.Write(p)
}

// Backup writes everything in dir to w. The server may be running.
func Backup(ctx context.Context, dir string, w io.Writer, version string, outputs bool) error {
	if _, err := loadCA(dir); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// The database goes first. All files that it speaks of exist by then. Only
	// what is too old to keep may be deleted before it is copied.
	at, db := time.Now().UTC(), filepath.Join(tmp, "cfab.db")
	v, err := copyDatabase(filepath.Join(dir, "cfab.db"), db)
	if err != nil {
		return err
	}
	z, err := gzip.NewWriterLevel(stoppable{ctx: ctx, w: w}, gzip.BestSpeed)
	if err != nil {
		return err
	}
	out := tar.NewWriter(z)
	info, _ := json.Marshal(Snapshot{backupFormat, version, v, at})
	header := func(name string, size int64, at time.Time) error {
		return out.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: at, Format: tar.FormatPAX})
	}
	if err := header("backup.json", int64(len(info)), at); err != nil {
		return err
	}
	if _, err := out.Write(info); err != nil {
		return err
	}
	add := func(name, file string) error {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if err := header(name, st.Size(), st.ModTime()); err != nil {
			return err
		}
		_, err = io.CopyN(out, f, st.Size()) // A log may be growing.
		return err
	}
	if err := errors.Join(add("cfab.db", db), add("ca.pem", filepath.Join(dir, "ca.pem"))); err != nil {
		return err
	}
	needed, err := needsFiles(db)
	if err != nil {
		return err
	}
	for _, kind := range filesOfRuns {
		files, err := os.ReadDir(filepath.Join(dir, kind))
		if errors.Is(err, os.ErrNotExist) || kind == "outputs" && !outputs {
			continue
		} else if err != nil {
			return err
		}
		for _, f := range files {
			if !f.Type().IsRegular() || strings.HasSuffix(f.Name(), ".part") {
				continue
			}
			if kind == "uploads" && !outputs && !needed[strings.TrimSuffix(f.Name(), ".tar")] {
				continue
			}
			if err := add(kind+"/"+f.Name(), filepath.Join(dir, kind, f.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return errors.Join(out.Close(), z.Close())
}

// needsFiles lists the uploads that unfinished runs in a database still need.
func needsFiles(file string) (map[string]bool, error) {
	db, err := openDatabase(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT coalesce(json_extract(spec, '$.upload'), '') FROM runs WHERE ` + active)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// copyDatabase makes a consistent copy of a database that may be in use, and
// returns its version.
func copyDatabase(from, to string) (v int, err error) {
	if _, err := os.Stat(from); err != nil { // Or it would be made.
		return 0, err
	}
	db, err := openDatabase(from)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return 0, err
	}
	if _, err := db.Exec(`VACUUM INTO ?`, to); err != nil {
		return 0, fmt.Errorf("copying the database: %w", err)
	}
	f, err := os.OpenFile(to, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	return v, errors.Join(f.Chmod(0o600), f.Sync(), f.Close())
}

// Restored says what came of a restore.
type Restored struct {
	Snapshot
	Ended    int    // Runs that were waiting, and were not started again.
	Replaced string // The file that has the database that was there before, if any.
}

// Restore makes a server in dir, which must be empty, from a backup. Given a
// database instead, such as the copy that is made before each upgrade, it puts
// that into the server that is there. If keepQueue is set, runs that were
// waiting go on waiting, even though they may have run since.
func Restore(ctx context.Context, dir string, src *os.File, keepQueue bool) (Restored, error) {
	in := bufio.NewReader(stoppable{ctx: ctx, r: src})
	if start, _ := in.Peek(16); string(start) == "SQLite format 3\x00" {
		st, err := src.Stat()
		if err != nil {
			return Restored{}, err
		}
		return restoreDatabase(dir, in, st.ModTime(), keepQueue)
	}
	return restoreAll(dir, in, keepQueue)
}

func restoreAll(dir string, src io.Reader, keepQueue bool) (r Restored, err error) {
	if err := makeEmptyDir(dir); err != nil {
		return r, err
	}
	defer func() {
		if err != nil { // All that is in there now came from here.
			left, _ := os.ReadDir(dir)
			for _, f := range left {
				os.RemoveAll(filepath.Join(dir, f.Name()))
			}
		}
	}()
	damaged := func(err error) error { return fmt.Errorf("the backup is damaged or incomplete: %w", err) }
	z, err := gzip.NewReader(src)
	if err != nil {
		return r, errors.New("this is not a CompuFab backup")
	}
	in := tar.NewReader(z)
	// The first entry tells whether this version can read the rest.
	if h, err := in.Next(); err != nil || h.Name != "backup.json" {
		return r, errors.New("this is not a CompuFab backup")
	}
	if err := json.NewDecoder(io.LimitReader(in, 64<<10)).Decode(&r.Snapshot); err != nil {
		return r, damaged(err)
	}
	if r.Format > backupFormat || r.Database > len(migrations) {
		return r, fmt.Errorf("the backup was made by a newer CompuFab (%s); restore it with that version", r.Version)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return r, err
	}
	defer root.Close()
	for _, kind := range filesOfRuns {
		if err := root.Mkdir(kind, 0o700); err != nil {
			return r, err
		}
	}
	var ca bytes.Buffer
	for {
		h, err := in.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return r, damaged(err)
		}
		kind, name := path.Split(h.Name)
		switch {
		case h.Typeflag == tar.TypeReg && h.Name == "ca.pem":
			if _, err := io.Copy(&ca, io.LimitReader(in, 1<<20)); err != nil {
				return r, damaged(err)
			}
			continue
		case h.Typeflag == tar.TypeReg && (h.Name == "cfab.db" || slices.Contains(filesOfRuns, strings.TrimSuffix(kind, "/")) && name != ""):
		default:
			return r, damaged(fmt.Errorf("it holds %q", h.Name))
		}
		f, err := root.OpenFile(h.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return r, err
		}
		if _, err := io.Copy(f, in); err != nil {
			return r, errors.Join(damaged(err), f.Close())
		}
		if err := f.Close(); err != nil {
			return r, err
		}
		root.Chtimes(h.Name, h.ModTime, h.ModTime)
	}
	if _, err := io.Copy(io.Discard, z); err != nil { // The checksum is at the very end.
		return r, damaged(err)
	}
	if _, err := root.Stat("cfab.db"); err != nil || ca.Len() == 0 {
		return r, damaged(errors.New("the database or the server's identity is missing"))
	}
	if r.Ended, err = makeRestored(dir, r.At, keepQueue); err != nil {
		return r, err
	}
	// This goes last, since there is no server without it.
	if err := pki.WriteFile(filepath.Join(dir, "ca.pem"), ca.Bytes()); err != nil {
		return r, err
	}
	_, err = loadCA(dir)
	return r, err
}

func restoreDatabase(dir string, src io.Reader, at time.Time, keepQueue bool) (r Restored, err error) {
	if _, err := loadCA(dir); err != nil {
		return r, err
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return r, err
	}
	defer unlock()
	r.At = at
	tmp, err := os.MkdirTemp(dir, ".restore-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(tmp)
	f, err := os.OpenFile(filepath.Join(tmp, "cfab.db"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return r, err
	}
	_, err = io.Copy(f, src)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return r, err
	}
	if r.Ended, err = makeRestored(tmp, r.At, keepQueue); err != nil {
		return r, err
	}
	for _, end := range []string{"-wal", "-shm", ""} { // The first two are there if the server crashed.
		old, kept := filepath.Join(dir, "cfab.db"+end), filepath.Join(dir, replacedCopy+end)
		if err := os.Remove(kept); err != nil && !errors.Is(err, os.ErrNotExist) {
			return r, err
		}
		if err := os.Rename(old, kept); err != nil && !errors.Is(err, os.ErrNotExist) {
			return r, err
		}
	}
	r.Replaced = filepath.Join(dir, replacedCopy)
	return r, os.Rename(filepath.Join(tmp, "cfab.db"), filepath.Join(dir, "cfab.db"))
}

// makeRestored prepares a database from the past for the present.
func makeRestored(dir string, at time.Time, keepQueue bool) (ended int, err error) {
	s, err := openStoreAs(dir, false)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, s.db.Close()) }()
	var state string
	if err := s.db.QueryRow(`PRAGMA quick_check`).Scan(&state); err != nil {
		return 0, err
	} else if state != "ok" {
		return 0, fmt.Errorf("the database in the backup is damaged: %s", state)
	}
	return s.restored(at, keepQueue)
}

// notStartedAgain is why runs that were waiting end when a backup is restored.
const notStartedAgain = "it was waiting when the backup was made from which this server was restored, and may have run since; submit it again if it has not"

// restored forgets what must not come back with an old database. Links and
// tokens that work once may have been used since. Runs may have been started
// since, and nothing is started twice unless its owner allows it.
func (s *Store) restored(at time.Time, keepQueue bool) (ended int, err error) {
	queued, err := s.runs(`WHERE r.state = 'queued'`)
	if err != nil {
		return 0, err
	}
	return ended, s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM app_tickets; DELETE FROM app_sessions; DELETE FROM sessions; DELETE FROM sign_in_codes; DELETE FROM join_tokens`); err != nil {
			return err
		}
		if !keepQueue {
			// If its node has such a run, it says so. If not, the run has ended, or
			// never got there. An assigned run would be sent to it once more.
			if _, err := tx.Exec(`UPDATE runs SET state = ? WHERE state = ?`, api.Preparing, api.Assigned); err != nil {
				return err
			}
			for _, r := range queued {
				if r.mayRerun() {
					continue
				}
				if _, err := tx.Exec(`UPDATE runs SET state = ?, reason = ?, finished_at = ?, logs_done = 1, outputs_done = 1 WHERE id = ?`,
					api.Failed, notStartedAgain, millis(time.Now()), r.ID); err != nil {
					return err
				}
				if err := unplace(tx, r.ID); err != nil {
					return err
				}
				ended++
			}
		}
		return audit(tx, actor{}, "server.restore", "", "as it was at %s", at.UTC().Format(time.RFC3339))
	})
}

func makeEmptyDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if left, err := os.ReadDir(dir); err != nil {
		return err
	} else if len(left) > 0 {
		return fmt.Errorf("%s is not empty", dir)
	}
	return nil
}
