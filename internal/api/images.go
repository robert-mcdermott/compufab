package api

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// This file is about images that can only be downloaded with a login.

// ImageLogin lets machines download private images: those of a whole registry,
// or those below one path there. It never tells the password.
type ImageLogin struct {
	Registry  string     `json:"registry"` // Such as "registry.example.org" or "ghcr.io/acme".
	User      string     `json:"user"`
	Everyone  bool       `json:"everyone,omitempty"` // Whether all projects may use it.
	Projects  []string   `json:"projects"`           // Those that may, if not all.
	ChangedBy string     `json:"changed_by"`
	ChangedAt time.Time  `json:"changed_at"`
	UsedAt    *time.Time `json:"last_used_at,omitempty"` // When a machine last got it for a download.
}

// ImageLoginChange makes a login, or replaces one. Without a password, the one
// that is there stays.
type ImageLoginChange struct {
	User     string   `json:"user"`
	Password string   `json:"password,omitempty"`
	Everyone bool     `json:"everyone,omitempty"`
	Projects []string `json:"projects,omitempty"`
}

// LoginRule tells an agent about a login without giving it.
type LoginRule struct {
	Registry string `json:"registry"`
	Mine     bool   `json:"mine,omitempty"` // Whether the run's project may use it.
}

// Login is what an agent gets for one download. It keeps it nowhere.
type Login struct {
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Problem  string `json:"problem,omitempty"` // Why it gets none, if so.
}

// DockerHub is where images come from whose names have no registry.
const DockerHub = "docker.io"

// splitImage divides an image's name into its place, with the registry, and
// what comes after that: a tag, a digest, both or nothing.
func splitImage(image string) (repository, version string) {
	name := image
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	version = image[len(name):]
	at, rest := registry(name), ""
	if at == "" {
		at, rest = DockerHub, name
	} else {
		rest = name[len(at)+1:]
	}
	if at = strings.ToLower(at); at == "index.docker.io" || at == "registry-1.docker.io" {
		at = DockerHub
	}
	if at == DockerHub && !strings.Contains(rest, "/") {
		rest = "library/" + rest
	}
	return at + "/" + rest, version
}

// Repository is where an image comes from, such as "docker.io/library/python".
func Repository(image string) string { r, _ := splitImage(image); return r }

// FullImage names an image together with its registry.
func FullImage(image string) string { r, v := splitImage(image); return r + v }

// LoginFor finds the rule for an image, or nil if it needs no login. If there
// are several, the one that says most about where it is counts.
func LoginFor(rules []LoginRule, image string) *LoginRule {
	var found *LoginRule
	from := Repository(image)
	for i, r := range rules {
		if within(from, r.Registry) && (found == nil || len(r.Registry) > len(found.Registry)) {
			found = &rules[i]
		}
	}
	return found
}

var registryText = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?(/[a-z0-9]+([._-]+[a-z0-9]+)*)*$`)

// CleanRegistry reads what someone enters as the place of private images.
func CleanRegistry(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://"), "/")
	at, rest, more := strings.Cut(s, "/")
	if at == "index.docker.io" || at == "registry-1.docker.io" {
		if at = DockerHub; more && rest != "v1" { // Docker itself calls it https://index.docker.io/v1/.
			at += "/" + rest
		}
		s = at
	}
	if len(s) > 300 || !registryText.MatchString(s) || registry(s+"/x") == "" {
		return "", &FieldError{"registry", "must be a registry, or a path there, such as ghcr.io/acme"}
	}
	return s, nil
}

// Normalize checks a change, whatever it is for.
func (c *ImageLoginChange) Normalize(registry string) error {
	c.User, c.Password = strings.TrimSpace(c.User), strings.TrimSpace(c.Password)
	slices.Sort(c.Projects)
	c.Projects = slices.Compact(c.Projects)
	switch {
	case c.User == "" || len(c.User) > 255 || strings.ContainsFunc(c.User, func(r rune) bool { return r == ':' || unicode.IsControl(r) }):
		return &FieldError{"user", "must be 1 to 255 characters without a colon"}
	case len(c.Password) > 16<<10:
		return &FieldError{"password", "must be at most 16 KiB"}
	case c.Everyone && len(c.Projects) > 0:
		return &FieldError{"projects", "must be empty if the login is for everyone"}
	case !c.Everyone && len(c.Projects) == 0:
		return &FieldError{"projects", "choose at least one project, or everyone"}
	case registry == DockerHub && !c.Everyone:
		return &FieldError{"projects", "a login for all of Docker Hub has to be for everyone, because other projects could not use its public images any more. For private ones, name where they are, such as docker.io/acme"}
	}
	return nil
}

// For says who may use a login.
func (l ImageLogin) For() string {
	if l.Everyone {
		return "everyone"
	}
	return cmp.Or(strings.Join(l.Projects, ", "), "nobody")
}
