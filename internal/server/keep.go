package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/disk"
)

// This file deletes logs and outputs when they are older than the
// administrators want to keep them. The runs themselves stay on record.

const maxKeepDays = 36500

// kept is one kind of thing that runs leave behind.
type kept struct {
	name    string // In the audit log.
	days    func(api.Keep) int
	mark    string // The column with when it was deleted.
	present string // Whether there was anything.
	files   func(s *Server, r oldRun) []string
}

var keptKinds = []kept{{
	"logs", func(k api.Keep) int { return k.LogDays }, "log_deleted_at", "attempt > 0",
	func(s *Server, r oldRun) (out []string) {
		for n := 1; n <= r.attempts; n++ {
			out = append(out, s.logFiles(api.AssignmentID(r.id, n))...)
		}
		return out
	},
}, { // With what was sent with the run, so that one can see what made them.
	"outputs", func(k api.Keep) int { return k.OutputDays }, "outputs_deleted_at", "(json_extract(outputs, '$.files') > 0 OR json_extract(spec, '$.upload') IS NOT NULL)",
	func(s *Server, r oldRun) []string {
		if r.upload != "" {
			return []string{s.outputsPath(r.id), s.uploadPath(r.upload)}
		}
		return []string{s.outputsPath(r.id)}
	},
}}

// deadline is when something has to go that has been here since a moment, or
// nil if it may stay.
func deadline(since *time.Time, days int) *time.Time {
	if since == nil || days == 0 {
		return nil
	}
	t := since.AddDate(0, 0, days)
	return &t
}

func (s *Store) keep() (k api.Keep, err error) {
	var value string
	err = s.db.QueryRow(`SELECT value FROM settings WHERE name = 'keep'`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return k, nil
	} else if err != nil {
		return k, err
	}
	return k, json.Unmarshal([]byte(value), &k)
}

func (s *Store) setKeep(by actor, k api.Keep) error {
	value, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO settings VALUES('keep', ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, string(value)); err != nil {
			return err
		}
		return audit(tx, by, "storage.keep", "", "%s", k)
	})
}

func countRuns(n int) string {
	if n == 1 {
		return "1 run"
	}
	return fmt.Sprintf("%d runs", n)
}

// oldRun is a run that has something to delete.
type oldRun struct {
	seq      int64
	id       string
	attempts int
	upload   string // Or empty.
}

// old finds runs with something of one kind that has been here since before a
// moment. Its age counts from when it arrived, not from when the run ended:
// that may be long ago if the node was away, and nobody has seen it yet.
func (s *Store) old(kind kept, before time.Time, after int64, most int) ([]oldRun, error) {
	rows, err := s.db.Query(`SELECT seq, id, attempt, coalesce(json_extract(spec, '$.upload'), '') FROM runs WHERE seq > ? AND NOT `+active+` AND logs_done AND outputs_done
		AND `+kind.mark+` IS NULL AND `+kind.present+` AND coalesce(saved_at, finished_at) < ? ORDER BY seq LIMIT ?`, after, millis(before), most)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []oldRun
	for rows.Next() {
		var r oldRun
		if err := rows.Scan(&r.seq, &r.id, &r.attempts, &r.upload); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) markDeleted(kind kept, runs []oldRun, size int64, at time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		for _, r := range runs {
			if _, err := tx.Exec(`UPDATE runs SET `+kind.mark+` = ? WHERE seq = ?`, millis(at), r.seq); err != nil {
				return err
			}
		}
		return audit(tx, actor{}, "storage.delete", kind.name, "of %s, %s", countRuns(len(runs)), api.Bytes(size).Human())
	})
}

// deleteOld does what the rules say, a few hundred runs at a time. In between
// the rules may change, and nothing waits for the database for long.
func (s *Server) deleteOld(now time.Time) error {
	var errs []error
	for _, kind := range keptKinds {
		for after := int64(0); s.ctx.Err() == nil; {
			last, err := s.deleteSome(kind, now, after)
			if err != nil {
				errs = append(errs, err)
			}
			if last == 0 {
				break
			}
			after = last
		}
	}
	return errors.Join(errs...)
}

// deleteSome returns the last run it looked at, or 0 if there are no more. The
// files go before the database says so, so that a crash in between leaves
// nothing behind for good.
func (s *Server) deleteSome(kind kept, now time.Time, after int64) (last int64, err error) {
	s.keeping.Lock()
	defer s.keeping.Unlock()
	days := kind.days(*s.keep.Load())
	if days == 0 {
		return 0, nil
	}
	runs, err := s.store.old(kind, now.UTC().AddDate(0, 0, -days), after, 500)
	if err != nil || len(runs) == 0 {
		return 0, err
	}
	var errs []error
	var gone []oldRun
	var size int64
	for _, r := range runs {
		n, err := remove(kind.files(s, r))
		if size += n; err != nil { // It is tried again next time.
			errs = append(errs, err)
			continue
		}
		gone = append(gone, r)
	}
	if len(gone) > 0 {
		s.log.Info("deleted what is older than the rules allow", "what", kind.name, "runs", len(gone), "size", api.Bytes(size).Human())
		errs = append(errs, s.store.markDeleted(kind, gone, size, now))
	}
	return runs[len(runs)-1].seq, errors.Join(errs...)
}

func remove(files []string) (size int64, err error) {
	for _, f := range files {
		st, err := os.Lstat(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return size, err
		}
		if err := os.Remove(f); err != nil {
			return size, err
		}
		size += st.Size()
	}
	return size, nil
}

// watchOld looks for old files once an hour, and when the rules change. It does
// not look right at the start: the clock may not be set yet, and whoever has
// just restored a backup may want to change the rules first.
func (s *Server) watchOld() {
	for {
		select {
		case <-time.After(time.Hour):
		case <-s.tidy:
		case <-s.ctx.Done():
			return
		}
		if err := errors.Join(s.deleteOld(time.Now()), s.deleteUnused(time.Now())); err != nil && s.ctx.Err() == nil {
			s.log.Error("deleting old files", "error", err)
		}
	}
}

// tooOld says what rules would delete right away, or nothing.
func (s *Server) tooOld(keep api.Keep, now time.Time) (string, error) {
	var parts []string
	var size int64
	for _, kind := range keptKinds {
		days := kind.days(keep)
		if days == 0 {
			continue
		}
		runs, err := s.store.old(kind, now.UTC().AddDate(0, 0, -days), 0, -1)
		if err != nil {
			return "", err
		}
		for _, r := range runs {
			for _, f := range kind.files(s, r) {
				if st, err := os.Lstat(f); err == nil {
					size += st.Size()
				}
			}
		}
		if len(runs) > 0 {
			parts = append(parts, "the "+kind.name+" of "+countRuns(len(runs)))
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	return fmt.Sprintf("this deletes %s right away, %s in all", strings.Join(parts, " and "), api.Bytes(size).Human()), nil
}

func (s *Server) showStorage(w http.ResponseWriter, r *http.Request, u user) error {
	out := api.Storage{Keep: *s.keep.Load()}
	for kind, to := range map[string]*api.Bytes{"logs": &out.Logs, "outputs": &out.Outputs, "uploads": &out.Sent} {
		files, err := os.ReadDir(filepath.Join(s.dir, kind))
		if err != nil {
			return err
		}
		for _, f := range files {
			if st, err := f.Info(); err == nil { // It may have gone just now.
				*to += api.Bytes(st.Size())
			}
		}
	}
	if free, err := disk.Free(s.dir); err == nil {
		out.Free = (*api.Bytes)(&free)
	}
	return send(w, 200, out)
}

// changeKeep sets the rules. If they delete something at once, it says what
// and does nothing, unless the request has force=1.
func (s *Server) changeKeep(w http.ResponseWriter, r *http.Request, u user) error {
	var k api.Keep
	if err := read(w, r, &k); err != nil {
		return err
	}
	for name, days := range map[string]int{"log_days": k.LogDays, "output_days": k.OutputDays} {
		if days < 0 || days > maxKeepDays {
			return &api.FieldError{Field: name, Message: fmt.Sprintf("must be a number of days up to %d, or 0 to keep them for good", maxKeepDays)}
		}
	}
	if r.URL.Query().Get("force") != "1" {
		if what, err := s.tooOld(k, time.Now()); err != nil {
			return err
		} else if what != "" {
			return &api.Error{Status: 409, Message: what}
		}
	}
	s.keeping.Lock()
	err := s.store.setKeep(u.actor(), k)
	if err == nil {
		s.keep.Store(&k)
	}
	s.keeping.Unlock()
	if err != nil {
		return err
	}
	select {
	case s.tidy <- struct{}{}:
	default:
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
