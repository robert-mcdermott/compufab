package server

import (
	"archive/tar"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"compufab/internal/agent"
	"compufab/internal/api"
)

// Two people compete for a full pool. The second sees what they wait for and
// starts when the first is done.
func TestTwoPeopleCompete(t *testing.T) {
	w := newWorld(t).up()
	w.add("node-2")
	admin := w.token
	w.become("ann", "default")
	ann := w.token
	first := []api.Run{w.submit(api.RunSpec{CPUs: 4, Command: []string{"wait:a"}}), w.submit(api.RunSpec{CPUs: 4, Command: []string{"wait:b"}})}
	for _, r := range first {
		w.until(r.ID, api.Running)
	}
	w.token = admin
	w.become("bob", "default")
	r := w.submit(api.RunSpec{CPUs: 2, Command: []string{"say:hello"}})
	if r.State != api.Queued || r.Waiting.Position != 1 || !strings.Contains(r.Reason, "needs 2 CPUs and 1 GiB") || len(r.Waiting.Nodes) != 2 {
		t.Fatalf("%+v %+v", r, r.Waiting)
	}
	for _, v := range r.Waiting.Nodes {
		if !strings.HasPrefix(v.Why, "0 CPUs and ") {
			t.Fatalf("%+v", r.Waiting.Nodes)
		}
	}
	var p api.Pool
	w.must("GET", "/pool", nil, 200, &p)
	if p.Offered.CPUs != 8 || p.Reserved.CPUs != 8 || p.Free.CPUs != 0 || p.Queued != 1 || p.Ready != 2 {
		t.Fatalf("%+v", p)
	}
	bob := w.token
	w.token = ann
	w.must("POST", "/runs/"+first[0].ID+"/stop", nil, 202, nil)
	w.token = bob
	if got := w.log(r.ID); got != "hello\n" {
		t.Fatal(got)
	}
}

func TestQuota(t *testing.T) {
	w := newWorld(t).up()
	w.must("POST", "/projects", `{"name":"lab","quota":{"cpus":2,"memory":"4GiB"}}`, 201, nil)
	submit := func(cpus float64, status int) (r api.Run) {
		w.must("POST", "/projects/lab/runs", api.RunSpec{Image: "img", CPUs: cpus, Command: []string{"wait:never"}}, status, &r)
		return r
	}
	a := submit(1.5, 201)
	w.until(a.ID, api.Running)
	b := submit(1, 201)
	if b.State != api.Queued || b.Reason != "waiting for project lab, which is at its limit: 1.5 of 2 CPUs in use, and this needs 1" {
		t.Fatalf("%+v", b)
	}
	submit(3, 400) // Never possible.
	var ps []api.Project
	w.must("GET", "/projects", nil, 200, &ps)
	if lab := ps[1]; lab.Used.CPUs != 1.5 || lab.Used.Runs != 1 || lab.Queued != 1 {
		t.Fatalf("%+v", lab)
	}
	w.must("PUT", "/projects/lab/quota", `{"cpus":3}`, 204, nil)
	w.until(b.ID, api.Running)
	w.must("PUT", "/projects/lab/quota", `{"cpus":-1}`, 400, nil)
	w.must("POST", "/projects", `{"name":"lab"}`, 409, nil)
	w.must("POST", "/projects", `{"name":"No spaces"}`, 400, nil)
}

func TestDrain(t *testing.T) {
	w := newWorld(t).up()
	going := w.submit(script("wait:go", "say:done"))
	w.until(going.ID, api.Running)
	w.must("POST", "/nodes/node-1/drain", nil, 204, nil)
	w.nodeState("node-1", api.NodeDraining)
	next := w.submit(script("say:next"))
	if next.State != api.Queued || next.Waiting.Nodes[0].Why != "taking no new work" {
		t.Fatalf("%+v %+v", next, next.Waiting)
	}
	w.rt.release("go")
	if got := w.log(going.ID); got != "done\n" { // Work already there finishes.
		t.Fatal(got)
	}
	w.stopServer() // An empty node stays closed, also after a restart.
	w.startServer()
	w.nodeState("node-1", api.NodeDraining)
	if r := w.get(next.ID); r.State != api.Queued {
		t.Fatalf("%+v", r)
	}
	w.must("POST", "/nodes/node-1/resume", nil, 204, nil)
	w.until(next.ID, api.Succeeded)
	w.must("POST", "/nodes/nope/drain", nil, 404, nil)
}

func TestOwnerDecides(t *testing.T) {
	w := newWorld(t).up()
	w.offer(agent.Offer{CPUs: 2, Memory: 3 << 30, Images: []string{"img", "registry.example.org/*"}})
	w.eventually("the offer to arrive", func() bool { return w.nodeNamed("node-1").Info.Offer.CPUs == 2 })
	if o := w.nodeNamed("node-1").Info.Offer; o.Memory != 3<<30 {
		t.Fatalf("%+v", o)
	}
	for spec, text := range map[string]string{
		`{"image":"img","cpus":3}`:        "no machine in the pool offers that much",
		`{"image":"img","memory":"4GiB"}`: "no machine in the pool offers that much",
		`{"image":"evil"}`:                "no machine that is large enough allows the image evil",
	} {
		if status, body := w.call("POST", "/projects/default/runs", spec); status != 400 || !strings.Contains(string(body), text) {
			t.Errorf("%s: %d %s", spec, status, body)
		}
	}
	a, b, c := w.submit(script("wait:a")), w.submit(script("wait:b")), w.submit(script("wait:c"))
	w.until(a.ID, api.Running)
	w.until(b.ID, api.Running)
	if r := w.get(c.ID); r.State != api.Queued {
		t.Fatalf("the offer was exceeded: %+v", r)
	}

	w.offer(agent.Offer{Paused: true})
	w.nodeState("node-1", api.NodePaused)
	w.rt.release("a")
	w.until(a.ID, api.Succeeded)
	time.Sleep(200 * time.Millisecond)
	if r := w.get(c.ID); r.State != api.Queued || r.Waiting.Nodes[0].Why != "paused by its owner" {
		t.Fatalf("%+v", r)
	}

	// A broken file must not be read as "take everything".
	if err := os.WriteFile(agent.OfferPath(w.agentDir()), []byte(`{"cpu": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w.nodeState("node-1", api.NodeProblem)
	// Nor may a missing one, which editors can leave for a moment.
	w.offer(agent.Offer{Paused: true})
	w.nodeState("node-1", api.NodePaused)
	os.Remove(agent.OfferPath(w.agentDir()))
	w.nodeState("node-1", api.NodeProblem)
	w.eventually("the reason", func() bool { // The scheduler renews it a moment later.
		r := w.get(c.ID)
		return r.State == api.Queued && r.Waiting.Nodes[0].Why == "its offer file cannot be read"
	})
	w.offer(agent.Offer{})
	w.until(c.ID, api.Running)
	w.rt.release("b")
	w.until(b.ID, api.Succeeded)
}

// The server sends work before it has heard of a change. The agent refuses,
// and nothing is lost or started.
func TestAgentDeclines(t *testing.T) {
	w := newWorld(t).up()
	var ids []string
	for i := range 20 { // Whichever is in flight when the pause arrives.
		if i == 10 {
			w.offer(agent.Offer{Paused: true})
		}
		ids = append(ids, w.submit(api.RunSpec{CPUs: 0.1, Memory: 16 << 20, Command: []string{"say:ok"}}).ID)
	}
	w.nodeState("node-1", api.NodePaused)
	for _, id := range ids[10:] {
		if w.rt.count(id) != 0 {
			t.Error("started after the pause")
		}
	}
	w.offer(agent.Offer{})
	for _, id := range ids {
		if got := w.log(id); got != "ok\n" || w.get(id).State != api.Succeeded || w.rt.count(id) > 1 {
			t.Errorf("%s: %q %+v", id, got, w.get(id))
		}
	}
}

func TestOwnerTakesTheMachineBack(t *testing.T) {
	w := newWorld(t).up()
	fixed := w.submit(script("wait:never"))
	moves := w.submit(api.RunSpec{OnNodeLoss: api.Rerun, Command: []string{"say:part", "wait:never"}})
	w.until(fixed.ID, api.Running)
	w.until(moves.ID, api.Running)
	m := w.add("node-2")
	w.offer(agent.Offer{Paused: true, Evict: true})
	if r := w.until(fixed.ID, api.Failed); r.Reason != "the machine's owner took it back" || w.rt.count(fixed.ID) != 1 || m.rt.count(fixed.ID) != 0 {
		t.Fatalf("%+v", r)
	}
	w.eventually("the other to move", func() bool { return m.rt.running(moves.ID + "-2") })
	m.rt.release("never")
	if got := w.log(moves.ID); got != "part\n"+restarted+"part\n" {
		t.Fatalf("%q", got)
	}
	if r := w.get(moves.ID); r.Attempt != 2 || r.Node != "node-2" || r.State != api.Succeeded {
		t.Fatalf("%+v", r)
	}
	w.eventually("the old copy to be cleaned up", func() bool { return !w.rt.exists(moves.ID) && !w.rt.exists(fixed.ID) })
}

// otherHours is hours of every day that do not include this one.
func otherHours() []string {
	now := time.Now()
	return []string{now.Add(-3*time.Hour).Format("15:04") + "-" + now.Add(-2*time.Hour).Format("15:04")}
}

// Outside its hours a machine takes nothing new. What runs may finish, and what
// waits is told when the machine is back.
func TestLendingHours(t *testing.T) {
	w := newWorld(t).up()
	w.must("POST", "/workspaces", api.NewWorkspace{Name: "data"}, 201, nil)
	r := w.submit(withData("wait:x"))
	w.until(r.ID, api.Running)
	w.offer(agent.Offer{Hours: otherHours()})
	w.nodeState("node-1", api.NodePaused)
	n := w.nodeNamed("node-1")
	l := n.Info.Offer.Lending
	if l == nil || l.From == nil || l.Until != nil || l.StopsAt != nil || l.AtEnd != agent.Finish {
		t.Fatalf("%+v", l)
	}
	back := "its owner lends it again on " + l.From.Format("Monday at 15:04")
	if d := time.Until(*l.From); n.Reason != back || d < 20*time.Hour || d > 22*time.Hour+time.Hour { // An hour more when the clocks change.
		t.Fatalf("%q in %s, want %q", n.Reason, d, back)
	}
	some, pinned, large := w.submit(script("say:x")), w.submit(withData("say:x")), w.submit(script("say:x"))
	for id, want := range map[string]string{
		some.ID:   "waiting for a node: none is taking new work right now. node-1 could run it, and " + back,
		pinned.ID: "waiting for node-1, which has the workspace data: " + back,
		large.ID:  "waiting for a node: none is taking new work right now. node-1 could run it, and " + back,
	} {
		w.eventually(want, func() bool { return w.get(id).Reason == want })
	}
	if got := w.get(r.ID); got.State != api.Running || got.StopsAt != nil {
		t.Fatalf("%+v", got)
	}
	w.rt.release("x")
	w.until(r.ID, api.Succeeded)

	until := time.Now().Add(time.Hour)
	w.offer(agent.Offer{Hours: otherHours(), LendUntil: &until})
	w.until(some.ID, api.Succeeded)
	w.until(pinned.ID, api.Succeeded)
	if l := w.nodeNamed("node-1").Info.Offer.Lending; l == nil || l.Until == nil || !l.Until.Equal(until) || l.From != nil {
		t.Fatalf("%+v", l)
	}
}

// An owner who wants the machine back on time gets it, and its users hear about
// that before. What may move does so, however often this happens.
func TestHoursThatStopWork(t *testing.T) {
	w := newWorld(t).up()
	fixed := w.submit(script("wait:never"))
	moves := w.submit(api.RunSpec{OnNodeLoss: api.Rerun, Command: []string{"wait:never"}})
	w.until(moves.ID, api.Running)
	w.until(fixed.ID, api.Running)
	for i := range maxLosses + 1 {
		end := time.Now().Add(11500 * time.Millisecond) // The last ten seconds are for stopping.
		w.offer(agent.Offer{Hours: otherHours(), AtEnd: agent.Stop, Warn: api.Duration(11500 * time.Millisecond), LendUntil: &end})
		if i == 0 {
			var r api.Run
			w.eventually("the warning", func() bool { r = w.get(fixed.ID); return r.StopsAt != nil })
			if d := r.StopsAt.Sub(end); r.State != api.Running || d < 0 || d > time.Second {
				t.Fatalf("%+v, %s after the end", r, d)
			}
			if got := w.until(fixed.ID, api.Failed); got.Reason != "the hours in which the machine's owner lends it are over" || got.StopsAt != nil {
				t.Fatalf("%+v", got)
			}
		}
		want := "the owner of its machine took that back, so it will start again: "
		w.eventually(want, func() bool { r := w.get(moves.ID); return r.State == api.Queued && strings.HasPrefix(r.Reason, want) })
		w.offer(agent.Offer{})
		w.eventually("it to start again", func() bool { r := w.get(moves.ID); return r.State == api.Running && r.Attempt == i+2 && r.Reason == "" })
	}
}

func TestLostNode(t *testing.T) {
	w := newWorld(t)
	w.stopServer()
	w.opts.LostAfter = 1500 * time.Millisecond
	w.startServer()
	w.up()
	waits := w.submit(script("wait:go", "say:done"))
	reruns := w.submit(api.RunSpec{OnNodeLoss: api.Rerun, Command: []string{"say:start", "wait:go", "say:done"}})
	w.until(waits.ID, api.Running)
	w.until(reruns.ID, api.Running)
	w.eventually("some output", func() bool { _, b := w.call("GET", "/runs/"+reruns.ID+"/logs", nil); return string(b) == "start\n" })
	m := w.add("node-2")
	w.wire.cut(true) // The cable is pulled, but the machine keeps working.
	r := w.until(waits.ID, api.Unreachable)
	if strings.Contains(r.Reason, "start again") {
		t.Fatal(r.Reason)
	}
	w.eventually("the second copy", func() bool { return m.rt.running(reruns.ID + "-2") })
	if m.rt.count(waits.ID+"-2") != 0 || w.get(waits.ID).State != api.Unreachable {
		t.Fatal("a run that did not opt in was started twice")
	}

	// The node returns. Its old copy must go, and must not disturb the new one.
	w.wire.cut(false)
	w.until(waits.ID, api.Running)
	w.eventually("the old copy to go", func() bool { return !w.rt.exists(reruns.ID) })
	if r := w.get(reruns.ID); r.State != api.Running || r.Node != "node-2" || r.Attempt != 2 {
		t.Fatalf("%+v", r)
	}
	m.rt.release("go")
	w.rt.release("go")
	if got := w.log(reruns.ID); got != "start\n"+restarted+"start\ndone\n" {
		t.Fatalf("%q", got)
	}
	if got := w.log(waits.ID); got != "done\n" || w.rt.count(waits.ID) != 1 {
		t.Fatalf("%q", got)
	}
}

// The node returns before a second copy could start, so its work carries on.
func TestLostNodeReturnsInTime(t *testing.T) {
	w := newWorld(t)
	w.stopServer()
	w.opts.LostAfter = 500 * time.Millisecond
	w.startServer()
	w.up()
	r := w.submit(api.RunSpec{OnNodeLoss: api.Rerun, Command: []string{"say:start", "wait:go", "say:done"}})
	w.until(r.ID, api.Running)
	w.wire.cut(true)
	if q := w.until(r.ID, api.Queued); !strings.HasPrefix(q.Reason, "its node was lost, so it will start again: ") || q.Node != "" {
		t.Fatalf("%+v", q)
	}
	w.wire.cut(false)
	w.rt.release("go")
	if got := w.log(r.ID); got != "start\ndone\n" {
		t.Fatalf("%q", got)
	}
	if x := w.get(r.ID); x.State != api.Succeeded || x.Attempt != 1 || w.rt.count(r.ID) != 1 {
		t.Fatalf("%+v", x)
	}
}

// restarted machines report containers that ended with them.
func TestMachineRestarts(t *testing.T) {
	w := newWorld(t).up()
	fixed := w.submit(script("wait:power", "exit:255"))
	moves := w.submit(api.RunSpec{OnNodeLoss: api.Rerun, Command: []string{"wait:power", "exit:255"}})
	w.until(fixed.ID, api.Running)
	w.until(moves.ID, api.Running)
	w.stopAgent()
	for _, id := range []string{fixed.ID, moves.ID} { // As saved under an earlier start of the machine.
		file := filepath.Join(w.agentDir(), "runs", id+".json")
		var rec map[string]any
		data, _ := os.ReadFile(file)
		json.Unmarshal(data, &rec)
		rec["boot"] = "earlier"
		data, _ = json.Marshal(rec)
		os.WriteFile(file, data, 0o600)
	}
	w.rt.release("power")
	w.eventually("the containers to end", func() bool { return !w.rt.running(fixed.ID) && !w.rt.running(moves.ID) })
	w.startAgent()
	if r := w.until(fixed.ID, api.Failed); r.Reason != "the machine restarted while it was running" {
		t.Fatalf("%+v", r)
	}
	// It runs again, and this time ends by itself.
	if r := w.until(moves.ID, api.Failed); r.Reason != "exited with code 255" || r.Attempt != 2 {
		t.Fatalf("%+v", r)
	}
}

// A run that takes every node down with it is not tried forever.
func TestLossesAreLimited(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(api.RunSpec{OnNodeLoss: api.Rerun, Command: []string{"wait:never"}})
	for attempt := 1; attempt <= maxLosses; attempt++ {
		id := api.AssignmentID(r.ID, attempt)
		w.eventually("attempt "+fmt.Sprint(attempt), func() bool { return w.rt.running(id) && w.get(r.ID).State == api.Running })
		w.rt.lose(id)
	}
	if x := w.until(r.ID, api.Failed); x.Attempt != maxLosses || !strings.Contains(x.Reason, "disappeared") {
		t.Fatalf("%+v", x)
	}
}

func TestRemovingANodeMovesItsWork(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(api.RunSpec{OnNodeLoss: api.Rerun, Command: []string{"say:x"}, Image: "slow"})
	w.until(r.ID, api.Failed) // No such image.
	r = w.submit(api.RunSpec{OnNodeLoss: api.Rerun, Command: []string{"wait:never"}})
	w.until(r.ID, api.Running)
	m := w.add("node-2")
	w.must("DELETE", "/nodes/node-1?force=1", nil, 204, nil)
	w.eventually("the run to move", func() bool { return m.rt.running(r.ID + "-2") })
}

// A node may be removed after the scheduler chose it. The run must not go there.
func TestNoRunForARemovedNode(t *testing.T) {
	w := newWorld(t).up()
	w.must("POST", "/nodes/node-1/drain", nil, 204, nil)
	id := w.nodeNamed("node-1").ID
	r := w.submit(script("say:x"))
	w.must("DELETE", "/nodes/node-1", nil, 204, nil)
	if err := w.srv.store.assign(r.ID, id, nil); !errors.Is(err, errNotFound) {
		t.Fatalf("assigned to a node that was removed: %v", err)
	}
	w.add("node-2")
	if got := w.until(r.ID, api.Succeeded); got.Node != "node-2" {
		t.Fatalf("on %s", got.Node)
	}
}

func TestTimeLimit(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(api.RunSpec{TimeLimit: api.Duration(time.Second), Command: []string{"say:hi", "wait:never"}})
	if got := w.log(r.ID); got != "hi\n" {
		t.Fatal(got)
	}
	if r = w.get(r.ID); r.State != api.Failed || r.Reason != "reached its time limit (1s)" {
		t.Fatalf("%+v", r)
	}
	// It also holds when the agent was away at that moment.
	r = w.submit(api.RunSpec{TimeLimit: api.Duration(time.Second), Command: []string{"wait:never"}})
	w.until(r.ID, api.Running)
	w.stopAgent()
	time.Sleep(time.Second)
	w.startAgent()
	if r = w.until(r.ID, api.Failed); r.Reason != "reached its time limit (1s)" {
		t.Fatalf("%+v", r)
	}
}

func TestOutputs(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("write:a.txt=hello", "write:sub/b.txt=world", "exit:1")) // Failed runs may have useful files too.
	w.until(r.ID, api.Failed)
	w.eventually("the outputs", func() bool { r = w.get(r.ID); return r.Outputs != nil && r.Outputs.State == "ready" })
	if r.Outputs.Files != 2 || r.Outputs.Size != 10 || r.Outputs.Note != "" {
		t.Fatalf("%+v", r.Outputs)
	}
	var list api.OutputList
	w.must("GET", "/runs/"+r.ID+"/outputs", nil, 200, &list)
	if len(list.Files) != 2 || list.Files[1].Path != "sub/b.txt" || list.Files[1].Size != 5 {
		t.Fatalf("%+v", list)
	}
	if status, b := w.call("GET", "/runs/"+r.ID+"/outputs/sub/b.txt", nil); status != 200 || string(b) != "world" {
		t.Fatal(status, string(b))
	}
	if status, b := w.call("GET", "/runs/"+r.ID+"/outputs/sub/b.txt", nil, "Range", "bytes=1-2"); status != 206 || string(b) != "or" {
		t.Fatal(status, string(b))
	}
	w.must("GET", "/runs/"+r.ID+"/outputs/nope", nil, 404, nil)
	_, all := w.call("GET", "/runs/"+r.ID+"/outputs.tar", nil)
	in := tar.NewReader(bytes.NewReader(all))
	if h, err := in.Next(); err != nil || h.Name != "a.txt" {
		t.Fatal(h, err)
	}
	w.eventually("the container to go", func() bool { return !w.rt.exists(r.ID) })

	none := w.submit(api.RunSpec{Command: []string{"say:x"}, Outputs: "/work/results"})
	w.until(none.ID, api.Succeeded)
	w.eventually("the answer", func() bool { return w.get(none.ID).Outputs == nil })
	w.must("GET", "/runs/"+none.ID+"/outputs", nil, 404, nil)
}

func TestSaveOutputsKeepsOnlyPlainFiles(t *testing.T) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	add := func(h tar.Header, content string) {
		h.Size, h.Mode = int64(len(content)), 0o6777
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		io.WriteString(tw, content)
	}
	add(tar.Header{Name: "out/", Typeflag: tar.TypeDir}, "")
	add(tar.Header{Name: "out/ok", Typeflag: tar.TypeReg}, "fine")
	add(tar.Header{Name: "out/../../etc/passwd", Typeflag: tar.TypeReg}, "bad")
	add(tar.Header{Name: "out/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, "")
	add(tar.Header{Name: "out/hard", Typeflag: tar.TypeLink, Linkname: "out/ok"}, "")
	add(tar.Header{Name: "out/pipe", Typeflag: tar.TypeFifo}, "")
	tw.Close()
	dest := filepath.Join(t.TempDir(), "x.tar")
	o, err := saveOutputs(dest, bytes.NewReader(b.Bytes()), "out", 1<<20)
	if err != nil || o.Files != 1 || o.Size != 4 || o.Note != "4 links or special files were left out" {
		t.Fatalf("%+v %v", o, err)
	}
	saved, _ := os.ReadFile(dest)
	in := tar.NewReader(bytes.NewReader(saved))
	if h, err := in.Next(); err != nil || h.Name != "ok" || h.Mode != 0o755 {
		t.Fatalf("%+v %v", h, err)
	}
	if h, err := in.Next(); err != io.EOF {
		t.Fatalf("%+v %v", h, err)
	}

	big := tarOf("out", [2]string{"big", strings.Repeat("x", 5000)})
	if o, err := saveOutputs(dest+"2", bytes.NewReader(big), "out", 4000); err != nil || o.Files != 1 && !strings.Contains(o.Note, "larger than the limit") {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := os.Stat(dest + "2"); err == nil {
		t.Fatal("kept a file that is too large")
	}
	// A broken connection is not the end of the archive.
	if o, err := saveOutputs(dest+"3", io.LimitReader(bytes.NewReader(big), 3000), "out", 1<<20); err == nil {
		t.Fatalf("took half an archive for a whole one: %+v", o)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), "*.part"))
	if len(left) != 0 {
		t.Fatal(left)
	}
}

func TestAudit(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("say:x"))
	w.until(r.ID, api.Succeeded)
	w.must("POST", "/nodes/node-1/drain", nil, 204, nil)
	w.must("POST", "/nodes/node-1/drain", nil, 204, nil) // No change, no entry.
	admin := w.token
	w.become("ann", "default")
	w.token = admin
	var log []api.AuditEntry
	w.must("GET", "/audit", nil, 200, &log)
	var got []string
	for _, e := range slices.Backward(log) {
		got = append(got, strings.TrimSpace(e.User+" "+e.Action))
	}
	want := []string{"admin token.create", "template.save", "template.save", "admin join-token.create", "node.join", "admin run.submit", "admin node.drain",
		"admin user.add", "admin project.member-add", "admin sign-in-code.create", "ann token.create"}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if log[0].From != "127.0.0.1" {
		t.Fatalf("%+v", log[0])
	}
	var older []api.AuditEntry
	w.must("GET", fmt.Sprintf("/audit?before=%d", log[2].Seq), nil, 200, &older)
	if len(older) != len(log)-3 {
		t.Fatal(len(older))
	}
}

// browser makes requests with a cookie, as a page of the portal would.
func (w *world) browser(method, path, cookie string, body any, header ...string) (int, []byte, string) {
	w.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, "https://"+w.addr+"/api/v1"+path, bytes.NewReader(b))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := w.hc.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	for _, c := range resp.Cookies() {
		if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
			w.t.Fatalf("a weak cookie: %+v", c)
		}
		cookie = c.Value
	}
	return resp.StatusCode, out, cookie
}

func TestBrowserSignIn(t *testing.T) {
	w := newWorld(t)
	try := func(want int, method, path, cookie string, body any, header ...string) string {
		t.Helper()
		status, out, c := w.browser(method, path, cookie, body, header...)
		if status != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, status, out, want)
		}
		return c
	}
	var code api.SignInCode
	w.must("POST", "/users", `{"name":"ann"}`, 201, &code)
	ann := try(200, "POST", "/sign-in", "", api.SignIn{Code: code.Code})
	try(401, "POST", "/sign-in", "", api.SignIn{Code: code.Code}) // Works once.
	try(200, "GET", "/whoami", ann, nil)

	// Another site, or an app on another port of this host, cannot use the cookie.
	try(403, "POST", "/me/tokens", ann, api.NewToken{Name: "x"}, "Sec-Fetch-Site", "cross-site")
	try(403, "POST", "/me/tokens", ann, api.NewToken{Name: "x"}, "Sec-Fetch-Site", "same-site")
	try(403, "POST", "/me/tokens", ann, api.NewToken{Name: "x"}, "Sec-Fetch-Site", "", "Origin", "https://evil.example")
	try(201, "POST", "/me/tokens", ann, api.NewToken{Name: "x"})

	try(400, "POST", "/me/password", ann, api.PasswordChange{New: "short"})
	try(204, "POST", "/me/password", ann, api.PasswordChange{New: "correct horse"})
	try(400, "POST", "/me/password", ann, api.PasswordChange{New: "battery staple"}) // The link allowed it only once.
	other := try(200, "POST", "/sign-in", "", api.SignIn{User: "ann", Password: "correct horse"})
	try(401, "POST", "/sign-in", "", api.SignIn{User: "ann", Password: "wrong horse"})
	try(401, "POST", "/sign-in", "", api.SignIn{User: "nobody", Password: "correct horse"})
	try(401, "POST", "/sign-in", "", api.SignIn{User: "admin"}) // Has no password, which must not match an empty one.
	try(204, "POST", "/me/password", ann, api.PasswordChange{Current: "correct horse", New: "battery staple"})
	try(401, "GET", "/whoami", other, nil) // A new password ends other sessions.
	try(204, "POST", "/sign-out", ann, nil)
	try(401, "GET", "/whoami", ann, nil)

	// A link made from the command line signs in, but cannot take over the account.
	w.must("POST", "/me/code", nil, 201, &code)
	admin := try(200, "POST", "/sign-in", "", api.SignIn{Code: code.Code})
	try(204, "POST", "/me/password", admin, api.PasswordChange{New: "first password"})
	w.must("POST", "/me/code", nil, 201, &code)
	admin = try(200, "POST", "/sign-in", "", api.SignIn{Code: code.Code})
	try(400, "POST", "/me/password", admin, api.PasswordChange{New: "second password"})

	// Disabling someone ends everything they had.
	ann = try(200, "POST", "/sign-in", "", api.SignIn{User: "ann", Password: "battery staple"})
	try(200, "PATCH", "/users/ann", admin, map[string]bool{"disabled": true})
	try(401, "GET", "/whoami", ann, nil)
	try(401, "POST", "/sign-in", "", api.SignIn{User: "ann", Password: "battery staple"})
	try(400, "PATCH", "/users/admin", admin, map[string]bool{"disabled": true}) // Not oneself.
}

func TestPasswordGuessing(t *testing.T) {
	w := newWorld(t)
	for range maxFails {
		if status, _, _ := w.browser("POST", "/sign-in", "", api.SignIn{User: "admin", Password: "guess"}); status != 401 {
			t.Fatal(status)
		}
	}
	if status, _, _ := w.browser("POST", "/sign-in", "", api.SignIn{User: "admin", Password: "guess"}); status != 429 {
		t.Fatal(status)
	}
	// Links cannot be guessed, and still work for others at that address.
	var code api.SignInCode
	w.must("POST", "/me/code", nil, 201, &code)
	if status, _, _ := w.browser("POST", "/sign-in", "", api.SignIn{Code: code.Code}); status != 200 {
		t.Fatal(status)
	}
}

func TestThrottle(t *testing.T) {
	s := &throttle{fails: map[string][]time.Time{}, waiting: map[string]int{}}
	for i := range 3 * maxFailsHere { // Trying one password on many names, from many addresses of one network.
		if s.slowed("2001:db8::1") != (i >= maxFailsHere) {
			t.Fatal("slows it at the wrong time:", i)
		}
		s.failed(fmt.Sprint("user", i), fmt.Sprintf("2001:db8::%x", i))
	}
	if n := len(s.fails["2001:db8::/64"]); n != maxFailsHere {
		t.Error("remembers", n)
	}
	if !s.allow("ann", "2001:db8::ffff") || s.slowed("2001:db8:1::1") || s.slowed("192.0.2.1") {
		t.Error("counts the wrong addresses")
	}
	if s.enter("2001:db8::1") == nil || s.enter("2001:db8::2") != nil { // One at a time from there.
		t.Error("does not slow it")
	}
	for range maxFails {
		s.failed("ann", "192.0.2.1")
	}
	if s.allow("ann", "192.0.2.1") || !s.allow("bob", "192.0.2.1") || !s.allow("ann", "192.0.2.2") {
		t.Error("counts the wrong names")
	}
	// One address cannot keep everybody else waiting.
	var leave []func()
	for range maxWaiting {
		leave = append(leave, s.enter("192.0.2.1"))
	}
	if s.enter("192.0.2.1") != nil || s.enter("192.0.2.2") == nil {
		t.Error("limits the wrong address")
	}
	leave[0]()
	if s.enter("192.0.2.1") == nil {
		t.Error("does not let the next one in")
	}
}

// A database from milestone 1 keeps its runs and works with the new version.
func TestUpgrade(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "cfab.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(migrations[0] + `PRAGMA user_version = 1;
		INSERT INTO users VALUES(1, 'admin', 'admin', 5); INSERT INTO projects VALUES(1, 'default');
		INSERT INTO nodes(id, name, created_at) VALUES('n1', 'node', 5);
		INSERT INTO runs(id, project_id, user_id, spec, state, reason, node_id, created_at) VALUES
			('done', 1, 1, '{"image":"a","cpus":1,"memory":"1GiB"}', 'succeeded', '', 'n1', 5),
			('busy', 1, 1, '{"image":"a","cpus":1,"memory":"1GiB"}', 'running', '', 'n1', 5),
			('next', 1, 1, '{"image":"a","cpus":1,"memory":"1GiB"}', 'queued', 'waiting for capacity', NULL, 5)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	rs, err := s.runs(`ORDER BY r.seq`)
	if err != nil {
		t.Fatal(err)
	}
	if rs[0].Attempt != 1 || !rs[0].outputsDone || rs[1].Attempt != 1 || rs[1].outputsDone || rs[2].Attempt != 0 || rs[2].Reason != "" {
		t.Fatalf("%+v", rs)
	}
	if ok, err := s.isMember("default", 1); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// Runs from before there were limits on disk space have none.
	if r := rs[1]; r.Spec.Disk != 0 || r.Spec.App != nil || r.LockedBy != "" || r.port != 0 || r.readyAt != nil {
		t.Fatalf("%+v", r)
	}
	if ts, err := s.templates(``); err != nil || len(ts) != 0 {
		t.Fatal(ts, err)
	}
	if err := s.addBuiltIn(builtIn); err != nil {
		t.Fatal(err)
	}
	if ts, err := s.templates(``); err != nil || len(ts) != len(builtIn) || ts[0].Version != 1 {
		t.Fatal(ts, err)
	}
	s.db.Close()
	if s, err = openStore(dir); err != nil { // Opening it again changes nothing.
		t.Fatal(err)
	}
	if rs, err := s.runs(``); err != nil || len(rs) != 3 {
		t.Fatal(rs, err)
	}
}

func withData(steps ...string) api.RunSpec {
	s := script(steps...)
	s.Workspace = "data"
	return s
}
