package cli

import (
	"archive/tar"
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"compufab/internal/api"
)

// tree makes files that have their own path as content.
func tree(t *testing.T, dir string, files ...string) {
	t.Helper()
	for _, name := range files {
		text := name
		if before, after, ok := strings.Cut(name, "="); ok {
			name, text = before, after
		}
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// packed is what arrives, with a slash after directories.
func packed(t *testing.T, dir string, paths ...string) ([]string, *parcel, error) {
	t.Helper()
	p, err := pack(dir, paths)
	if err == nil {
		err = p.check()
	}
	if err != nil {
		return nil, nil, err
	}
	var b bytes.Buffer
	if err := p.write(&b); err != nil {
		return nil, nil, err
	}
	var out []string
	for in := tar.NewReader(&b); ; {
		h, err := in.Next()
		if err == io.EOF {
			return out, p, nil
		} else if err != nil {
			t.Fatal(err)
		}
		out = append(out, h.Name)
	}
}

func TestPack(t *testing.T) {
	dir := t.TempDir()
	tree(t, dir, "train.py", "run/a", "run/sub/b", "run/.git/config", "run/node_modules/x/y", "run/sub/__pycache__/z", "other/train.py", "keys/.env", "keys/a", "keys/.env.example")
	if err := os.Symlink("a", filepath.Join(dir, "run", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "other"), filepath.Join(dir, "named")); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ send, want, problem string }{
		{"train.py", "train.py", ""},
		{"run", "run/ run/a run/sub/ run/sub/b", ""},
		{"run/ run train.py", "run/ run/a run/sub/ run/sub/b train.py", ""},
		{"run/sub/b run", "run/ run/a run/sub/ run/sub/b", ""},
		{"run/.git run", "run/ run/.git/ run/.git/config run/a run/sub/ run/sub/b", ""}, // Named, so meant.
		{"run/link run", "run/ run/a run/link run/sub/ run/sub/b", ""},
		{"named", "named/ named/train.py", ""},
		{"keys/.env", ".env", ""},
		{"keys/.env keys", "keys/ keys/.env keys/.env.example keys/a", ""},
		{"keys", "", "often holds passwords or keys"},
		{"train.py other/train.py", "", "two of the files would be called train.py"},
		{"none", "", "no such file"},
		{"run/node_modules/x/y", "y", ""},
		{"/", "", "is not a file or folder that can be sent"},
	} {
		got, _, err := packed(t, dir, strings.Fields(x.send)...)
		if x.problem != "" {
			if err == nil || !strings.Contains(err.Error(), x.problem) {
				t.Errorf("%s: %q %v", x.send, got, err)
			}
			continue
		}
		if err != nil || strings.Join(got, " ") != x.want {
			t.Errorf("%s: %q %v", x.send, got, err)
		}
	}
	_, p, err := packed(t, dir, "run")
	if err != nil || p.files != 2 || p.size != 14 || p.without() != "; left out: .git, __pycache__, links, node_modules" {
		t.Errorf("%+v %q %v", p, p.without(), err)
	}
	// The current folder stands for what is in it.
	if got, _, err := packed(t, filepath.Join(dir, "run"), "."); err != nil || strings.Join(got, " ") != "a sub/ sub/b" {
		t.Errorf("%q %v", got, err)
	}
	if _, _, err := packed(t, dir, ""); err == nil {
		t.Error("an empty name means a folder")
	}
}

func TestIgnoredFiles(t *testing.T) {
	dir := t.TempDir()
	tree(t, dir, ".cfabignore=# Large ones\n\n*.bin\n/data/raw\nresults/\n.env\n", "a.bin", "sub/b.bin", "data/raw/x", "data/raw2", "sub/data/raw", "results/x", "sub/results/y", "notes/results", ".env", "keep")
	want := []string{"data/", "data/raw2", "keep", "notes/", "notes/results", "sub/", "sub/data/", "sub/data/raw"}
	got, p, err := packed(t, dir, ".")
	if err != nil || !slices.Equal(got, want) || p.without() != "; left out: what .cfabignore says (6)" {
		t.Errorf("%q %v", got, err)
	}
	if got, _, err := packed(t, dir, ".", "a.bin"); err != nil || !slices.Contains(got, "a.bin") {
		t.Errorf("%q %v", got, err)
	}
	for _, bad := range []string{"!keep", "a/**/b", "[a"} {
		tree(t, dir, ".cfabignore=x\n"+bad)
		if _, _, err := packed(t, dir, "."); err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Error(bad, err)
		}
	}
	tree(t, dir, ".cfabignore=*")
	if _, _, err := packed(t, dir, "."); err == nil || !strings.Contains(err.Error(), "no files to send; left out: ") {
		t.Error(err)
	}
}

func TestSendWithAJob(t *testing.T) {
	p, h := pretending(t)
	c, err := h.connect()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tree(t, dir, "train.py", "data/x")
	var said bytes.Buffer
	a := &app{err: &said}
	send := []string{filepath.Join(dir, "train.py"), filepath.Join(dir, "data")}
	r, err := a.submitWith(t.Context(), c, "default", send, api.RunSpec{Image: "img"})
	if err != nil || r.Spec.Upload != "up1" || said.String() != "sending 2 files, 14 B\n" {
		t.Fatalf("%+v %v %q", r, err, said.String())
	}
	if !maps.Equal(p.uploads[0], map[string]string{"train.py": "train.py", "data/": "", "data/x": "data/x"}) {
		t.Fatalf("%q", p.uploads)
	}

	// What is wrong with a job is said before anything is sent, if possible.
	if _, err := a.submitWith(t.Context(), c, "default", send, api.RunSpec{Image: "img", Outputs: "/job"}); err == nil || len(p.uploads) != 1 {
		t.Fatal(err, len(p.uploads))
	}
	// If the server refuses the job, it does not keep the files.
	if _, err := a.submitWith(t.Context(), c, "default", send, api.RunSpec{Image: "refused"}); err == nil || !slices.Contains(p.asked, "DELETE /uploads/up2") {
		t.Fatal(err, p.asked)
	}
	p.most = 10
	if _, err := a.submitWith(t.Context(), c, "default", send, api.RunSpec{Image: "img"}); err == nil || !strings.Contains(err.Error(), "2 files, 14 B, is more than the 10 B") {
		t.Fatal(err)
	}
	p.most = 0
	if _, err := a.submitWith(t.Context(), c, "default", send, api.RunSpec{Image: "img"}); err == nil || !strings.Contains(err.Error(), "needs version 0.8") {
		t.Fatal(err)
	}
	if len(p.uploads) != 2 {
		t.Fatal(len(p.uploads))
	}
}

// A file that shrinks while it is sent must not look complete.
func TestFileChangesWhileSent(t *testing.T) {
	p, h := pretending(t)
	c, err := h.connect()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tree(t, dir, "log=0123456789")
	x, err := pack(dir, []string{"log"})
	if err != nil {
		t.Fatal(err)
	}
	tree(t, dir, "log=0")
	if _, err := c.submitParcel(t.Context(), "default", x, api.RunSpec{Image: "img"}); err == nil || !strings.Contains(err.Error(), "log changed while it was being sent") {
		t.Fatal(err)
	}
	if len(p.uploads) != 0 || p.runs[0].ID != "helped" {
		t.Fatal(p.uploads, p.runs[0])
	}
}
