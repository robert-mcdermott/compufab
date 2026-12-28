package cli

import (
	"archive/tar"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"compufab/internal/api"
)

// This file sends files along with a job.

// ignoreFile lists what is left out of the folder that it is in.
const ignoreFile = ".cfabignore"

// leftOut are names that hardly anybody wants to send: they are large, and are
// made again from other files.
var leftOut = []string{".git", ".venv", "node_modules", "__pycache__", ".DS_Store"}

// secret names files and folders that often hold passwords or keys.
func secret(name string) bool {
	switch name {
	case ".env.example", ".env.sample", ".env.template":
		return false
	case ".env", ".netrc", ".pgpass", ".ssh", ".aws", ".gnupg", "id_rsa", "id_ecdsa", "id_ed25519":
		return true
	}
	return strings.HasPrefix(name, ".env.")
}

// parcel is what is sent with one job.
type parcel struct {
	items []item
	files int
	size  int64
	out   map[string]int // What was left out, by its name or kind, and how often.
}

// item is one file, or a directory, or a text that is not in a file yet.
type item struct {
	name string // Where it goes, with slashes.
	from string // Where it is, or empty.
	text string
	dir  bool
	size int64
	mode fs.FileMode
	at   time.Time
}

// pack collects files and folders. Each keeps its own name. The current folder
// stands for what is in it. Whatever is named by itself is sent in any case,
// at its place in a folder if that is sent too. The paths begin at dir.
func pack(dir string, paths []string) (*parcel, error) {
	p := &parcel{out: map[string]int{}}
	full := make([]string, len(paths))
	for i, given := range paths {
		var err error
		if full[i] = given; !filepath.IsAbs(given) {
			full[i] = filepath.Join(dir, given)
		}
		if full[i], err = filepath.Abs(full[i]); err != nil {
			return nil, err
		}
		if given == "" || filepath.Dir(full[i]) == full[i] {
			return nil, fmt.Errorf("%q is not a file or folder that can be sent", given)
		}
	}
	for i, from := range full {
		if slices.Contains(full[:i], from) || slices.ContainsFunc(full, func(dir string) bool { return below(dir, from) != "" }) {
			continue // It is there already, or comes with that folder.
		}
		st, err := os.Stat(from) // Through a link too, since it was named.
		if err != nil {
			return nil, err
		}
		name := filepath.Base(from)
		if !st.IsDir() {
			if err := p.add(item{name: name, from: from}, st); err != nil {
				return nil, err
			}
			continue
		}
		var wanted []string
		for _, x := range full {
			if rel := below(from, x); rel != "" {
				if _, err := os.Stat(x); err != nil {
					return nil, err
				}
				wanted = append(wanted, rel)
			}
		}
		if filepath.Clean(paths[i]) == "." {
			name = "."
		}
		if err := p.folder(from, paths[i], name, wanted); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// below is the path from a folder to something in it, with slashes, or empty.
func below(dir, file string) string {
	rel, err := filepath.Rel(dir, file)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// check finds two things that want the same name.
func (p *parcel) check() error {
	slices.SortStableFunc(p.items, func(a, b item) int { return strings.Compare(a.name, b.name) })
	kinds := map[string]bool{}
	for _, x := range p.items {
		if dir, there := kinds[x.name]; there && !(dir && x.dir) {
			return fmt.Errorf("two of the files would be called %s", x.name)
		}
		kinds[x.name] = x.dir
	}
	for _, x := range p.items {
		for up := path.Dir(x.name); up != "."; up = path.Dir(up) {
			if dir, there := kinds[up]; there && !dir {
				return fmt.Errorf("%s would be both a file and a folder", up)
			}
		}
	}
	if p.files == 0 {
		return errors.New("there are no files to send" + p.without())
	}
	return nil
}

func (p *parcel) add(x item, st fs.FileInfo) error {
	if !fs.ValidPath(x.name) {
		return fmt.Errorf("%q cannot be sent, because of its name", x.from)
	}
	x.dir, x.mode, x.at = st.IsDir(), st.Mode().Perm(), st.ModTime()
	if !x.dir {
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%s is not an ordinary file", x.from)
		}
		x.size = st.Size()
		p.files++
		p.size += x.size
	}
	p.items = append(p.items, x)
	return nil
}

// folder adds what is in one, as name. Wanted are the paths in it that were
// named by themselves.
func (p *parcel) folder(root, shown, name string, wanted []string) error {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	rules, err := readRules(filepath.Join(root, ignoreFile))
	if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := below(root, at)
		if rel == "" && name == "." {
			return nil
		}
		st, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil // It has just been deleted.
		} else if err != nil {
			return err
		}
		if rel == "" {
			return p.add(item{name: name, from: root}, st)
		}
		asked := slices.ContainsFunc(wanted, func(w string) bool { return rel == w || strings.HasPrefix(rel, w+"/") })
		leads := slices.ContainsFunc(wanted, func(w string) bool { return strings.HasPrefix(w, rel+"/") })
		skip := func(what string) error {
			p.out[what]++
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		switch base := path.Base(rel); {
		case asked || leads:
		case rel == ignoreFile:
			return nil
		case rules.match(rel, d.IsDir()):
			return skip("what " + ignoreFile + " says")
		case slices.Contains(leftOut, base):
			return skip(base)
		case secret(base):
			file := filepath.Join(shown, filepath.FromSlash(rel))
			return fmt.Errorf("%s often holds passwords or keys. Leave it out with a line in %s, or send it on purpose by naming it too: --send %s",
				file, filepath.Join(shown, ignoreFile), file)
		}
		to := path.Join(name, rel)
		if st.Mode()&fs.ModeSymlink != 0 {
			if !slices.Contains(wanted, rel) {
				return skip("links")
			}
			if st, err = os.Stat(at); err != nil {
				return err
			} else if st.IsDir() {
				return p.folder(at, filepath.Join(shown, filepath.FromSlash(rel)), to, nil)
			}
		}
		if !st.IsDir() && !st.Mode().IsRegular() {
			return skip("special files")
		}
		return p.add(item{name: to, from: at}, st)
	})
}

// rules say what is left out of a folder.
type rules []string

func readRules(file string) (rules, error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	var out rules
	in := bufio.NewScanner(f)
	for n := 1; in.Scan(); n++ {
		line := strings.TrimSpace(in.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		if _, err := path.Match(line, ""); err != nil || line[0] == '!' || strings.Contains(line, "**") {
			return nil, fmt.Errorf("%s, line %d: %q is not a name or a path, in which * stands for anything but a slash", file, n, line)
		}
		out = append(out, line)
	}
	return out, in.Err()
}

// match goes by the name alone if a rule has no slash, except one at the end,
// which means folders only. Otherwise it goes by the path from the folder.
func (r rules) match(rel string, dir bool) bool {
	return slices.ContainsFunc(r, func(rule string) bool {
		rule, only := strings.CutSuffix(rule, "/")
		if only && !dir {
			return false
		}
		of := rel
		if !strings.Contains(rule, "/") {
			of = path.Base(rel)
		}
		ok, _ := path.Match(strings.TrimPrefix(rule, "/"), of)
		return ok
	})
}

// without says what was left out, or nothing.
func (p *parcel) without() string {
	var out []string
	for what, n := range p.out {
		if n > 1 {
			what = fmt.Sprintf("%s (%d)", what, n)
		}
		out = append(out, what)
	}
	if len(out) == 0 {
		return ""
	}
	slices.Sort(out)
	return "; left out: " + strings.Join(out, ", ")
}

func (p *parcel) write(w io.Writer) error {
	out := tar.NewWriter(w)
	for _, x := range p.items {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: x.name, Size: x.size, Mode: int64(x.mode), ModTime: x.at, Format: tar.FormatPAX}
		if x.dir {
			h.Typeflag, h.Name = tar.TypeDir, h.Name+"/"
		}
		if err := out.WriteHeader(h); err != nil {
			return fmt.Errorf("%s: %w", x.name, err)
		}
		if x.dir {
			continue
		}
		if err := x.copy(out); err != nil {
			return err
		}
	}
	return out.Close()
}

func (x *item) copy(w io.Writer) error {
	if x.from == "" {
		_, err := io.WriteString(w, x.text)
		return err
	}
	f, err := os.Open(x.from)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.CopyN(w, f, x.size); err == io.EOF {
		return fmt.Errorf("%s changed while it was being sent", x.from)
	} else if err != nil {
		return err
	}
	return nil
}

// room makes sure that the server takes files, and that many.
func (c *client) room(ctx context.Context, p *parcel) error {
	var info api.ServerInfo
	if err := c.call(ctx, "GET", "/server", nil, &info); err != nil {
		return err
	}
	switch {
	case info.MaxUpload == 0:
		return errors.New("the server is too old to take files with a job; it needs version 0.8 or newer")
	case p.size > int64(info.MaxUpload):
		return fmt.Errorf("%s, %s, is more than the %s that the server takes with one job. Leave some out with a file %s, or put large data into a workspace",
			count(p.files, "file"), api.Bytes(p.size).Human(), info.MaxUpload.Human(), ignoreFile)
	}
	return nil
}

func (c *client) upload(ctx context.Context, p *parcel) (u api.Upload, err error) {
	out, in := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		err := p.write(in)
		in.CloseWithError(err)
		packed <- err
	}()
	resp, err := c.request(ctx, "POST", "/uploads", http.Header{"Content-Type": {"application/x-tar"}}, out)
	out.Close()
	if bad := <-packed; bad != nil && !errors.Is(bad, io.ErrClosedPipe) {
		if err == nil {
			resp.Body.Close()
		}
		return u, bad
	} else if err != nil {
		return u, err
	}
	return u, decode(resp, &u)
}

// submitParcel sends files, and starts a job with them. If that is refused,
// they do not stay on the server.
func (c *client) submitParcel(ctx context.Context, project string, p *parcel, spec api.RunSpec) (r api.Run, err error) {
	check := spec
	check.Upload = "x"
	if err := check.Normalize(); err != nil { // Better now than after a long time of sending.
		return r, err
	}
	u, err := c.upload(ctx, p)
	if err != nil {
		return r, err
	}
	spec.Upload = u.ID
	r, err = c.submit(ctx, project, "runs", spec)
	if e := new(api.Error); errors.As(err, &e) && e.Status < 500 {
		c.call(context.WithoutCancel(ctx), "DELETE", "/uploads/"+url.PathEscape(u.ID), nil, nil) // If this fails, they go after a day.
	}
	return r, err
}

func (a *app) submitWith(ctx context.Context, c *client, project string, send []string, spec api.RunSpec) (r api.Run, err error) {
	if len(send) == 0 {
		return c.submit(ctx, project, "runs", spec)
	}
	p, err := pack("", send)
	if err == nil {
		err = p.check()
	}
	if err != nil {
		return r, err
	}
	if err := c.room(ctx, p); err != nil {
		return r, err
	}
	fmt.Fprintf(a.err, "sending %s, %s%s\n", count(p.files, "file"), api.Bytes(p.size).Human(), p.without())
	return c.submitParcel(ctx, project, p, spec)
}
