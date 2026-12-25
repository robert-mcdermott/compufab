package cli

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func archive(t *testing.T, files ...tar.Header) *bytes.Buffer {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, h := range files {
		h.Size = 2
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("hi")[:h.Size])
	}
	w.Close()
	return &b
}

func TestUnpack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "place")
	n, err := unpack(dir, archive(t, tar.Header{Name: "sub/", Typeflag: tar.TypeDir}, tar.Header{Name: "sub/a", Typeflag: tar.TypeReg, Mode: 0o755},
		tar.Header{Name: "deep/er/b", Typeflag: tar.TypeReg}))
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "deep/er/b")); err != nil || string(b) != "hi" {
		t.Fatal(string(b), err)
	}
	if _, err := unpack(dir, archive(t, tar.Header{Name: "sub/a", Typeflag: tar.TypeReg})); err == nil {
		t.Fatal("replaced a file")
	}
}

func TestUnpackStaysInside(t *testing.T) {
	top := t.TempDir()
	dir := filepath.Join(top, "in")
	os.Mkdir(dir, 0o755)
	os.Symlink(top, filepath.Join(dir, "out")) // Already there, pointing outside.
	for _, name := range []string{"../a", "/a", "x/../../a", "out/a"} {
		unpack(dir, archive(t, tar.Header{Name: name, Typeflag: tar.TypeReg}))
	}
	if _, err := os.Stat(filepath.Join(top, "a")); err == nil {
		t.Fatal("wrote outside the directory")
	}
	if _, err := unpack(dir, archive(t, tar.Header{Name: "../a", Typeflag: tar.TypeReg})); err == nil {
		t.Fatal("did not complain")
	}
}
