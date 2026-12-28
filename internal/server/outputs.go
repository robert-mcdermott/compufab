package server

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/disk"
)

// This file keeps the files a run leaves behind. Each run's are stored as one
// tar archive, which the server writes itself and never unpacks. It keeps those
// that were sent with a run in the same way, see uploads.go.

func (s *Server) outputsPath(run string) string {
	return filepath.Join(s.dir, "outputs", run+".tar")
}

func (x *session) collectOutputs(ctx context.Context, id string, r run) error {
	resp, err := x.send(ctx, "GET", "/v1/runs/"+id+"/outputs", nil)
	if refused(err, http.StatusNotFound) {
		return x.s.store.outputsDone(r.ID, nil)
	} else if err != nil {
		return err
	}
	defer resp.Body.Close()
	o, err := saveOutputs(x.s.outputsPath(r.ID), resp.Body, path.Base(r.Spec.Outputs), x.s.MaxOutputs)
	if err != nil {
		return err
	}
	return x.s.store.outputsDone(r.ID, o)
}

// The server needs some room for its database, so outputs stay on their machine
// when there is little left.
const keepFree = 1 << 30

var (
	errFull     = errors.New("the server's disk is nearly full, so the outputs of this run stay on its machine for now")
	errTooLarge = errors.New("larger than the limit")
)

// saveOutputs copies the outputs of a run to dest. It returns nil if there are
// none. An error means the copy may be tried again.
func saveOutputs(dest string, src io.Reader, base string, limit int64) (*api.Outputs, error) {
	o, err := saveFiles(dest, src, base, limit)
	switch {
	case errors.Is(err, tar.ErrHeader):
		return &api.Outputs{State: "ready", Note: "they could not be read"}, nil
	case errors.Is(err, errTooLarge):
		return &api.Outputs{State: "ready", Note: fmt.Sprintf("they were larger than the limit of %s, so they were not kept", api.Bytes(limit).Human())}, nil
	}
	return o, err
}

// saveFiles copies a tar archive to dest, keeping only plain files and
// directories below base. It returns nil if there are none. An archive without
// even the directory itself has not arrived: older agents pass on what Podman
// sometimes sends when a container has just ended.
func saveFiles(dest string, src io.Reader, base string, limit int64) (o *api.Outputs, err error) {
	part := dest + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() {
		f.Close()
		os.Remove(part) // Already renamed if all went well.
	}()
	o = &api.Outputs{State: "ready"}
	in, out := tar.NewReader(src), tar.NewWriter(f)
	entries, skipped, names, begun := 0, 0, int64(0), false
	for {
		h, err := in.Next()
		if err == io.EOF && begun {
			break
		} else if err == io.EOF {
			return nil, io.ErrUnexpectedEOF
		} else if err != nil {
			return nil, err
		}
		begun = true
		name := path.Clean(strings.TrimPrefix(h.Name, "/"))
		if name == base || name == "." {
			continue
		}
		name = strings.TrimPrefix(name, base+"/")
		dir := h.Typeflag == tar.TypeDir
		if !fs.ValidPath(name) || !dir && h.Typeflag != tar.TypeReg {
			skipped++
			continue
		}
		if y := h.ModTime.UTC().Year(); y < 1970 || y > 9000 { // Not a date that JSON can hold, or nearly.
			h.ModTime = time.Unix(0, 0)
		}
		clean := &tar.Header{Name: name, Typeflag: h.Typeflag, Size: h.Size, Mode: h.Mode & 0o755, ModTime: h.ModTime, Format: tar.FormatPAX}
		if dir {
			clean.Name, clean.Size = name+"/", 0
		}
		entries++
		names += 1024 + int64(len(name))            // About what the archive needs for it.
		if clean.Size > limit-names-int64(o.Size) { // In this order, since a sum could overflow.
			return nil, errTooLarge
		}
		if free, err := disk.Free(filepath.Dir(dest)); err == nil && clean.Size > free-keepFree {
			return nil, errFull
		}
		if !dir {
			o.Files++
			o.Size += api.Bytes(clean.Size)
		}
		if err := out.WriteHeader(clean); err != nil {
			return nil, err
		}
		if _, err := io.Copy(out, in); err != nil {
			return nil, err
		}
	}
	if skipped > 0 {
		o.Note = fmt.Sprintf("%d links or special files were left out", skipped)
	}
	if entries == 0 {
		if skipped == 0 {
			return nil, nil
		}
		return o, nil
	}
	if err := errors.Join(out.Close(), f.Sync()); err != nil {
		return nil, err
	}
	return o, os.Rename(part, dest)
}

// openOutputs opens a run's archive. A run without one has no outputs.
func (s *Server) openOutputs(u user, id string) (*os.File, error) {
	x, err := s.runFor(u, id)
	if err != nil {
		return nil, err
	}
	if !x.State.Final() || !x.outputsDone {
		return nil, &api.Error{Status: 409, Message: "the outputs are not ready yet"}
	}
	if x.outputsGone != nil {
		return nil, &api.Error{Status: 410, Message: "the files of this run were deleted because of their age"}
	}
	f, err := os.Open(s.outputsPath(x.ID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, &api.Error{Status: 404, Message: "this run left no outputs"}
	}
	return f, err
}

const maxListed = 5000

func (s *Server) listOutputs(w http.ResponseWriter, r *http.Request, u user) error {
	f, err := s.openOutputs(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	return listFiles(w, f)
}

// listFiles answers with what is in an archive, and closes it.
func listFiles(w http.ResponseWriter, f *os.File) error {
	defer f.Close()
	list := api.OutputList{Files: []api.OutputFile{}}
	for in := tar.NewReader(f); ; {
		h, err := in.Next()
		if err == io.EOF {
			return send(w, 200, list)
		} else if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if len(list.Files) == maxListed {
			list.Truncated = true
			return send(w, 200, list)
		}
		list.Files = append(list.Files, api.OutputFile{Path: h.Name, Size: h.Size, Modified: h.ModTime.UTC()})
	}
}

// download sends a file to be saved, never to be shown as part of the portal.
func download(w http.ResponseWriter, r *http.Request, name string, h *tar.Header, content io.ReadSeeker) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, "", h.ModTime, content)
}

func (s *Server) outputsTar(w http.ResponseWriter, r *http.Request, u user) error {
	f, err := s.openOutputs(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	return sendTar(w, r, f, r.PathValue("id")+".tar")
}

func sendTar(w http.ResponseWriter, r *http.Request, f *os.File, name string) error {
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	download(w, r, name, &tar.Header{ModTime: st.ModTime()}, f)
	return nil
}

func (s *Server) outputFile(w http.ResponseWriter, r *http.Request, u user) error {
	f, err := s.openOutputs(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	return sendFile(w, r, f)
}

// sendFile answers with the one file in an archive that the path asks for.
func sendFile(w http.ResponseWriter, r *http.Request, f *os.File) error {
	defer f.Close()
	for in := tar.NewReader(f); ; {
		h, err := in.Next()
		if err == io.EOF {
			return errNotFound
		} else if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeDir || h.Name != r.PathValue("path") {
			continue
		}
		at, err := f.Seek(0, io.SeekCurrent) // The reader does not read ahead.
		if err != nil {
			return err
		}
		download(w, r, path.Base(h.Name), h, io.NewSectionReader(f, at, h.Size))
		return nil
	}
}
