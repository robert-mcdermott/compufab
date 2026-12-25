// Package api holds the types shared by the server, agent and CLI.
package api

import (
	"encoding/json"
	"fmt"
	"math"
	"path"
	"regexp"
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

	// TimeLimit stops the run after this long. Runs with one can start sooner,
	// because the scheduler knows when they will be gone.
	TimeLimit Duration `json:"time_limit,omitempty"`
	// OnNodeLoss says what to do if the node disappears: "wait" for it to come
	// back, or "rerun" the work elsewhere. Rerunning may run it twice.
	OnNodeLoss string `json:"on_node_loss,omitempty"`
	// Outputs is the directory whose files are kept when the run ends.
	Outputs string `json:"outputs,omitempty"`
}

// MilliCPUs is the CPU request in thousandths, so that sums stay exact.
func (s RunSpec) MilliCPUs() int64 { return int64(math.Round(s.CPUs * 1000)) }

// FieldError says which part of a request is wrong.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return e.Field + ": " + e.Message }

const minMemory = 16 << 20

// Values for RunSpec.OnNodeLoss, and the default for RunSpec.Outputs.
const (
	Wait           = "wait"
	Rerun          = "rerun"
	DefaultOutputs = "/outputs"
)

func outputsPath(p string) bool {
	if len(p) > 1000 || !path.IsAbs(p) || path.Clean(p) != p || p == "/" || strings.ContainsFunc(p, unicode.IsControl) {
		return false
	}
	top := strings.SplitN(p, "/", 3)[1]
	return top != "proc" && top != "sys" && top != "dev"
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
	switch {
	case s.Image == "" || strings.ContainsAny(s.Image, " \t\r\n?#") || strings.HasPrefix(s.Image, "-"):
		return &FieldError{"image", "must be a container image reference"}
	case len(s.Name) > 100 || strings.ContainsFunc(s.Name, func(r rune) bool { return r < ' ' || r == 0x7f }):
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
	case !outputsPath(s.Outputs):
		return &FieldError{"outputs", "must be an absolute path to a directory of its own, such as /outputs"}
	}
	for k, v := range s.Env {
		if !envName.MatchString(k) || strings.ContainsRune(v, 0) {
			return &FieldError{"env", fmt.Sprintf("%q is not a valid variable", k)}
		}
	}
	return nil
}

// Run is a run as the API shows it.
type Run struct {
	ID         string     `json:"id"`
	Project    string     `json:"project"`
	User       string     `json:"user"`
	Spec       RunSpec    `json:"spec"`
	State      State      `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Waiting    *Waiting   `json:"waiting,omitempty"`
	Node       string     `json:"node,omitempty"`
	Attempt    int        `json:"attempt,omitempty"`
	Outputs    *Outputs   `json:"outputs,omitempty"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	AssignedAt *time.Time `json:"assigned_at,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Node is a worker as the API shows it.
type Node struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	State      NodeState  `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Draining   bool       `json:"draining"` // Set by an operator, whatever the state.
	Info       NodeInfo   `json:"info"`
	Reserved   Amount     `json:"reserved"`
	ActiveRuns int        `json:"active_runs"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

// NodeInfo is what an agent reports about its machine.
type NodeInfo struct {
	CPUs    int    `json:"cpus"`
	Memory  Bytes  `json:"memory"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Runtime string `json:"runtime"`
	Agent   string `json:"agent"`

	Offer   Offer  `json:"offer"`
	Problem string `json:"problem,omitempty"` // Why it cannot take work.
}

// Snapshot is everything an agent knows. Agents send a full one every time
// something changes, so a missed message never leaves the server wrong.
type Snapshot struct {
	Node NodeInfo    `json:"node"`
	Runs []RunStatus `json:"runs"`
}

// RunStatus is an agent's view of one run.
type RunStatus struct {
	ID         string     `json:"id"`
	State      State      `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Lost       bool       `json:"lost,omitempty"` // It failed because of the node, not by itself.
	ExitCode   *int       `json:"exit_code,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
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
	if err := json.Unmarshal(data, &s); err != nil {
		var n json.Number
		if json.Unmarshal(data, &n) != nil {
			return &FieldError{"memory", "must be a size such as \"512MiB\""}
		}
		s = n.String()
	}
	v, err := ParseBytes(s)
	if err != nil {
		return &FieldError{"memory", err.Error()}
	}
	*b = v
	return nil
}
