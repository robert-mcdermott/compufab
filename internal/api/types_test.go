package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestImageNames(t *testing.T) {
	for _, ref := range []string{"busybox", "python:3.12-slim-bookworm", "registry.example.org:5000/lab/tool_x@sha256:" + strings.Repeat("ab", 32),
		"[2001:db8::1]:5000/a/b:v1..2", "sha256:0123abcd"} {
		if s := (RunSpec{Image: ref}); s.Normalize() != nil {
			t.Errorf("%s: refused", ref)
		}
	}
	// These would lead to another address of the container runtime, or are not names at all.
	for _, ref := range []string{"", "../containers/x", "a/../../info", "a//b", "a/./b", "%2e%2e/info", "a?b", "a#b", "a b", "-v", "a\nb", "/a", strings.Repeat("a", 501)} {
		if s := (RunSpec{Image: ref}); s.Normalize() == nil {
			t.Errorf("%q: accepted", ref)
		}
	}
}

func TestCheckShared(t *testing.T) {
	for _, x := range []struct {
		workspace, path, outputs string
		ok                       bool
	}{
		{"shared/lab", "", "", true},
		{"shared/lab", "/data", "/results", true},
		{"shared/lab", "/home/me", "", false},
		{"shared/lab", "", "/tmp/a/b", false},
		{"main", "/home/me", "/tmp/a/b", true}, // One's own files. There is nothing to get at.
		{"main", HomePath, "", false},
		{"main", "", HelperPath + "/x", false},
	} {
		s := RunSpec{Image: "a", Workspace: x.workspace, WorkspacePath: x.path, Outputs: x.outputs}
		if err := s.Normalize(); (err == nil) != x.ok {
			t.Errorf("%+v: %v", x, err)
		}
	}
}

func TestBytes(t *testing.T) {
	for in, want := range map[string]Bytes{
		"512MiB": 512 << 20, "1.5GiB": 3 << 29, "512m": 512 << 20, "2G": 2 << 30, "1 TiB": 1 << 40, "1000": 1000, "0": 0,
	} {
		got, err := ParseBytes(in)
		if err != nil || got != want {
			t.Errorf("%s: got %d %v", in, got, err)
		}
		var back Bytes
		if b, _ := json.Marshal(got); json.Unmarshal(b, &back) != nil || back != got {
			t.Errorf("%s: does not survive JSON", in)
		}
	}
	for _, in := range []string{"", "2GB", "lots", "-1", "NaN", "Inf", "1e30", "MiB"} {
		if got, err := ParseBytes(in); err == nil {
			t.Errorf("%q: accepted as %d", in, got)
		}
	}
}
