package server

import (
	"archive/tar"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"compufab/internal/api"
)

// This file takes files that people send with their jobs. They come first, on
// their own, and the job then names them. From there on they belong to it, and
// stay as long as what it leaves behind.

const (
	unusedAfter = 24 * time.Hour // Then files that no job was started with are deleted.
	mostUnused  = 20             // How many such sets one person can have.
)

var errNoUpload = &api.FieldError{Field: "upload", Message: "you have no files with this ID that wait for a job; send them again"}

func (s *Server) uploadPath(id string) string {
	return filepath.Join(s.dir, "uploads", id+".tar")
}

// patient lets a slow sender take its time, but not one that has stopped.
type patient struct {
	r    io.Reader
	rc   *http.ResponseController
	fail error // Why the last read failed, if it did.
}

func (p *patient) Read(b []byte) (n int, err error) {
	p.rc.SetReadDeadline(time.Now().Add(readTimeout))
	if n, err = p.r.Read(b); err != nil && err != io.EOF {
		p.fail = err
	}
	return n, err
}

// upload takes a tar archive with files for a job.
func (s *Server) upload(w http.ResponseWriter, r *http.Request, u user) (err error) {
	id := newID()
	at, err := s.store.newUpload(u.id, id)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if _, failed := s.dropFiles(u.id, id); failed != nil {
				s.log.Warn("deleting files that did not arrive", "upload", id, "error", failed)
			}
		}
	}()
	src := &patient{r: r.Body, rc: http.NewResponseController(w)}
	defer src.rc.SetReadDeadline(time.Time{})
	o, err := saveFiles(s.uploadPath(id), src, ".", s.MaxUpload)
	switch {
	case src.fail != nil:
		return &api.Error{Status: 400, Message: "the files did not arrive completely"}
	case errors.Is(err, tar.ErrHeader), errors.Is(err, io.ErrUnexpectedEOF):
		return &api.Error{Status: 400, Message: "this is not a complete tar archive"}
	case errors.Is(err, errTooLarge):
		return &api.Error{Status: 413, Message: fmt.Sprintf("this server takes at most %s of files with a job. Large data belongs in a workspace", api.Bytes(s.MaxUpload).Human())}
	case errors.Is(err, errFull):
		return &api.Error{Status: 507, Message: "the server's disk is nearly full, so it takes no files now"}
	case err != nil:
		return err
	case o == nil || o.Files == 0:
		return &api.Error{Status: 400, Message: "there are no files in this"}
	}
	if err := s.store.uploaded(id, o); err != nil {
		return err
	}
	return send(w, 201, api.Upload{ID: id, Files: o.Files, Size: o.Size, Note: o.Note, ExpiresAt: at.Add(unusedAfter).UTC()})
}

// dropUpload deletes files that no job was started with.
func (s *Server) dropUpload(w http.ResponseWriter, r *http.Request, u user) error {
	if n, err := s.dropFiles(u.id, r.PathValue("id")); err != nil {
		return err
	} else if n == 0 {
		return &api.Error{Status: 404, Message: "you have no files with this ID that wait for a job"}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) dropFiles(userID int64, id string) (int, error) {
	return s.store.dropUploads(s.removeUpload, `id = ? AND user_id = ?`, id, userID)
}

// deleteUnused does so for all that have waited too long, also those of which
// a crash has left only a part.
func (s *Server) deleteUnused(now time.Time) error {
	n, err := s.store.dropUploads(s.removeUpload, `created_at < ?`, millis(now.Add(-unusedAfter)))
	if n > 0 {
		s.log.Info("deleted files that no job was started with", "uploads", n)
	}
	return err
}

func (s *Server) removeUpload(id string) error {
	_, err := remove([]string{s.uploadPath(id), s.uploadPath(id) + ".part"})
	return err
}

// checkUpload says early what is wrong with a run's files. Whether another run
// has them already is for the store to say, since the request may be a repeated
// one.
func (s *Server) checkUpload(u user, spec api.RunSpec) error {
	if spec.Upload == "" {
		return nil
	}
	size, err := s.store.uploadSize(u.id, spec.Upload)
	if errors.Is(err, errNotFound) {
		return errNoUpload
	} else if err != nil {
		return err
	}
	if size >= spec.Disk {
		return &api.FieldError{Field: "disk", Message: fmt.Sprintf("the files that were sent take up %s already, so it must be more than that", size.Human())}
	}
	return nil
}

// lacksFiles reports whether files that a run needs are gone, for example
// because the server was restored from a backup without them.
func (s *Server) lacksFiles(r run) bool {
	if r.Spec.Upload == "" {
		return false
	}
	_, err := os.Stat(s.uploadPath(r.Spec.Upload))
	return errors.Is(err, os.ErrNotExist)
}

// openSent opens the archive with the files that were sent with a run.
func (s *Server) openSent(u user, id string) (*os.File, error) {
	x, err := s.runFor(u, id)
	if err != nil {
		return nil, err
	}
	if x.Sent == nil {
		return nil, &api.Error{Status: 404, Message: "no files were sent with this run"}
	}
	if x.outputsGone != nil {
		return nil, &api.Error{Status: 410, Message: "the files of this run were deleted because of their age"}
	}
	f, err := os.Open(s.uploadPath(x.Spec.Upload))
	if errors.Is(err, os.ErrNotExist) {
		return nil, &api.Error{Status: 404, Message: "the files that were sent with this run are no longer on the server"}
	}
	return f, err
}

func (s *Server) listSent(w http.ResponseWriter, r *http.Request, u user) error {
	f, err := s.openSent(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	return listFiles(w, f)
}

func (s *Server) sentTar(w http.ResponseWriter, r *http.Request, u user) error {
	f, err := s.openSent(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	return sendTar(w, r, f, r.PathValue("id")+"-sent.tar")
}

func (s *Server) sentFile(w http.ResponseWriter, r *http.Request, u user) error {
	f, err := s.openSent(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	return sendFile(w, r, f)
}

// newUpload makes room for files that are about to arrive. They count from now
// on, so that a crash leaves nothing that is never deleted.
func (s *Store) newUpload(userID int64, id string) (at time.Time, err error) {
	at = time.Now()
	return at, s.tx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM uploads WHERE user_id = ? AND run_id IS NULL`, userID).Scan(&n); err != nil {
			return err
		} else if n >= mostUnused {
			return &api.Error{Status: 429, Message: fmt.Sprintf("you have sent files %d times without starting a job with them; start or delete some first", n)}
		}
		_, err := tx.Exec(`INSERT INTO uploads(id, user_id, created_at) VALUES(?, ?, ?)`, id, userID, millis(at))
		return err
	})
}

// uploaded records that all of it has arrived.
func (s *Store) uploaded(id string, o *api.Outputs) error {
	return oneRow(s.db.Exec(`UPDATE uploads SET files = ?, size = ? WHERE id = ?`, o.Files, int64(o.Size), id))
}

func (s *Store) uploadSize(userID int64, id string) (size api.Bytes, err error) {
	err = s.db.QueryRow(`SELECT size FROM uploads WHERE id = ? AND user_id = ? AND files > 0`, id, userID).Scan(&size)
	return size, missing(err)
}

// dropUploads forgets uploads that no run has, once their files are removed. No
// run can take one in the meantime.
func (s *Store) dropUploads(remove func(id string) error, where string, args ...any) (n int, err error) {
	err = s.tx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM uploads WHERE run_id IS NULL AND `+where, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			if err := remove(id); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM uploads WHERE id = ?`, id); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}
