package api

import (
	"cmp"
	"maps"
	"regexp"
	"strings"
	"time"
)

// TeamApp is an app that belongs to a project instead of a person. All members
// of the project can open it. It keeps its address, and starts again by itself.
type TeamApp struct {
	Name        string     `json:"name"` // Part of its address.
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Project     string     `json:"project"`
	State       TeamState  `json:"state"`
	Reason      string     `json:"reason,omitempty"`
	CanOpen     bool       `json:"can_open"` // Whether the one who asks is in the project.
	ReadyAt     *time.Time `json:"ready_at,omitempty"`

	Manage *TeamAppDetails `json:"manage,omitempty"` // Only administrators see this.
}

// TeamAppDetails is what administrators see of a team app.
type TeamAppDetails struct {
	Template string `json:"template"`
	Version  int    `json:"version"`            // The version of the template that it uses.
	Latest   int    `json:"latest,omitempty"`   // The newest one. 0 if the app is not in the catalog any more.
	Previous int    `json:"previous,omitempty"` // The version before the last update, if there was one.

	Settings TeamAppSettings `json:"settings"`
	Secrets  []string        `json:"secrets"` // The names of secret variables. Nobody can read what they contain.
	Spec     RunSpec         `json:"spec"`    // What comes of the template and the settings, without the secrets.

	Run       string     `json:"run,omitempty"` // The run it has now, or had last.
	Node      string     `json:"node,omitempty"`
	FilesOn   string     `json:"files_on,omitempty"`   // The machine that has its files.
	FilesSize Bytes      `json:"files_size,omitempty"` // What they take up, if known.
	Restarts  int        `json:"restarts,omitempty"`   // How often it ended and was started again, since the last change.
	LastEnd   string     `json:"last_end,omitempty"`   // Why it ended the last time.
	LastEndAt *time.Time `json:"last_end_at,omitempty"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
}

// TeamAppSettings change what a template says. What is left out comes from there.
type TeamAppSettings struct {
	Title     string            `json:"title,omitempty"`
	CPUs      float64           `json:"cpus,omitempty"`
	Memory    Bytes             `json:"memory,omitempty"`
	Disk      Bytes             `json:"disk,omitempty"`
	GPUs      *int              `json:"gpus,omitempty"` // 0 means none, even if the template has some.
	GPUModel  *string           `json:"gpu_model,omitempty"`
	GPUMemory *Bytes            `json:"gpu_memory,omitempty"`
	Env       map[string]string `json:"env,omitempty"`      // Added to the variables of the template.
	NoFiles   bool              `json:"no_files,omitempty"` // It keeps no files, so any machine will do.
}

// NewTeamApp asks for one.
type NewTeamApp struct {
	Name     string `json:"name"`
	Project  string `json:"project"`
	Template string `json:"template"`
	TeamAppSettings
	Secrets map[string]string `json:"secrets,omitempty"` // Variables that nobody can read again.
}

// TeamAppChange changes one. Settings replace all those that there were.
type TeamAppChange struct {
	Version  *int              `json:"version,omitempty"` // Of its template. 0 means the newest.
	Settings *TeamAppSettings  `json:"settings,omitempty"`
	Secrets  map[string]string `json:"secrets,omitempty"` // Only those to set.
	Remove   []string          `json:"remove_secrets,omitempty"`
}

// VisitorHeader tells an app who is using it.
const VisitorHeader = "CompuFab-User"

// TeamState is how a team app is doing.
type TeamState string

const (
	TeamRunning     TeamState = "running" // It can be opened.
	TeamStarting    TeamState = "starting"
	TeamWaiting     TeamState = "waiting"  // For room, or for the machine with its files.
	TeamStopping    TeamState = "stopping" // To stay so, or to start again with new settings.
	TeamStopped     TeamState = "stopped"  // By an administrator.
	TeamUnreachable TeamState = "unreachable"
)

// TeamStateOf is that of an app whose run is not final.
func TeamStateOf(r Run) TeamState {
	switch r.State {
	case Queued:
		return TeamWaiting
	case Stopping:
		return TeamStopping
	case Unreachable:
		return TeamUnreachable
	case Running:
		if r.App != nil && r.App.Ready {
			return TeamRunning
		}
	}
	return TeamStarting
}

var (
	teamAppName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)
	runID       = regexp.MustCompile(`^[a-z2-7]{10}$`)
)

// CheckTeamAppName accepts what can be part of a host name and is not like the
// ID of a run, since those are at such addresses too.
func CheckTeamAppName(name string) error {
	if !teamAppName.MatchString(name) {
		return &FieldError{"name", "must be 1 to 40 lowercase letters, digits or dashes, and start and end with a letter or digit"}
	}
	if runID.MatchString(name) {
		return &FieldError{"name", "looks like the ID of a run; make it a little longer or shorter, or add a dash"}
	}
	return nil
}

// TeamSpec is the run that a team app gets.
func (t *Template) TeamSpec(name string, s TeamAppSettings) (RunSpec, error) {
	x := t.Spec()
	x.Name = cmp.Or(strings.TrimSpace(s.Title), x.Name)
	x.CPUs, x.Memory, x.Disk = cmp.Or(s.CPUs, x.CPUs), cmp.Or(s.Memory, x.Memory), cmp.Or(s.Disk, x.Disk)
	x.ChangeGPUs(s.GPUs, s.GPUModel, s.GPUMemory)
	x.Env = maps.Clone(x.Env)
	if x.Env == nil {
		x.Env = map[string]string{}
	}
	maps.Copy(x.Env, s.Env)
	x.App.IdleAfter = 0
	if t.Workspace != "" && !s.NoFiles {
		x.Workspace, x.WorkspacePath = name, t.Workspace
	}
	x.OnNodeLoss = Rerun // With files, it only runs where these are, so there are never two.
	return x, x.Normalize()
}

// ChangeGPUs applies what someone wants instead of what a template says.
func (s *RunSpec) ChangeGPUs(n *int, model *string, memory *Bytes) {
	if n != nil {
		if s.GPUs = *n; s.GPUs == 0 { // What the template says about them no longer matters.
			s.GPUModel, s.GPUMemory = "", 0
		}
	}
	if model != nil {
		s.GPUModel = *model
	}
	if memory != nil {
		s.GPUMemory = *memory
	}
}
