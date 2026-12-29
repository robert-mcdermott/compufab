package agent

import (
	"strings"
	"testing"

	"compufab/internal/api"
)

// An image that others have downloaded is still not for everyone.
func TestForbiddenImages(t *testing.T) {
	rules := []api.LoginRule{{Registry: "ghcr.io/acme"}, {Registry: "ghcr.io/ours", Mine: true}}
	private, digest := "ghcr.io/acme/tool:1", "ghcr.io/acme/tool@sha256:0123"
	for _, x := range []struct {
		image string
		names []string
		found bool
		says  string // Empty if it may run.
	}{
		{private, []string{private}, true, "may not use the images at ghcr.io/acme"},
		{private, nil, false, "may not use the images at ghcr.io/acme"},
		{"tool:1", []string{private, digest}, true, "is from ghcr.io/acme"}, // As Podman finds it.
		{"acme/tool:1", []string{private}, true, "is from ghcr.io/acme"},
		{"sha256:4567", []string{private}, true, "is from ghcr.io/acme"},
		{"sha256:4567", []string{digest}, true, "is from ghcr.io/acme"},
		{"sha256:4567", nil, true, "has no name"},
		{"sha256:4567", []string{"busybox:1"}, true, ""},
		{"tool:1", nil, false, ""},
		{"busybox:1", []string{"docker.io/library/busybox:1", private}, true, ""}, // The same content is there under both.
		{"built-here", []string{"localhost/built-here:latest"}, true, ""},
		{"ghcr.io/ours/tool", []string{"ghcr.io/ours/tool:latest"}, true, ""},
		{"tool", []string{"ghcr.io/ours/tool:latest"}, true, ""},
	} {
		got := forbidden(rules, x.image, x.names, x.found)
		if x.says == "" && got != "" || !strings.Contains(got, x.says) {
			t.Errorf("%s, found as %q: %q", x.image, x.names, got)
		}
	}
	if got := forbidden(nil, "sha256:4567", nil, true); got != "" {
		t.Error("without any logins:", got)
	}
}
