package api

import (
	"strings"
	"testing"
)

func TestWhereImagesAre(t *testing.T) {
	for in, want := range map[string][2]string{
		"busybox":                               {"docker.io/library/busybox", "docker.io/library/busybox"},
		"busybox:1.37":                          {"docker.io/library/busybox", "docker.io/library/busybox:1.37"},
		"acme/tool:1":                           {"docker.io/acme/tool", "docker.io/acme/tool:1"},
		"index.docker.io/acme/tool":             {"docker.io/acme/tool", "docker.io/acme/tool"},
		"docker.io/busybox":                     {"docker.io/library/busybox", "docker.io/library/busybox"},
		"GHCR.io/acme/tool:1.4":                 {"ghcr.io/acme/tool", "ghcr.io/acme/tool:1.4"},
		"localhost/tool":                        {"localhost/tool", "localhost/tool"},
		"registry.example.org:5000/a/b/c:v2":    {"registry.example.org:5000/a/b/c", "registry.example.org:5000/a/b/c:v2"},
		"registry.example.org:5000/a":           {"registry.example.org:5000/a", "registry.example.org:5000/a"},
		"ghcr.io/acme/tool:1.4@sha256:0123abcd": {"ghcr.io/acme/tool", "ghcr.io/acme/tool:1.4@sha256:0123abcd"},
		"ghcr.io/acme/tool@sha256:0123abcd":     {"ghcr.io/acme/tool", "ghcr.io/acme/tool@sha256:0123abcd"},
		"sha256:0123abcd":                       {"docker.io/library/sha256", "docker.io/library/sha256:0123abcd"},
	} {
		if got := [2]string{Repository(in), FullImage(in)}; got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

func TestLoginFor(t *testing.T) {
	rules := []LoginRule{{"ghcr.io/acme", true}, {"ghcr.io/acme/secret", false}, {"docker.io/acme", true}, {"registry.example.org:5000", true}}
	for image, want := range map[string]string{
		"ghcr.io/acme/tool:1": "ghcr.io/acme", "ghcr.io/acme/secret/x": "ghcr.io/acme/secret", "ghcr.io/acme/secret": "ghcr.io/acme/secret", "ghcr.io/acme/secrets": "ghcr.io/acme",
		"ghcr.io/acme2/tool": "", "ghcr.io/other": "", "acme/tool": "docker.io/acme", "busybox": "", "registry.example.org:5000/x": "registry.example.org:5000", "registry.example.org/x": "",
		"registry.example.org:5000.evil.example/x": "",
	} {
		got := ""
		if r := LoginFor(rules, image); r != nil {
			got = r.Registry
		}
		if got != want {
			t.Errorf("%s: %q, not %q", image, got, want)
		}
	}
}

func TestCleanRegistry(t *testing.T) {
	for in, want := range map[string]string{
		" https://GHCR.io/Acme/ ": "ghcr.io/acme", "ghcr.io": "ghcr.io", "localhost:5000/a": "localhost:5000/a", "https://index.docker.io/v1/": "docker.io",
		"index.docker.io/acme": "docker.io/acme", "a.example.org:443/x/y-z": "a.example.org:443/x/y-z",
	} {
		if got, err := CleanRegistry(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "acme", "acme/tool", "ghcr.io/acme/tool:1", "ghcr.io/../x", "ghcr.io//x", "user@ghcr.io", "ghcr.io/a b", "-x.io", "ghcr.io/*", "ghcr.io?x", strings.Repeat("a", 300) + ".io"} {
		if got, err := CleanRegistry(in); err == nil {
			t.Errorf("%q was read as %q", in, got)
		}
	}
}
