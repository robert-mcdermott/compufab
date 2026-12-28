package agent

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
)

// This file puts the files that were sent with a run into its container. The
// agent says when that is there, and the server then sends them. They go
// straight in, without a copy on the machine.

// awaitFiles waits until the files of a run have arrived, or it has to end.
func (m *Manager) awaitFiles(r *run, rec record, name string) error {
	if !rec.WantsFiles {
		if rec.Spec.Share != "" {
			if why, err := m.occupied(name); err != nil {
				return err
			} else if why != "" {
				return m.update(r, func(rec *record) { rec.FillFailed = why })
			}
		}
		if err := m.update(r, func(rec *record) { rec.WantsFiles = true }); err != nil {
			return err
		}
	}
	for {
		m.mu.Lock()
		rec, changed := r.rec, m.changed
		m.mu.Unlock()
		if !rec.WantsFiles { // They are there, or cannot get there.
			return nil
		}
		select {
		case <-changed:
		case <-r.stop:
			return nil
		case <-m.ctx.Done():
			return m.ctx.Err()
		}
	}
}

// occupied says why files cannot go into a container with shared storage. The
// runtime follows links as root, so those that an image has where the files go
// could lead to other people's.
func (m *Manager) occupied(name string) (why string, err error) {
	why = "its image has something at " + api.SentPath + ", where the files belong that were sent. With shared storage, that is not possible"
	if link, err := m.rt.IsLink(m.ctx, name, api.SentPath); link || err != nil {
		return why, err
	}
	src, err := m.rt.CopyOut(m.ctx, name, api.SentPath)
	if container.NotFound(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	defer src.Close()
	for in := tar.NewReader(src); ; {
		h, err := in.Next()
		if err == io.EOF {
			return "", nil
		} else if err != nil {
			return "", err
		}
		if path.Clean("/"+h.Name) != api.SentPath || h.Typeflag != tar.TypeDir {
			return why, nil
		}
	}
}

// broken remembers why reading failed, to tell a lost connection from a
// runtime that does not want the files.
type broken struct {
	r   io.Reader
	err error
}

func (b *broken) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

// Fill puts files into the container of a run that waits for them. Asking
// again changes nothing. An error means that it may be tried again.
func (m *Manager) Fill(ctx context.Context, id string, archive io.Reader) error {
	m.mu.Lock()
	r, ok := m.runs[id]
	m.mu.Unlock()
	if !ok {
		return errUnknown
	}
	r.filling.Lock() // An earlier try may still be ending.
	defer r.filling.Unlock()
	rec := m.get(r)
	if !rec.WantsFiles {
		return nil
	}
	uid, gid := 0, 0
	if who := rec.Spec.Identity; who != nil {
		uid, gid = who.UID, who.GID
	}
	src := &broken{r: archive}
	out, in := io.Pipe()
	sorted := make(chan error, 1)
	go func() {
		err := repack(in, src, strings.TrimPrefix(api.SentPath, "/"), uid, gid)
		in.CloseWithError(err)
		sorted <- err
	}()
	err := m.rt.Unpack(ctx, containerName(id), out)
	out.Close() // It may not have read everything.
	bad := <-sorted
	switch {
	case src.err != nil:
		return fmt.Errorf("the files did not arrive completely: %w", src.err)
	case bad != nil && !errors.Is(bad, io.ErrClosedPipe):
		err = bad
	case err != nil && !container.Refused(err):
		return err
	}
	return m.update(r, func(rec *record) {
		if rec.State.Final() {
			return
		}
		rec.WantsFiles = false
		if container.NotFound(err) {
			return // It gets another container, and asks again.
		} else if err != nil {
			rec.FillFailed = "could not put the files that were sent into the container: " + err.Error()
		} else {
			rec.Filled = true
		}
	})
}

// repack copies an archive for a container, with everything below one
// directory. It names every directory before what is in it. The runtime then
// makes a real one of any link that an image has there, instead of following
// it. Images differ in the user they run as, so anybody may change the files.
func repack(w io.Writer, r io.Reader, base string, uid, gid int) error {
	in, out := tar.NewReader(r), tar.NewWriter(w)
	made, now := map[string]bool{}, time.Now()
	var directory func(name string, h tar.Header) error
	directory = func(name string, h tar.Header) error {
		if made[name] {
			return nil
		}
		if up := path.Dir(name); up != "." {
			if err := directory(up, tar.Header{}); err != nil {
				return err
			}
		}
		made[name] = true
		if h.ModTime.IsZero() {
			h.ModTime = now
		}
		return out.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o777, Uid: uid, Gid: gid, ModTime: h.ModTime, Format: tar.FormatPAX})
	}
	if err := directory(base, tar.Header{}); err != nil {
		return err
	}
	for {
		h, err := in.Next()
		if err == io.EOF {
			return out.Close()
		} else if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if !fs.ValidPath(name) || h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg {
			return fmt.Errorf("the server sent something other than a file: %q", h.Name)
		}
		full := path.Join(base, name)
		if h.Typeflag == tar.TypeDir {
			if err := directory(full, *h); err != nil {
				return err
			}
			continue
		}
		if err := directory(path.Dir(full), tar.Header{}); err != nil {
			return err
		}
		if err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: full, Mode: h.Mode&0o777 | 0o666, Size: h.Size, Uid: uid, Gid: gid, ModTime: h.ModTime, Format: tar.FormatPAX}); err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			return err
		}
	}
}
