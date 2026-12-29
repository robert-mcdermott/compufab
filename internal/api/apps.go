package api

import (
	"cmp"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// App is what makes a run an app instead of a job. It always comes from a
// template, so that people only open what an administrator approved.
type App struct {
	Template  string   `json:"template"`
	Version   int      `json:"version"`
	Port      int      `json:"port"`                 // Where it listens, inside its container.
	Ready     string   `json:"ready"`                // A path that answers once it can be used.
	Open      string   `json:"open"`                 // The path to show first.
	IdleAfter Duration `json:"idle_after,omitempty"` // Stop it after this long without use. 0 means never.
	// Background are paths that the app's page writes to by itself, even with
	// nobody there. What is sent to them, or below them, does not count as use.
	Background []string `json:"background,omitempty"`
	// Directory is where it keeps files. Without a workspace there, the agent
	// makes an empty one, since the app may not start if there is none.
	Directory string `json:"directory,omitempty"`
}

// AppStatus is the present state of an app that is running.
type AppStatus struct {
	Ready   bool       `json:"ready"`
	ReadyAt *time.Time `json:"ready_at,omitempty"`
	// StopsAt is set shortly before the app stops because nobody uses it.
	StopsAt *time.Time `json:"stops_at,omitempty"`
}

// Template is a recipe for an app. Saving one makes a new version; runs keep
// the version they started with.
type Template struct {
	Name        string            `json:"name"`
	Version     int               `json:"version,omitempty"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Image       string            `json:"image"`
	Command     []string          `json:"command,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	CPUs        float64           `json:"cpus,omitempty"` // The defaults, which a launch can change.
	Memory      Bytes             `json:"memory,omitempty"`
	Disk        Bytes             `json:"disk,omitempty"`
	GPUs        int               `json:"gpus,omitempty"`
	GPUModel    string            `json:"gpu_model,omitempty"`
	GPUMemory   Bytes             `json:"gpu_memory,omitempty"`
	Port        int               `json:"port"`
	Ready       string            `json:"ready,omitempty"`
	Open        string            `json:"open,omitempty"`
	Workspace   string            `json:"workspace,omitempty"` // Where the user's files go. Empty if it keeps none.
	IdleAfter   Duration          `json:"idle_after,omitempty"`
	Background  []string          `json:"background,omitempty"`
	CreatedBy   string            `json:"created_by,omitempty"` // Empty for one that came with CompuFab.
	CreatedAt   *time.Time        `json:"created_at,omitempty"`
}

// Spec is the run that the template describes, without a workspace.
func (t *Template) Spec() RunSpec {
	return RunSpec{Name: t.Title, Image: t.Image, Command: t.Command, Env: t.Env, CPUs: t.CPUs, Memory: t.Memory, Disk: t.Disk,
		GPUs: t.GPUs, GPUModel: t.GPUModel, GPUMemory: t.GPUMemory,
		App: &App{Template: t.Name, Version: t.Version, Port: t.Port, Ready: t.Ready, Open: t.Open, IdleAfter: t.IdleAfter, Background: t.Background, Directory: t.Workspace}}
}

// Normalize fills in defaults and checks the template.
func (t *Template) Normalize() error {
	t.Title = cmp.Or(strings.TrimSpace(t.Title), t.Name)
	if len(t.Description) > 500 {
		return &FieldError{"description", "must be at most 500 characters"}
	}
	if t.Workspace != "" && !ownDirectory(t.Workspace) {
		return &FieldError{"workspace", "must be an absolute path to a directory of its own, such as /workspace"}
	}
	s := t.Spec()
	if t.Workspace != "" {
		s.Workspace, s.WorkspacePath = "any", t.Workspace
	}
	if err := s.Normalize(); err != nil {
		return err
	}
	t.CPUs, t.Memory, t.Disk, t.Ready, t.Open = s.CPUs, s.Memory, s.Disk, s.App.Ready, s.App.Open
	return nil
}

func (a *App) normalize() error {
	if a.Directory != "" && !ownDirectory(a.Directory) {
		return &FieldError{"directory", "must be an absolute path to a directory of its own, such as /workspace"}
	}
	a.Ready, a.Open = cmp.Or(a.Ready, "/"), cmp.Or(a.Open, "/")
	for _, f := range [][2]string{{"ready", a.Ready}, {"open", a.Open}} {
		if u, err := url.ParseRequestURI(f[1]); err != nil || u.Host != "" || !strings.HasPrefix(f[1], "/") || strings.HasPrefix(f[1], "//") {
			return &FieldError{f[0], "must be a path such as /"}
		}
	}
	for _, p := range a.Background {
		if len(p) < 2 || p[0] != '/' || strings.ContainsAny(p, "?# ") {
			return &FieldError{"background", fmt.Sprintf("%q is not a path below /", p)}
		}
	}
	switch {
	case len(a.Background) > 20:
		return &FieldError{"background", "must be at most 20 paths"}
	case a.Port < 1 || a.Port > 65535:
		return &FieldError{"port", "must be between 1 and 65535"}
	case a.IdleAfter < 0 || a.IdleAfter > 0 && time.Duration(a.IdleAfter) < 5*time.Second:
		return &FieldError{"idle_after", "must be at least 5s, or 0 for never"}
	}
	return nil
}

// InBackground reports whether requests to a path do not count as use.
func (a *App) InBackground(path string) bool {
	return slices.ContainsFunc(a.Background, func(p string) bool {
		rest, ok := strings.CutPrefix(path, strings.TrimSuffix(p, "/"))
		return ok && (rest == "" || rest[0] == '/')
	})
}

// Launch starts an app from a template. What is left out comes from there.
type Launch struct {
	Template  string    `json:"template"`
	Name      string    `json:"name,omitempty"`
	CPUs      float64   `json:"cpus,omitempty"`
	Memory    Bytes     `json:"memory,omitempty"`
	Disk      Bytes     `json:"disk,omitempty"`
	GPUs      *int      `json:"gpus,omitempty"` // 0 means none, even if the template has some.
	GPUModel  *string   `json:"gpu_model,omitempty"`
	GPUMemory *Bytes    `json:"gpu_memory,omitempty"`
	TimeLimit Duration  `json:"time_limit,omitempty"`
	IdleAfter *Duration `json:"idle_after,omitempty"`
	// Workspace is the name of one of the user's workspaces, a shared storage
	// such as "shared/lab", or "none". Empty means the workspace "main", which
	// is made if there is none yet.
	Workspace string `json:"workspace,omitempty"`
}

// Names with a meaning of their own for Launch.Workspace and RunSpec.Workspace.
const (
	NoWorkspace      = "none"
	MainWorkspace    = "main"
	SharedPrefix     = "shared/"
	DefaultWorkspace = "/workspace" // Where a job finds one.
)

// Workspace is a place for files that outlive a run. One that is not shared
// lives on a single machine, chosen when it is first used.
type Workspace struct {
	Name     string     `json:"name"`
	Shared   bool       `json:"shared,omitempty"`
	Nodes    []string   `json:"nodes"`          // The machines that have it.
	Runs     []string   `json:"runs,omitempty"` // Unfinished runs that use it.
	Size     Bytes      `json:"size,omitempty"` // What it holds, if known.
	Note     string     `json:"note,omitempty"` // Why it cannot be used, if so.
	Created  *time.Time `json:"created_at,omitempty"`
	LastUsed *time.Time `json:"last_used_at,omitempty"`
}

type NewWorkspace struct {
	Name string `json:"name"`
}

// Identity is a user's numeric IDs on shared storage. Runs that use it run
// under them, so that the permissions there apply as they always do.
type Identity struct {
	UID    int   `json:"uid"`
	GID    int   `json:"gid"`
	Groups []int `json:"groups,omitempty"`
}

func (i Identity) Check() error {
	bad := func(n int) bool { return n < 1 || n >= 1<<32-1 }
	for _, g := range append([]int{i.GID}, i.Groups...) {
		if bad(g) {
			return &FieldError{"identity", "group IDs must be numbers above 0"}
		}
	}
	if bad(i.UID) {
		return &FieldError{"identity", "the user ID must be a number above 0"}
	}
	return nil
}

// Assignment is what the server sends to an agent: the run, and what goes
// with it that its user has no say in.
type Assignment struct {
	RunSpec
	Volume   string    `json:"volume,omitempty"` // Holds the workspace, if that is on this machine.
	Share    string    `json:"share,omitempty"`  // The shared storage to use as one, if it is not.
	User     string    `json:"user,omitempty"`
	Identity *Identity `json:"identity,omitempty"`
	Devices  []GPU     `json:"devices,omitempty"` // The GPUs it gets.
	// Logins are all places of private images, also those that the run may not
	// use, so that it does not get at what others have left on the machine.
	Logins []LoginRule `json:"logins,omitempty"`
}

// ShareName is what an owner may call a shared storage. It appears after
// SharedPrefix and in the names of nothing else.
var ShareName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func ownDirectory(p string) bool {
	if len(p) > 1000 || !path.IsAbs(p) || path.Clean(p) != p || p == "/" || strings.ContainsFunc(p, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return false
	}
	switch top := "/" + strings.SplitN(p, "/", 3)[1]; top {
	case "/proc", "/sys", "/dev", HomePath, HelperPath:
		return false
	}
	return true
}

// What the agent itself puts into containers.
const (
	HomePath   = "/cfab-home" // For runs under a user's own IDs, which own nothing in the image.
	HelperPath = "/.cfab-relay"
)

// CheckShared makes sure that a run with shared storage cannot use the agent to
// get at files there that the user's own IDs do not open. The agent prepares
// and collects directories as root, and the container runtime follows every
// link on the way to them. An image or a run can make links, but none on the
// way to a directory at the top.
func (s *RunSpec) CheckShared() error {
	for _, x := range [][2]string{{"outputs", s.Outputs}, {"workspace_path", s.WorkspacePath}} {
		if !ownDirectory(x[1]) || strings.Count(x[1], "/") != 1 {
			return &FieldError{x[0], "must be a directory at the top, such as /workspace, when shared storage is used"}
		}
	}
	return nil
}

func within(a, b string) bool { return a == b || strings.HasPrefix(a, b+"/") }

func (s *RunSpec) normalizeFiles() error {
	switch {
	case s.Disk < minMemory:
		return &FieldError{"disk", "must be at least 16MiB"}
	case s.Workspace == "" && s.WorkspacePath != "":
		return &FieldError{"workspace_path", "needs a workspace"}
	case s.Upload != "" && !uploadID.MatchString(s.Upload): // It names a file on the server.
		return &FieldError{"upload", "must be the ID that the server gave to the files"}
	case s.Upload != "" && s.App != nil:
		return &FieldError{"upload", "is only for jobs; an app finds files in its workspace"}
	case s.Upload != "" && (within(s.Outputs, SentPath) || within(SentPath, s.Outputs)):
		return &FieldError{"outputs", "must not overlap with " + SentPath + ", where the files are that were sent"}
	case s.Workspace == "":
		return nil
	}
	s.WorkspacePath = cmp.Or(s.WorkspacePath, DefaultWorkspace)
	if !ownDirectory(s.WorkspacePath) {
		return &FieldError{"workspace_path", "must be an absolute path to a directory of its own, such as /workspace"}
	}
	if within(s.WorkspacePath, s.Outputs) || within(s.Outputs, s.WorkspacePath) {
		return &FieldError{"workspace_path", fmt.Sprintf("must not overlap with %s, where outputs go", s.Outputs)}
	}
	if s.Upload != "" && (within(s.WorkspacePath, SentPath) || within(SentPath, s.WorkspacePath)) {
		return &FieldError{"workspace_path", "must not overlap with " + SentPath + ", where the files are that were sent"}
	}
	if strings.HasPrefix(s.Workspace, SharedPrefix) {
		return s.CheckShared()
	}
	return nil
}
