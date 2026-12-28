package agent

import (
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"compufab/internal/api"
)

func TestOffer(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOffer(dir); err == nil {
		t.Fatal("a missing offer must not mean the whole machine")
	}
	for text, problem := range map[string]string{
		`{}`: "", `{"cpus":2,"memory":"4GiB","disk":"50GiB","shares":{"lab":"/mnt/lab","home":"/mnt/home/{user}"}}`: "",
		`{"cpu":2}`: `unknown field`, `{} {}`: "unexpected data", `{"disk":"much"}`: "size", `{"cpus":-1}`: "cpus",
		`{"shares":{"Lab":"/mnt"}}`: "bad name", `{"shares":{"lab":"mnt"}}`: "absolute path", `{"shares":{"lab":"/"}}`: "absolute path",
		`{"shares":{"lab":"/mnt/../etc"}}`: "absolute path", `{"shares":{"lab":"/mnt/{name}"}}`: "absolute path",
	} {
		if err := os.WriteFile(OfferPath(dir), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOffer(dir); (err == nil) != (problem == "") || err != nil && !strings.Contains(err.Error(), problem) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

// What a machine's owner has not offered stays out of reach, whoever asks.
func TestLinksInShares(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"/home/ann/files", "/home/bob/files", "/big/carl/files", "/lab/data", "/tmp/ann"} {
		if err := os.MkdirAll(dir+d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Whoever runs these tests stands for root. The mode says who else may write.
	if err := errors.Join(os.Symlink(dir+"/big/carl", dir+"/home/carl"), os.Chmod(dir+"/home/bob", 0o775),
		os.Chmod(dir+"/lab", 0o770), os.Chmod(dir+"/tmp", 0o777|os.ModeSticky)); err != nil {
		t.Fatal(err)
	}
	a := &Agent{dir: dir}
	if err := (Offer{Shares: map[string]string{"home": dir + "/home/{user}", "files": dir + "/home/{user}/files", "lab": dir + "/lab",
		"data": dir + "/lab/data", "tmp": dir + "/tmp/{user}"}}).Save(dir); err != nil {
		t.Fatal(err)
	}
	try := func(share, user, problem string) {
		t.Helper()
		if p, err := a.sharePath(share, user); (err == nil) != (problem == "") || err != nil && !strings.Contains(err.Error(), problem) {
			t.Error(share, user, p, err)
		}
	}
	try("home", "ann", "")
	try("home", "bob", "")
	try("home", "carl", "")
	try("home", "dan", "has no")
	try("home", "..", "cannot be part")
	try("files", "ann", "")
	try("files", "bob", "/home/bob must belong to root")
	try("files", "carl", "")
	try("lab", "ann", "") // Its place is the owner's choice.
	try("data", "ann", "/lab must belong to root")
	try("tmp", "ann", "")
	if err := os.Chmod(dir+"/big", 0o777); err != nil {
		t.Fatal(err)
	}
	try("home", "carl", "/big must belong to root")
}

// What is in workspaces counts, once each, also if the server does not know it.
func TestDiskWithWorkspaces(t *testing.T) {
	const gib = 1 << 30
	info := api.NodeInfo{CPUs: 8, Memory: 8 * gib, Offer: api.Offer{Amount: api.Amount{CPUs: 8, Memory: 8 * gib, Disk: 100 * gib}}}
	m := &Manager{runs: map[string]*run{}, policy: func() (api.NodeInfo, error) { return info, nil }}
	m.volumes.kept = map[string]api.Bytes{"cfab-ws-a": 50 * gib, "cfab-ws-b": 20 * gib}
	spec := func(volume string, disk api.Bytes) api.Assignment {
		s := api.Assignment{RunSpec: api.RunSpec{Image: "x", Command: []string{"x"}, Disk: disk * gib, CPUs: 1, Memory: gib}, Volume: volume}
		if volume != "" {
			s.Workspace = "main"
		}
		return s
	}
	try := func(volume string, disk api.Bytes, ok bool) {
		t.Helper()
		s := spec(volume, disk)
		if err := m.allowed(&s); (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "the workspaces there") {
			t.Errorf("%q %d GiB: %v", volume, disk, err)
		}
	}
	try("", 30, true)
	try("", 31, false)
	try("cfab-ws-new", 31, false)
	try("cfab-ws-a", 80, true) // It may add 30 GiB.
	try("cfab-ws-a", 81, false)
	// The files of an unfinished run's workspace are not counted twice, and those of a finished one stay.
	busy := &run{rec: record{RunStatus: api.RunStatus{State: api.Running}, Spec: spec("cfab-ws-a", 60)}}
	m.runs["busy"] = busy
	try("", 20, true)
	try("", 21, false)
	busy.rec.State = api.Succeeded
	try("", 30, true)
	// Where they take up more than is offered now, their owners still get at them.
	info.Offer.Disk = 60 * gib
	try("cfab-ws-a", 50, true)
	try("cfab-ws-a", 51, false)
	try("", 1, false)
}

// The agent checks what a server sends, which may be up to no good.
func TestUntrustedServer(t *testing.T) {
	m := &Manager{ctx: t.Context(), runs: map[string]*run{}, declined: map[string]error{}, log: slog.New(slog.DiscardHandler),
		policy: func() (api.NodeInfo, error) {
			return api.NodeInfo{GPUs: []api.GPU{{ID: "GPU-1", SharesMemory: true}}, Offer: api.Offer{Amount: api.Amount{CPUs: 1, Memory: 1 << 30}, Shares: []string{"lab"}, Images: []string{"good/*"}}}, nil
		}}
	good := func() api.Assignment {
		return api.Assignment{RunSpec: api.RunSpec{Image: "good/x", CPUs: 0.5, Memory: 1 << 29, Workspace: "shared/lab"}, Share: "lab", Identity: &api.Identity{UID: 5, GID: 5}}
	}
	for name, change := range map[string]func(*api.Assignment){
		"no IDs":               func(a *api.Assignment) { a.Identity = nil },
		"root":                 func(a *api.Assignment) { a.Identity.UID = 0 },
		"root's group":         func(a *api.Assignment) { a.Identity.Groups = []int{0} },
		"deep outputs":         func(a *api.Assignment) { a.Workspace, a.Outputs = "main", "/tmp/a/b" },
		"over the agent's own": func(a *api.Assignment) { a.Workspace, a.WorkspacePath = "main", api.HomePath },
		"another share":        func(a *api.Assignment) { a.Share = "other" },
		"another image":        func(a *api.Assignment) { a.Image = "bad/x" },
		"image is an address":  func(a *api.Assignment) { a.Image = "good/../../containers/x" },
		"any volume":           func(a *api.Assignment) { a.Share, a.Identity, a.Volume = "", nil, "someone-elses" },
		"too much memory":      func(a *api.Assignment) { a.Memory = 2 << 30 },
	} {
		a := good()
		if change(&a); m.Ensure("aaaaaaaaaa", a) == nil {
			t.Errorf("%s: accepted", name)
		}
		clear(m.declined)
	}
	// A GPU that uses the machine's memory does so whatever the server says.
	a := good()
	a.GPUs, a.GPUMemory, a.Devices = 1, 100<<30, []api.GPU{{ID: "GPU-1"}}
	if err := m.Ensure("aaaaaaaaaa", a); err == nil || !strings.Contains(err.Error(), "more than the machine's owner offers") {
		t.Error(err)
	}
	a = good()
	if err := a.Normalize(); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(a.CheckShared(), m.allowed(&a)); err != nil {
		t.Error(err)
	}
}

func TestOfferShares(t *testing.T) {
	o := Offer{Shares: map[string]string{"lab": "/mnt/lab", "home": "/mnt/home/{user}/files"}}
	if p, err := o.sharePath("home", "ann"); p != "/mnt/home/ann/files" || err != nil {
		t.Error(p, err)
	}
	for _, x := range [][2]string{{"home", ".."}, {"home", "a/b"}, {"home", ""}, {"other", "ann"}} {
		if p, err := o.sharePath(x[0], x[1]); err == nil {
			t.Errorf("%q gives %s", x, p)
		}
	}
	for path, root := range map[string]string{"/mnt/lab": "/mnt/lab", "/mnt/home/{user}/files": "/mnt/home", "/mnt/u-{user}": "/mnt"} {
		if got := shareRoot(path); got != root {
			t.Errorf("%s: %s", path, got)
		}
	}
	machine := api.NodeInfo{CPUs: 8, Memory: 100}
	got := o.on(machine, 70, []string{"lab", "gone"})
	if got.CPUs != 8 || got.Memory != 90 || got.Disk != 70 || !slices.Equal(got.Shares, []string{"lab"}) {
		t.Errorf("%+v", got)
	}
	o.CPUs, o.Memory, o.Disk = 99, 50, 10
	if got := o.on(machine, 70, nil); got.CPUs != 8 || got.Memory != 50 || got.Disk != 10 {
		t.Errorf("%+v", got)
	}
}
