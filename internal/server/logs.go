package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"compufab/internal/api"
)

// This file keeps the output of runs. That of a job is kept from its beginning,
// up to a limit. An app of a team may run for months, so there it is the newest
// part that counts: its log is a row of files of the same size, and only the
// last two stay.

const (
	logPartSize  = 16 << 20
	keptAttempts = 10 // How many of an app that ends again and again.
)

// logPath is where the log of one attempt is kept, or the first part of it.
func (s *Server) logPath(assignment string) string {
	return filepath.Join(s.dir, "logs", assignment+".log")
}

func (s *Server) logPart(assignment string, n int) string {
	if n == 0 {
		return s.logPath(assignment)
	}
	return s.logPath(assignment) + "." + strconv.Itoa(n)
}

// logParts returns the first and the last part that is there. Both are 0 if
// there is only one, or none yet.
func (s *Server) logParts(assignment string) (first, last int) {
	files, _ := filepath.Glob(s.logPath(assignment) + ".*") // Only a bad pattern is an error.
	first = -1
	for _, f := range files {
		if n, err := strconv.Atoi(f[strings.LastIndexByte(f, '.')+1:]); err == nil && n > 0 {
			if last = max(last, n); first < 0 || n < first {
				first = n
			}
		}
	}
	if _, err := os.Stat(s.logPath(assignment)); err == nil || first < 0 {
		first = 0
	}
	return first, last
}

// logFiles lists all files with the log of one attempt that there may be.
func (s *Server) logFiles(assignment string) (out []string) {
	first, last := s.logParts(assignment)
	for n := first; n <= last; n++ {
		out = append(out, s.logPart(assignment, n))
	}
	return out
}

func (s *Server) removeLog(assignment string) error {
	_, err := remove(s.logFiles(assignment))
	return err
}

// forgetLogs deletes what is left of attempts long ago.
func (s *Server) forgetLogs(run string, attempt int) {
	for n := max(1, attempt-2*keptAttempts); n <= attempt-keptAttempts; n++ {
		if err := s.removeLog(api.AssignmentID(run, n)); err != nil {
			s.log.Error("deleting an old log", "run", run, "error", err)
		}
	}
}

// partWriter adds to the last part of a log, and begins another when it is full.
type partWriter struct {
	s    *Server
	id   string
	n    int
	f    *os.File
	size int64
}

func (p *partWriter) open(n int) (err error) {
	if p.f, err = os.OpenFile(p.s.logPart(p.id, n), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
		return err
	}
	st, err := p.f.Stat()
	if err != nil {
		return errors.Join(err, p.f.Close())
	}
	p.n, p.size = n, st.Size()
	return nil
}

func (p *partWriter) Write(b []byte) (done int, err error) {
	for len(b) > 0 {
		if p.size >= logPartSize {
			if err := errors.Join(p.f.Sync(), p.f.Close(), p.open(p.n+1)); err != nil {
				return done, err
			}
			if p.n >= 2 {
				if err := os.Remove(p.s.logPart(p.id, p.n-2)); err != nil && !errors.Is(err, os.ErrNotExist) {
					return done, err
				}
			}
		}
		n, err := p.f.Write(b[:min(int64(len(b)), logPartSize-p.size)])
		p.size, done, b = p.size+int64(n), done+n, b[n:]
		if err != nil {
			return done, err
		}
	}
	return done, nil
}

// copyNewest does what copyLog does for a log without a limit.
func (x *session) copyNewest(ctx context.Context, id string) (err error) {
	_, last := x.s.logParts(id)
	p := &partWriter{s: x.s, id: id}
	if err := p.open(last); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, p.f.Sync(), p.f.Close()) }()
	resp, err := x.send(ctx, "GET", fmt.Sprintf("/v1/runs/%s/logs?offset=%d", id, int64(last)*logPartSize+p.size), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(p, resp.Body)
	return err
}

// logReader follows the log of one attempt from part to part.
type logReader struct {
	s  *Server
	id string
	n  int
	f  *os.File
}

// copyTo writes all there is at the moment, and says how much that was.
func (l *logReader) copyTo(w io.Writer) (written int64, err error) {
	for {
		if l.f == nil {
			first, _ := l.s.logParts(l.id)
			l.n = max(l.n, first)
			if l.f, err = os.Open(l.s.logPart(l.id, l.n)); errors.Is(err, os.ErrNotExist) {
				l.f = nil
				return written, nil
			} else if err != nil {
				l.f = nil
				return written, err
			}
		}
		_, last := l.s.logParts(l.id) // If there are more, this one is complete.
		n, err := io.Copy(w, l.f)
		if written += n; err != nil || l.n >= last {
			return written, err
		}
		l.Close()
		l.n++
	}
}

func (l *logReader) Close() {
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}
