package api

import (
	"encoding/json"
	"fmt"
	"math"
	"path"
	"reflect"
	"strings"
	"time"
)

// Waiting explains why a queued run has not started.
type Waiting struct {
	Summary  string     `json:"summary"`
	Position int        `json:"position"` // 1 is first in line.
	Node     string     `json:"node,omitempty"`
	StartsBy *time.Time `json:"starts_by,omitempty"` // The latest, if time limits promise one.
	Nodes    []Verdict  `json:"nodes,omitempty"`     // Only when asking about one run.
}

// Verdict is why a run is not on a particular node.
type Verdict struct {
	Node string `json:"node"`
	Why  string `json:"why"`
}

// Outputs describes the files a run left behind.
type Outputs struct {
	State     string     `json:"state"` // "pending" until they have been copied, then "ready", and in the end maybe "deleted".
	Files     int        `json:"files"`
	Size      Bytes      `json:"size"`
	Note      string     `json:"note,omitempty"`
	Until     *time.Time `json:"until,omitempty"` // When they will be deleted, if ever.
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// Upload is a set of files on the server that a job can be started with, once.
type Upload struct {
	ID        string    `json:"id"`
	Files     int       `json:"files"`
	Size      Bytes     `json:"size"`
	Note      string    `json:"note,omitempty"`
	ExpiresAt time.Time `json:"expires_at"` // Then they are deleted, unless a job has them.
}

// Sent describes the files that were sent with a run. They stay as long as its
// outputs.
type Sent struct {
	Files     int        `json:"files"`
	Size      Bytes      `json:"size"`
	Until     *time.Time `json:"until,omitempty"` // When they will be deleted, if ever.
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// Keep is how many days after a run logs and outputs are deleted. 0 means that
// they stay for good.
type Keep struct {
	LogDays    int `json:"log_days"`
	OutputDays int `json:"output_days"`
}

func (k Keep) String() string {
	return "logs " + KeptFor(k.LogDays) + ", outputs " + KeptFor(k.OutputDays)
}

// KeptFor says for how long something is kept.
func KeptFor(days int) string {
	switch days {
	case 0:
		return "for good"
	case 1:
		return "for 1 day"
	}
	return fmt.Sprintf("for %d days", days)
}

// Storage is what runs have left on the server.
type Storage struct {
	Keep    Keep   `json:"keep"`
	Logs    Bytes  `json:"logs"`
	Outputs Bytes  `json:"outputs"`
	Sent    Bytes  `json:"sent"`           // Files that were sent with jobs. They go when the outputs do.
	Free    *Bytes `json:"free,omitempty"` // On the same disk, if known.
}

// OutputFile is one file among a run's outputs.
type OutputFile struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// OutputList is a run's files, or the first of them if there are very many.
type OutputList struct {
	Files     []OutputFile `json:"files"`
	Truncated bool         `json:"truncated,omitempty"`
}

// Amount is some capacity.
type Amount struct {
	CPUs   float64 `json:"cpus"`
	Memory Bytes   `json:"memory"`
	Disk   Bytes   `json:"disk,omitempty"` // In an offer, 0 means not known and so not limited.
	GPUs   int     `json:"gpus,omitempty"`
}

// MilliCPUs is the CPU amount in thousandths, so that sums stay exact.
func (a Amount) MilliCPUs() int64 { return int64(math.Round(a.CPUs * 1000)) }

// Offer is what a machine's owner lets the pool use.
type Offer struct {
	Amount
	Images []string `json:"allow_images,omitempty"`
	Shares []string `json:"shares,omitempty"` // Shared storages it has, by name.
	Paused bool     `json:"paused,omitempty"` // Also outside the hours in which its owner lends it.

	Lending *Lending `json:"lending,omitempty"` // If its owner set hours.
}

// Lending is when a machine's owner lends it to the pool. The times have the
// machine's own time zone. Until is set while it takes new work, unless that
// has no end, and From while it does not. If its owner has paused it, both are
// missing.
type Lending struct {
	Hours   []string   `json:"hours"`
	AtEnd   string     `json:"at_end"` // "finish" or "stop": what running work does then.
	Until   *time.Time `json:"until,omitempty"`
	From    *time.Time `json:"from,omitempty"`
	StopsAt *time.Time `json:"stops_at,omitempty"` // When what still runs is stopped. Set some time before.
}

// NodeState is whether a node takes new work, and if not, why.
type NodeState string

const (
	NodeReady    NodeState = "ready"
	NodeDraining NodeState = "draining" // An operator is emptying it.
	NodePaused   NodeState = "paused"   // Its owner wants it back.
	NodeProblem  NodeState = "problem"
	NodeOffline  NodeState = "offline"
)

// Pool sums up the nodes that take new work.
type Pool struct {
	Nodes    int    `json:"nodes"`
	Ready    int    `json:"ready"`
	Offered  Amount `json:"offered"`
	Reserved Amount `json:"reserved"`
	Free     Amount `json:"free"`
	// Largest is the most one run could get now, since a run must fit on one
	// node.
	Largest     Amount `json:"largest"`
	LargestNode string `json:"largest_node,omitempty"`
	Queued      int    `json:"queued"`
}

// Roles a user can have.
const (
	Admin  = "admin"
	Member = "member"
)

type User struct {
	Name     string     `json:"name"`
	Role     string     `json:"role"`
	Disabled bool       `json:"disabled,omitempty"`
	Password bool       `json:"password"` // Whether one is set.
	Projects []string   `json:"projects"`
	Created  *time.Time `json:"created_at,omitempty"`
	Identity *Identity  `json:"identity,omitempty"` // For shared storage.
	// Connected is what the sign-in provider calls them, if they connected
	// their account there with this one.
	Connected string `json:"connected,omitempty"`
}

// Me is the signed-in user.
type Me struct {
	User
	// ChoosePassword is whether they may set a password without giving the
	// current one: they have none, or came with a link from an administrator.
	ChoosePassword bool `json:"choose_password"`
}

type NewUser struct {
	Name     string   `json:"name"`
	Role     string   `json:"role"`
	Projects []string `json:"projects"`
}

type UserChange struct {
	Role     *string `json:"role"`
	Disabled *bool   `json:"disabled"`
	// Identity replaces the user's IDs for shared storage. A user ID of 0
	// takes them away.
	Identity *Identity `json:"identity"`
}

// SignInCode lets its holder sign in once as one user.
type SignInCode struct {
	User      string    `json:"user"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// SignIn starts a session with a password or a code. Asking for a token
// returns an API token instead of a browser cookie.
type SignIn struct {
	User      string `json:"user"`
	Password  string `json:"password"`
	Code      string `json:"code"`
	TokenName string `json:"token_name"`
}

// SignInOptions says how people can sign in besides a password or a link.
type SignInOptions struct {
	Provider string `json:"provider,omitempty"` // Its name.
}

// SignInElsewhere begins to sign in through the provider. To is the portal's
// page to show afterwards, such as "#/apps".
type SignInElsewhere struct {
	To string `json:"to"`
}

// SignInAddress is where the browser has to go.
type SignInAddress struct {
	Address string `json:"address"`
}

type PasswordChange struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

// Token describes an API token. Token itself is shown only once.
type Token struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Token     string     `json:"token,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	LastUsed  *time.Time `json:"last_used_at,omitempty"`
}

type NewToken struct {
	Name string `json:"name"`
}

// Quota limits what a project holds at once. Zero means no limit.
type Quota struct {
	CPUs   float64 `json:"cpus"`
	Memory Bytes   `json:"memory"`
	GPUs   int     `json:"gpus"`
	Runs   int     `json:"runs"`
}

type Project struct {
	Name    string   `json:"name"`
	Quota   Quota    `json:"quota"`
	Used    Quota    `json:"used"`
	Queued  int      `json:"queued"`
	Members []string `json:"members"`
}

type NewProject struct {
	Name  string `json:"name"`
	Quota Quota  `json:"quota"`
}

// ServerInfo is what a client needs to set up another client.
type ServerInfo struct {
	Version     string `json:"version"`
	Fingerprint string `json:"fingerprint"`
	Install     string `json:"install,omitempty"`    // The command that installs the same version, if it is a release.
	MaxUpload   Bytes  `json:"max_upload,omitempty"` // The most that can be sent with one job. A server older than 0.8 takes no files.
	Address     string `json:"address,omitempty"`    // Where other machines probably reach it, for people who know it as localhost.
}

// AuditEntry records who did what.
type AuditEntry struct {
	Seq    int64     `json:"seq"`
	At     time.Time `json:"at"`
	User   string    `json:"user,omitempty"`
	Action string    `json:"action"`
	Target string    `json:"target,omitempty"`
	Detail string    `json:"detail,omitempty"`
	From   string    `json:"from,omitempty"` // Network address.
}

// Duration reads and writes as text such as "1h30m".
type Duration time.Duration

func (d Duration) String() string { return shortDuration(time.Duration(d)) }

func shortDuration(d time.Duration) string {
	s := d.String()
	for _, tail := range []string{"m0s", "h0m"} { // "2h0m0s" becomes "2h".
		if len(s) > len(tail) && s[len(s)-len(tail):] == tail {
			s = s[:len(s)-2]
		}
	}
	return s
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func (d *Duration) UnmarshalJSON(data []byte) error {
	var s string
	bad := &json.UnmarshalTypeError{Value: string(data), Type: reflect.TypeFor[Duration]()} // See Explain.
	if json.Unmarshal(data, &s) != nil {
		return bad
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return bad
	}
	*d = Duration(v)
	return nil
}

// Allows reports whether the owner lets image run. In a pattern "*" stands
// for anything, including "/". But only a pattern that names a registry allows
// images from others than the usual one: "ubuntu*" must not mean an image at
// ubuntu.example.org.
func (o Offer) Allows(image string) bool {
	flat := func(s string) string { return strings.ReplaceAll(s, "/", "\x00") }
	from := registry(image)
	for _, p := range o.Images {
		if ok, _ := path.Match(flat(p), flat(image)); !ok {
			continue
		}
		at, _, more := strings.Cut(p, "/")
		if p == "*" || from == "" || more && at == "*" {
			return true
		} else if ok, _ := path.Match(registry(p), from); ok {
			return true
		}
	}
	return len(o.Images) == 0
}

// registry is the host that an image comes from, if its name or a pattern has
// one. The container runtime tells them apart in the same way.
func registry(image string) string {
	if at, _, more := strings.Cut(image, "/"); more && (strings.ContainsAny(at, ".:") || at == "localhost") {
		return at
	}
	return ""
}

// MetricsToken is what a monitoring system needs to read /metrics. The server's
// built-in certificate is for ServerName, whatever address leads there.
type MetricsToken struct {
	Token      string `json:"token"`
	CA         string `json:"ca"`
	ServerName string `json:"server_name"`
}
