// Package api holds the types shared by the server, agent and CLI.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// State is where a run is in its life.
type State string

const (
	Queued    State = "queued"
	Assigned  State = "assigned"
	Preparing State = "preparing"
	Running   State = "running"
	Succeeded State = "succeeded"
	Failed    State = "failed"
	Cancelled State = "cancelled"

	// Stopping and Unreachable are shown to users but never stored. They
	// describe an active run that is being stopped, or whose node is away.
	Stopping    State = "stopping"
	Unreachable State = "unreachable"
)

// Cause is why a run failed, for counting. Its reason has the details.
type Cause string

const (
	CauseExit    Cause = "exit_code"  // The program itself ended with an error.
	CauseMemory  Cause = "memory"     // It needed more than it had asked for.
	CauseDisk    Cause = "disk"       // The same.
	CauseTime    Cause = "time_limit" // The same.
	CauseKilled  Cause = "killed"     // Something killed it, perhaps for its memory.
	CauseImage   Cause = "image"      // Its image could not be downloaded.
	CauseStart   Cause = "start"      // Its container could not be made or started.
	CauseMachine Cause = "machine"    // The machine was lost, or its owner took it back.
	CauseOther   Cause = "other"      // Its agent is older than this list.
)

var Causes = []Cause{CauseExit, CauseMemory, CauseDisk, CauseTime, CauseKilled, CauseImage, CauseStart, CauseMachine, CauseOther}

// Final reports whether a run has ended for good.
func (s State) Final() bool { return s == Succeeded || s == Failed || s == Cancelled }

// RunSpec is what a user asks for.
type RunSpec struct {
	Name    string            `json:"name,omitempty"`
	Image   string            `json:"image"`
	Command []string          `json:"command,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	CPUs    float64           `json:"cpus,omitempty"`
	Memory  Bytes             `json:"memory,omitempty"`
	// Disk is how much the run may write on its machine, counting its
	// workspace if that is there too. The agent measures it now and then, so a
	// fast writer can briefly exceed it.
	Disk Bytes `json:"disk,omitempty"`
	// GPUs is how many whole GPUs to reserve. GPUModel and GPUMemory say what
	// each of them must be, or have, at least.
	GPUs      int    `json:"gpus,omitempty"`
	GPUModel  string `json:"gpu_model,omitempty"`
	GPUMemory Bytes  `json:"gpu_memory,omitempty"`

	// TimeLimit stops the run after this long. Runs with one can start sooner,
	// because the scheduler knows when they will be gone.
	TimeLimit Duration `json:"time_limit,omitempty"`
	// OnNodeLoss says what to do if the node disappears: "wait" for it to come
	// back, or "rerun" the work elsewhere. Rerunning may run it twice.
	OnNodeLoss string `json:"on_node_loss,omitempty"`
	// Outputs is the directory whose files are kept when the run ends.
	Outputs string `json:"outputs,omitempty"`

	// Upload is the ID of files that were sent to the server before. They are in
	// SentPath when the run starts, which is also where its command begins.
	Upload string `json:"upload,omitempty"`

	// Workspace names files that outlive the run, and WorkspacePath is where
	// the container finds them.
	Workspace     string `json:"workspace,omitempty"`
	WorkspacePath string `json:"workspace_path,omitempty"`

	App *App `json:"app,omitempty"` // Set by the server when launching a template.
}

// MilliCPUs is the CPU request in thousandths, so that sums stay exact.
func (s RunSpec) MilliCPUs() int64 { return int64(math.Round(s.CPUs * 1000)) }

// FieldError says which part of a request is wrong.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return e.Field + ": " + e.Message }

// Explain turns a decoding error about one of this package's types into one
// that names the field and says what belongs there.
func Explain(err error) error {
	var wrong *json.UnmarshalTypeError
	if !errors.As(err, &wrong) || wrong.Field == "" {
		return err
	}
	switch wrong.Type {
	case reflect.TypeFor[Bytes]():
		return &FieldError{wrong.Field, `must be a size such as "512MiB"`}
	case reflect.TypeFor[Duration]():
		return &FieldError{wrong.Field, `must be a duration such as "90m" or "2h"`}
	}
	return &FieldError{wrong.Field, "has the wrong type"}
}

const minMemory = 16 << 20 // Also the least disk.

// Values for RunSpec.OnNodeLoss, and the default for RunSpec.Outputs.
const (
	Wait           = "wait"
	Rerun          = "rerun"
	DefaultOutputs = "/outputs"
)

// SentPath is where a run finds the files that were sent with it.
const SentPath = "/job"

var uploadID = regexp.MustCompile(`^[a-z0-9]{1,40}$`)

// GPUVariable asks NVIDIA's own container runtime for GPUs. The agent sets it to
// give none, because where that runtime is the default, an image or a person
// could otherwise take GPUs that nobody assigned.
const GPUVariable = "NVIDIA_VISIBLE_DEVICES"

var imageText = regexp.MustCompile(`^[A-Za-z0-9[][A-Za-z0-9._:/@+[\]-]{0,499}$`)

// isImage accepts what can be an image. Its name becomes part of addresses that
// the agent asks the container runtime for, so it must not lead elsewhere.
func isImage(ref string) bool {
	return imageText.MatchString(ref) && !slices.ContainsFunc(strings.Split(ref, "/"), func(part string) bool { return strings.Trim(part, ".") == "" })
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// Normalize fills in defaults and checks the request.
func (s *RunSpec) Normalize() error {
	if s.CPUs == 0 {
		s.CPUs = 1
	}
	if s.Memory == 0 {
		s.Memory = 1 << 30
	}
	if s.Disk == 0 {
		s.Disk = 5 << 30
	}
	switch {
	case !isImage(s.Image):
		return &FieldError{"image", "must be a container image reference"}
	case len(s.Name) > 100 || strings.ContainsFunc(s.Name, unicode.IsControl):
		return &FieldError{"name", "must be at most 100 printable characters"}
	case !(s.CPUs >= 0.01 && s.CPUs <= 4096):
		return &FieldError{"cpus", "must be between 0.01 and 4096"}
	case s.Memory < minMemory:
		return &FieldError{"memory", "must be at least 16MiB"}
	}
	if s.OnNodeLoss == "" {
		s.OnNodeLoss = Wait
	}
	if s.Outputs == "" {
		s.Outputs = DefaultOutputs
	}
	switch {
	case s.OnNodeLoss != Wait && s.OnNodeLoss != Rerun:
		return &FieldError{"on_node_loss", `must be "wait" or "rerun"`}
	case s.TimeLimit < 0 || s.TimeLimit > 0 && time.Duration(s.TimeLimit) < time.Second:
		return &FieldError{"time_limit", "must be at least 1s"}
	case !ownDirectory(s.Outputs):
		return &FieldError{"outputs", "must be an absolute path to a directory of its own, such as /outputs"}
	}
	if err := s.checkGPUs(); err != nil {
		return err
	}
	if err := s.normalizeFiles(); err != nil {
		return err
	}
	if s.App != nil {
		if err := s.App.normalize(); err != nil {
			return err
		}
	}
	for k, v := range s.Env {
		if !envName.MatchString(k) || strings.ContainsRune(v, 0) {
			return &FieldError{"env", fmt.Sprintf("%q is not a valid variable", k)}
		}
		if k == GPUVariable {
			return &FieldError{"env", k + " cannot be set; to get GPUs, ask for them with gpus"}
		}
	}
	return nil
}

// AssistantHeader is how a program that starts a run for an AI assistant says
// which one that is.
const AssistantHeader = "CompuFab-Assistant"

// Run is a run as the API shows it.
type Run struct {
	ID         string     `json:"id"`
	Project    string     `json:"project"`
	User       string     `json:"user"`
	Spec       RunSpec    `json:"spec"`
	State      State      `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	StopsAt    *time.Time `json:"stops_at,omitempty"` // Set shortly before its machine's owner takes that back.
	Waiting    *Waiting   `json:"waiting,omitempty"`
	Node       string     `json:"node,omitempty"`
	Attempt    int        `json:"attempt,omitempty"`
	GPUs       []GPU      `json:"gpus,omitempty"`    // Those it holds, or held at its end.
	GPUUse     *GPUUse    `json:"gpu_use,omitempty"` // Once measured.
	Use        *Use       `json:"use,omitempty"`     // While it runs, once measured.
	Sent       *Sent      `json:"sent,omitempty"`    // The files that were sent with it.
	Outputs    *Outputs   `json:"outputs,omitempty"`
	App        *AppStatus `json:"app,omitempty"`       // While an app is running.
	LockedBy   string     `json:"locked_by,omitempty"` // Who asked that it not be stopped.
	Assistant  string     `json:"assistant,omitempty"` // The AI assistant that started it for its user, by its own account.
	TeamApp    string     `json:"team_app,omitempty"`  // The app of a team that it belongs to, instead of to a person.
	ExitCode   *int       `json:"exit_code,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	AssignedAt *time.Time `json:"assigned_at,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`

	LogUntil     *time.Time `json:"log_until,omitempty"` // When its log will be deleted, if ever.
	LogDeletedAt *time.Time `json:"log_deleted_at,omitempty"`
}

// Node is a worker as the API shows it.
type Node struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	State      NodeState `json:"state"`
	Reason     string    `json:"reason,omitempty"`
	Draining   bool      `json:"draining"` // Set by an operator, whatever the state.
	Info       NodeInfo  `json:"info"`
	Reserved   Amount    `json:"reserved"`
	Holds      []Hold    `json:"holds,omitempty"` // What makes up Reserved, oldest first.
	ActiveRuns int       `json:"active_runs"`
	Workspaces int       `json:"workspaces"` // How many live there.
	// WorkspaceDisk is what they hold, if known. It is part of what is reserved.
	WorkspaceDisk Bytes      `json:"workspace_disk,omitempty"`
	LastSeenAt    *time.Time `json:"last_seen_at,omitempty"`
}

// NodeInfo is what an agent reports about its machine.
type NodeInfo struct {
	CPUs    int    `json:"cpus"`
	Memory  Bytes  `json:"memory"`
	OS      string `json:"os"`
	HostOS  string `json:"host_os,omitempty"` // Its own system, if its containers run in a virtual machine with another one.
	Arch    string `json:"arch"`
	Runtime string `json:"runtime"`
	Agent   string `json:"agent"`

	Offer   Offer  `json:"offer"`
	Problem string `json:"problem,omitempty"` // Why it cannot take work.

	GPUs   []GPU  `json:"gpus,omitempty"`    // All it has, also those that runs cannot get.
	NoGPUs string `json:"no_gpus,omitempty"` // Why it cannot offer the GPUs it has, if so.

	Level  int    `json:"level,omitempty"`   // What the agent knows how to do. See AgentLevel.
	NoApps string `json:"no_apps,omitempty"` // Why it cannot run apps, if so.
}

// AgentLevel goes up when runs can ask for something that older agents would
// silently leave out. Level 1 brought apps, workspaces and disk limits, and
// level 2 files that are sent with a job, and level 3 logins for images. GPUs needed no new level, since an
// agent that does not know them reports none.
const AgentLevel = 3

// Snapshot is everything an agent knows. Agents send a full one every time
// something changes, so a missed message never leaves the server wrong.
type Snapshot struct {
	Node NodeInfo    `json:"node"`
	Runs []RunStatus `json:"runs"`
	// Volumes is what each workspace on the machine holds, by the name of its
	// volume. Agents that do not measure this leave it out.
	Volumes map[string]Bytes `json:"volumes,omitempty"`
}

// RunStatus is an agent's view of one run.
type RunStatus struct {
	ID         string     `json:"id"`
	State      State      `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Lost       bool       `json:"lost,omitempty"`       // It failed because of the node, not by itself.
	TakenBack  bool       `json:"taken_back,omitempty"` // Lost because the machine's owner wanted it back.
	Cause      Cause      `json:"cause,omitempty"`
	WantsFiles bool       `json:"wants_files,omitempty"` // Its container is there, and waits for the files that were sent with it.
	WantsLogin bool       `json:"wants_login,omitempty"` // It is about to download its image, and needs the login for that.
	ExitCode   *int       `json:"exit_code,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	ReadyAt    *time.Time `json:"ready_at,omitempty"` // When an app first answered.
	Busy       bool       `json:"busy,omitempty"`     // An app has just been computing something.
	GPU        *GPUUse    `json:"gpu,omitempty"`
	Use        *Use       `json:"use,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`

	// What it takes up until it ends. The server knows that by itself, unless
	// it was restored from a backup that is older than the run.
	Holds *Holding `json:"holds,omitempty"`
}

type Holding struct {
	Amount
	Devices []string `json:"devices,omitempty"` // The IDs of its GPUs.
}

type EnrollRequest struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	CSR   string `json:"csr"`
}

type EnrollResponse struct {
	NodeID string `json:"node_id"`
	Cert   string `json:"cert"`
	CA     string `json:"ca"`
}

type JoinToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Error is the body of every failed API call.
type Error struct {
	Status  int    `json:"-"`
	Message string `json:"error"`
	Field   string `json:"field,omitempty"`
}

func (e *Error) Error() string {
	if e.Field != "" {
		return e.Field + ": " + e.Message
	}
	return e.Message
}

// NoAnswer says in plain words why a server could not be asked.
func NoAnswer(server string, err error) error {
	var u *url.Error // It repeats the whole request.
	if !errors.As(err, &u) || errors.Is(err, context.Canceled) {
		return err
	}
	if u.Timeout() {
		return fmt.Errorf("%s does not answer. Is that the server's address, and can this machine reach it?", server)
	}
	return fmt.Errorf("cannot reach %s: %w", server, u.Err)
}

// Bytes is a size that reads and writes as text such as "512MiB".
type Bytes int64

var units = []struct {
	name string
	size int64
}{{"TiB", 1 << 40}, {"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}}

// ParseBytes reads "512MiB", "1.5GiB", the short forms "512m" and "2G", or a
// plain number of bytes. All units are powers of 1024.
func ParseBytes(s string) (Bytes, error) {
	num, mult := strings.TrimSpace(s), int64(1)
	for _, u := range units {
		cut := ""
		if strings.HasSuffix(num, u.name) {
			cut = u.name
		} else if n := len(num); n > 0 && strings.EqualFold(num[n-1:], u.name[:1]) {
			cut = num[n-1:]
		}
		if cut != "" {
			num, mult = strings.TrimSpace(strings.TrimSuffix(num, cut)), u.size
			break
		}
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || !(f >= 0) || f*float64(mult) >= 1<<62 {
		return 0, fmt.Errorf("%q is not a size such as 512MiB or 2GiB", s)
	}
	return Bytes(math.Round(f * float64(mult))), nil
}

// String is exact, so it survives a round trip.
func (b Bytes) String() string {
	for _, u := range units {
		if b != 0 && int64(b)%u.size == 0 {
			return strconv.FormatInt(int64(b)/u.size, 10) + u.name
		}
	}
	return strconv.FormatInt(int64(b), 10)
}

// Human is rounded, for display.
func (b Bytes) Human() string {
	for _, u := range units {
		if int64(b) >= u.size {
			return strconv.FormatFloat(math.Round(float64(b)/float64(u.size)*10)/10, 'f', -1, 64) + " " + u.name
		}
	}
	return strconv.FormatInt(int64(b), 10) + " B"
}

func (b Bytes) MarshalJSON() ([]byte, error) { return json.Marshal(b.String()) }

func (b *Bytes) UnmarshalJSON(data []byte) error {
	var s string
	bad := &json.UnmarshalTypeError{Value: string(data), Type: reflect.TypeFor[Bytes]()} // See Explain.
	if err := json.Unmarshal(data, &s); err != nil {
		var n json.Number
		if json.Unmarshal(data, &n) != nil {
			return bad
		}
		s = n.String()
	}
	v, err := ParseBytes(s)
	if err != nil {
		return bad
	}
	*b = v
	return nil
}
