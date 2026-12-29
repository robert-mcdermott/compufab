package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"compufab/internal/agent"
	"compufab/internal/api"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

// world is a server and its nodes, each of which can be stopped and started.
// Most tests need only the first node, which is part of the world itself.
type world struct {
	*machine
	t          *testing.T
	dir        string
	addr       string // Guarded by addrMu, because the wires read it too.
	addrMu     sync.Mutex
	appPorts   int // How many addresses for apps to open.
	token      string
	hc         *http.Client
	srv        *Server
	opts       Options
	stopServer func()
	renewBelow time.Duration
	againAfter time.Duration
}

// machine is one node.
type machine struct {
	w         *world
	name      string
	rt        *fakeRuntime
	gpus      *fakeGPUs
	wire      *wire
	stopAgent func()
}

func (w *world) machineNamed(name string) *machine {
	m := &machine{w: w, name: name, rt: newFake(), gpus: &fakeGPUs{}}
	m.wire = newWire(w.t, func() string {
		w.addrMu.Lock()
		defer w.addrMu.Unlock()
		return w.addr
	})
	w.t.Cleanup(func() {
		if m.stopAgent != nil {
			m.stopAgent()
		}
	})
	return m
}

func newWorld(t *testing.T, change ...func(*world)) *world {
	t.Parallel()
	w := &world{t: t, dir: t.TempDir()}
	for _, c := range change {
		c(w)
	}
	token, fp, err := Init(filepath.Join(w.dir, "server"))
	if err != nil {
		t.Fatal(err)
	}
	w.token = token
	cfg, err := pki.PinnedConfig(fp)
	if err != nil {
		t.Fatal(err)
	}
	w.hc = &http.Client{Transport: checked{&http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}, t}}
	w.startServer()
	t.Cleanup(func() {
		if w.stopServer != nil {
			w.stopServer()
		}
	})
	w.machine = w.machineNamed("node-1")
	return w
}

func (w *world) logger(who string) *slog.Logger {
	return slog.New(slog.NewTextHandler(testWriter{w.t}, nil)).With("from", who)
}

type testWriter struct{ t *testing.T }

func (x testWriter) Write(p []byte) (int, error) {
	x.t.Logf("%s", bytes.TrimSpace(p))
	return len(p), nil
}

func (w *world) startServer() {
	w.opts.Log = w.logger("server")
	w.opts.AppListeners = nil
	for range w.appPorts {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			w.t.Fatal(err)
		}
		w.opts.AppListeners = append(w.opts.AppListeners, l)
	}
	s, err := Open(filepath.Join(w.dir, "server"), w.opts)
	if err != nil {
		w.t.Fatal(err)
	}
	if w.renewBelow != 0 {
		s.renewBelow = w.renewBelow
	}
	if w.againAfter != 0 {
		s.againAfter = w.againAfter
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		w.t.Fatal(err)
	}
	w.addrMu.Lock()
	w.addr, w.srv = l.Addr().String(), s
	w.addrMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Serve(ctx, l); close(done) }()
	w.stopServer = func() { cancel(); <-done; w.stopServer = nil }
}

func (m *machine) agentDir() string { return filepath.Join(m.w.dir, m.name) }

func (m *machine) join() {
	m.w.t.Helper()
	var t api.JoinToken
	m.w.must("POST", "/join-tokens", nil, 201, &t)
	if _, err := agent.Join(m.w.t.Context(), m.agentDir(), m.wire.addr, t.Token, m.name); err != nil {
		m.w.t.Fatal(err)
	}
}

func (m *machine) startAgent() {
	m.w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	a, err := agent.Open(ctx, m.agentDir(), m.rt, m.gpus.smi, cmp.Or(m.w.opts.Version, "test"), m.w.logger(m.name))
	if err != nil {
		m.w.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	m.stopAgent = func() { cancel(); <-done; m.stopAgent = nil }
}

// offer writes the owner's offer file.
func (m *machine) offer(o agent.Offer) {
	m.w.t.Helper()
	if err := o.Save(m.agentDir()); err != nil {
		m.w.t.Fatal(err)
	}
}

func (w *world) up() *world { w.join(); w.startAgent(); w.ready("node-1"); return w }

// add starts another node.
func (w *world) add(name string) *machine {
	m := w.machineNamed(name)
	m.join()
	m.startAgent()
	w.ready(name)
	return m
}

func (w *world) nodeNamed(name string) api.Node {
	w.t.Helper()
	var ns []api.Node
	w.must("GET", "/nodes", nil, 200, &ns)
	for _, n := range ns {
		if n.Name == name {
			return n
		}
	}
	w.t.Fatal("no node ", name)
	return api.Node{}
}

func (w *world) ready(name string) { w.t.Helper(); w.nodeState(name, api.NodeReady) }
func (w *world) nodeState(name string, want api.NodeState) {
	w.t.Helper()
	w.eventually(name+" to be "+string(want), func() bool { return w.nodeNamed(name).State == want })
}

func (w *world) call(method, path string, body any, header ...string) (int, []byte) {
	w.t.Helper()
	var rd io.Reader
	if s, ok := body.(string); ok {
		rd = strings.NewReader(s)
	} else if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, "https://"+w.addr+"/api/v1"+path, rd)
	req.Header.Set("Authorization", "Bearer "+w.token)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := w.hc.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	return resp.StatusCode, b
}

func (w *world) must(method, path string, body any, status int, out any, header ...string) {
	w.t.Helper()
	got, b := w.call(method, path, body, header...)
	if got != status {
		w.t.Fatalf("%s %s: got %d %s, want %d", method, path, got, b, status)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) submit(spec api.RunSpec) api.Run {
	w.t.Helper()
	if spec.Image == "" {
		spec.Image = "img"
	}
	var r api.Run
	w.must("POST", "/projects/default/runs", spec, 201, &r)
	return r
}

func script(steps ...string) api.RunSpec { return api.RunSpec{Command: steps} }

func (w *world) get(id string) api.Run {
	w.t.Helper()
	var r api.Run
	w.must("GET", "/runs/"+id, nil, 200, &r)
	return r
}

func (w *world) eventually(what string, ok func() bool) {
	w.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	w.t.Fatal("timed out waiting for: ", what)
}

func (w *world) until(id string, want api.State) api.Run {
	w.t.Helper()
	var r api.Run
	w.eventually(fmt.Sprintf("run to be %s", want), func() bool { r = w.get(id); return r.State == want })
	return r
}

func (w *world) log(id string) string {
	w.t.Helper()
	status, b := w.call("GET", "/runs/"+id+"/logs?follow=1", nil)
	if status != 200 {
		w.t.Fatal(status, string(b))
	}
	return string(b)
}

func (w *world) nodeID() string { return w.nodeNamed("node-1").ID }

// wire is a network between agent and server that can be cut.
type wire struct {
	addr  string
	mu    sync.Mutex
	conns []net.Conn
	down  bool
}

func newWire(t *testing.T, target func() string) *wire {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	w := &wire{addr: l.Addr().String()}
	go func() {
		for {
			a, err := l.Accept()
			if err != nil {
				return
			}
			w.mu.Lock()
			b, err := net.Dial("tcp", target())
			if err != nil || w.down {
				a.Close()
				if b != nil {
					b.Close()
				}
				w.mu.Unlock()
				continue
			}
			w.conns = append(w.conns, a, b)
			w.mu.Unlock()
			go func() { io.Copy(a, b); a.Close() }()
			go func() { io.Copy(b, a); b.Close() }()
		}
	}()
	return w
}

func (w *wire) cut(down bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.down = down
	for _, c := range w.conns {
		c.Close()
	}
	w.conns = nil
}

func TestJobSucceeds(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("say:one", "say:two"))
	if got := w.log(r.ID); got != "one\ntwo\n" {
		t.Fatalf("log: %q", got)
	}
	r = w.get(r.ID)
	if r.State != api.Succeeded || r.ExitCode == nil || *r.ExitCode != 0 || r.StartedAt == nil || r.FinishedAt == nil || r.Node != "node-1" {
		t.Fatalf("%+v", r)
	}
	w.eventually("the container to be cleaned up", func() bool { return !w.rt.exists(r.ID) })
	left, _ := filepath.Glob(filepath.Join(w.agentDir(), "runs", "*"))
	if len(left) != 0 {
		t.Fatal("the agent kept files: ", left)
	}
}

func TestJobFails(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("say:oops", "exit:3"))
	r = w.until(r.ID, api.Failed)
	if *r.ExitCode != 3 || r.Reason != "exited with code 3" {
		t.Fatalf("%+v", r)
	}
	r = w.submit(api.RunSpec{Image: "missing"})
	r = w.until(r.ID, api.Failed)
	if r.ExitCode != nil || !strings.Contains(r.Reason, "could not download the image") {
		t.Fatalf("%+v", r)
	}
	if got := w.log(r.ID); got != "" {
		t.Fatalf("a run that never started has a log: %q", got)
	}
}

func TestServerRestart(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("say:before", "wait:go", "say:after"))
	w.until(r.ID, api.Running)
	w.stopServer()
	w.rt.release("go") // The job ends while the server is away.
	time.Sleep(100 * time.Millisecond)
	w.startServer()
	if got := w.log(r.ID); got != "before\nafter\n" {
		t.Fatalf("log: %q", got)
	}
	if r = w.get(r.ID); r.State != api.Succeeded || w.rt.count(r.ID) != 1 {
		t.Fatalf("%+v, started %d times", r, w.rt.count(r.ID))
	}
}

func TestAgentRestart(t *testing.T) {
	w := newWorld(t).up()
	still := w.submit(script("say:a", "wait:later", "say:b"))
	ends := w.submit(script("say:c", "wait:soon", "exit:7"))
	w.until(still.ID, api.Running)
	w.until(ends.ID, api.Running)
	w.stopAgent()
	w.rt.release("soon") // This one ends while the agent is away.
	w.until(still.ID, api.Unreachable)
	w.startAgent()
	if r := w.until(ends.ID, api.Failed); *r.ExitCode != 7 {
		t.Fatalf("%+v", r)
	}
	w.until(still.ID, api.Running)
	w.rt.release("later")
	if got := w.log(still.ID); got != "a\nb\n" {
		t.Fatalf("log: %q", got)
	}
	if a, b := w.rt.count(still.ID), w.rt.count(ends.ID); a != 1 || b != 1 {
		t.Fatal("started more than once: ", a, b)
	}
}

func TestAgentLosesItsRecords(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("say:a", "wait:go", "say:b"))
	w.until(r.ID, api.Running)
	w.stopAgent()
	if err := os.RemoveAll(filepath.Join(w.agentDir(), "runs")); err != nil {
		t.Fatal(err)
	}
	w.startAgent()
	w.rt.release("go")
	if got := w.log(r.ID); got != "a\nb\n" {
		t.Fatalf("log: %q", got)
	}
	if w.get(r.ID).State != api.Succeeded || w.rt.count(r.ID) != 1 {
		t.Fatal(w.get(r.ID), w.rt.count(r.ID))
	}
}

func TestConnectionCuts(t *testing.T) {
	w := newWorld(t).up()
	steps, want := []string{}, ""
	for i := range 6 {
		steps = append(steps, fmt.Sprintf("say:line %d", i), fmt.Sprintf("wait:%d", i))
		want += fmt.Sprintf("line %d\n", i)
	}
	r := w.submit(script(steps...))
	for i := range 6 {
		w.until(r.ID, api.Running)
		w.wire.cut(false)
		w.rt.release(fmt.Sprint(i))
		time.Sleep(50 * time.Millisecond)
	}
	if got := w.log(r.ID); got != want {
		t.Fatalf("log: %q", got)
	}
	if w.rt.count(r.ID) != 1 {
		t.Fatal("started more than once")
	}
}

func TestStop(t *testing.T) {
	w := newWorld(t).up()
	w.rt.pulling = make(chan struct{})
	running := w.submit(script("say:hi", "wait:never"))
	pulling := w.submit(api.RunSpec{Image: "slow"})
	w.until(running.ID, api.Running)
	w.until(pulling.ID, api.Preparing)
	for _, id := range []string{running.ID, pulling.ID} {
		w.must("POST", "/runs/"+id+"/stop", nil, 202, nil)
		w.until(id, api.Cancelled)
	}
	if got := w.log(running.ID); got != "hi\n" {
		t.Fatalf("log: %q", got)
	}
	if w.rt.count(pulling.ID) != 0 {
		t.Fatal("a run stopped while downloading was started")
	}
}

func TestStopWhileNodeIsAway(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("wait:never"))
	w.until(r.ID, api.Running)
	w.wire.cut(true)
	w.until(r.ID, api.Unreachable)
	w.must("POST", "/runs/"+r.ID+"/stop", nil, 202, nil)
	if got := w.get(r.ID); got.State != api.Unreachable {
		t.Fatal("must not claim it has stopped: ", got.State)
	}
	w.wire.cut(false)
	w.until(r.ID, api.Cancelled)
}

func TestContainerDisappears(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("wait:never"))
	w.until(r.ID, api.Running)
	w.rt.lose(r.ID)
	if r = w.until(r.ID, api.Failed); !strings.Contains(r.Reason, "disappeared") {
		t.Fatalf("%+v", r)
	}
	w.log(r.ID) // Must end, not hang.
	if w.rt.count(r.ID) != 1 {
		t.Fatal("work that may have run was started again")
	}
}

func TestQueue(t *testing.T) {
	w := newWorld(t)
	early := w.submit(script("wait:never"))
	if early.State != api.Queued || early.Reason != "waiting for a node to join the pool" {
		t.Fatalf("%+v", early)
	}
	w.up()
	w.until(early.ID, api.Running)
	big := w.submit(api.RunSpec{CPUs: 4, Command: []string{"say:big"}})
	if big.State != api.Queued || !strings.HasPrefix(big.Reason, "first in line for capacity: needs 4 CPUs") ||
		len(big.Waiting.Nodes) != 1 || !strings.HasPrefix(big.Waiting.Nodes[0].Why, "3 CPUs and ") {
		t.Fatalf("%+v %+v", big, big.Waiting)
	}
	small := w.submit(script("say:small"))
	if small.State != api.Queued || !strings.HasPrefix(small.Reason, "waiting behind an earlier run") {
		t.Fatalf("a small run overtook a large one: %+v", small)
	}
	status, body := w.call("POST", "/projects/default/runs", api.RunSpec{Image: "img", CPUs: 64})
	if status != 400 || !strings.Contains(string(body), "no machine in the pool offers that much. The largest offers 4 CPUs") {
		t.Fatalf("%d %s", status, body)
	}
	gone := w.submit(script())
	w.must("POST", "/runs/"+gone.ID+"/stop", nil, 202, nil)
	if got := w.get(gone.ID); got.State != api.Cancelled {
		t.Fatalf("%+v", got)
	}
	w.must("POST", "/runs/"+early.ID+"/stop", nil, 202, nil)
	w.until(big.ID, api.Succeeded)
	w.until(small.ID, api.Succeeded)
}

func TestSubmitTwice(t *testing.T) {
	w := newWorld(t)
	var a, b api.Run
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "img"}, 201, &a, "Idempotency-Key", "k1")
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "img"}, 200, &b, "Idempotency-Key", "k1")
	if a.ID != b.ID {
		t.Fatal("the same key made two runs")
	}
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "img"}, 201, &b, "Idempotency-Key", "k2")
	if a.ID == b.ID {
		t.Fatal("different keys made one run")
	}
}

func TestBadRequests(t *testing.T) {
	w := newWorld(t)
	for body, field := range map[string]string{
		`{}`:                                 "image",
		`{"image":"a","gpu":1}`:              "gpu", // Not a field, so it must not be ignored.
		`{"image":"a","gpus":-1}`:            "gpus",
		`{"image":"a","memory":"lots"}`:      "memory",
		`{"image":"a","memory":"1KiB"}`:      "memory",
		`{"image":"a","cpus":-1}`:            "cpus",
		`{"image":"a","cpus":"two"}`:         "cpus",
		`{"image":"a","env":{"A=B":"x"}}`:    "env",
		`{"image":"a","time_limit":"soon"}`:  "time_limit",
		`{"image":"a","time_limit":"5ms"}`:   "time_limit",
		`{"image":"a","on_node_loss":"cry"}`: "on_node_loss",
		`{"image":"a","outputs":"results"}`:  "outputs",
		`{"image":"a","outputs":"/a/../b"}`:  "outputs",
		`{"image":"a","outputs":"/"}`:        "outputs",
		`{"image":"a","outputs":"/proc/1"}`:  "outputs",
		`{"image":"a?fromImage=b"}`:          "image",
		`{"image":"a"} {"image":"b"}`:        "",
		`not json`:                           "",
	} {
		status, b := w.call("POST", "/projects/default/runs", body)
		var e api.Error
		if json.Unmarshal(b, &e); status != 400 || e.Field != field || e.Message == "" {
			t.Errorf("%s: got %d %s, want field %q", body, status, b, field)
		}
	}
	w.must("POST", "/projects/nope/runs", api.RunSpec{Image: "a"}, 404, nil)
	w.must("GET", "/runs/nope", nil, 404, nil)
	w.token = "cfab_wrong"
	for _, path := range []string{"/runs", "/nodes", "/whoami"} {
		w.must("GET", path, nil, 401, nil)
	}
	w.token = ""
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "a"}, 401, nil)
}

func TestOrdinaryUsers(t *testing.T) {
	w := newWorld(t)
	r := w.submit(script())
	admin := w.token
	w.become("ann", "default")
	w.must("GET", "/nodes", nil, 200, nil)
	for _, x := range [][2]string{{"POST", "/join-tokens"}, {"GET", "/users"}, {"POST", "/users"}, {"PATCH", "/users/ann"}, {"POST", "/users/admin/code"},
		{"POST", "/projects"}, {"PUT", "/projects/default/quota"}, {"PUT", "/projects/default/members/ann"}, {"DELETE", "/projects/default/members/admin"},
		{"POST", "/nodes/x/drain"}, {"POST", "/nodes/x/resume"}, {"DELETE", "/nodes/x"}, {"GET", "/audit"}} {
		w.must(x[0], x[1], nil, 403, nil)
	}
	w.must("GET", "/runs/"+r.ID, nil, 404, nil)
	w.must("GET", "/runs/"+r.ID+"/logs", nil, 404, nil)
	w.must("POST", "/runs/"+r.ID+"/stop", nil, 404, nil)
	var rs []api.Run
	if w.must("GET", "/runs", nil, 200, &rs); len(rs) != 0 {
		t.Fatal("sees someone else's runs")
	}
	// A project one is not in looks as if it does not exist.
	mine := w.submit(script())
	ann := w.token
	w.token = admin
	w.must("POST", "/projects", api.NewProject{Name: "secret"}, 201, nil)
	w.must("DELETE", "/projects/default/members/ann", nil, 204, nil)
	w.token = ann
	w.must("POST", "/projects/secret/runs", api.RunSpec{Image: "a"}, 404, nil)
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "a"}, 404, nil)
	w.get(mine.ID) // Still theirs.
	var ps []api.Project
	if w.must("GET", "/projects", nil, 200, &ps); len(ps) != 0 {
		t.Fatalf("%+v", ps)
	}
	w.token = admin
	w.must("PATCH", "/users/ann", `{"disabled":true}`, 200, nil)
	w.token = ann
	w.must("GET", "/runs", nil, 401, nil)
}

// become adds a user and acts as them from now on.
func (w *world) become(name string, projects ...string) {
	w.t.Helper()
	var c api.SignInCode
	w.must("POST", "/users", map[string]any{"name": name, "projects": projects}, 201, &c)
	var tok api.Token
	w.token = ""
	w.must("POST", "/sign-in", api.SignIn{Code: c.Code, TokenName: "test"}, 201, &tok)
	w.token = tok.Token
}

func TestJoining(t *testing.T) {
	w := newWorld(t)
	var tok api.JoinToken
	w.must("POST", "/join-tokens", nil, 201, &tok)
	join := func(token, name string) error {
		_, err := agent.Join(t.Context(), t.TempDir(), w.addr, token, name)
		return err
	}
	if err := join(tok.Token, "n1"); err != nil {
		t.Fatal(err)
	}
	if err := join(tok.Token, "n2"); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatal("a token worked twice: ", err)
	}
	w.must("POST", "/join-tokens", nil, 201, &tok)
	if err := join(tok.Token, "n1"); err == nil || !strings.Contains(err.Error(), "already has this name") {
		t.Fatal(err)
	}
	if err := join(tok.Token, "n2"); err != nil {
		t.Fatal("a refused name must not use up the token: ", err)
	}
	// A token from another server carries the wrong fingerprint.
	other, err := pki.CreateCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := join(other.JoinToken(make([]byte, 16)), "n3"); err == nil || !strings.Contains(err.Error(), "fingerprint") {
		t.Fatal("trusted the wrong server: ", err)
	}
}

func TestRemovedNodeIsRefused(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("wait:never"))
	w.until(r.ID, api.Running)
	id := w.nodeID()
	w.must("DELETE", "/nodes/"+id, nil, 409, nil)
	w.must("DELETE", "/nodes/"+id+"?force=1", nil, 204, nil)
	if r = w.get(r.ID); r.State != api.Failed || r.Reason != "its node was removed" {
		t.Fatalf("%+v", r)
	}
	w.log(r.ID) // Must end, not hang.
	time.Sleep(2500 * time.Millisecond)
	if w.srv.session(id) != nil {
		t.Fatal("a removed node reconnected")
	}
}

func TestTunnelNeedsANodeCertificate(t *testing.T) {
	w := newWorld(t)
	try := func(certs ...tls.Certificate) error {
		c, err := tls.Dial("tcp", w.addr, &tls.Config{ServerName: pki.ServerName, RootCAs: w.srv.ca.Pool(),
			NextProtos: []string{tunnel.Proto}, Certificates: certs})
		if err != nil {
			return err
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, err = c.Read(make([]byte, 1))
		return err
	}
	if err := try(); err == nil || !strings.Contains(err.Error(), "certificate required") {
		t.Fatal(err)
	}
	// The server's own certificate must not pass for a node's.
	own, err := w.srv.serverCert()
	if err != nil {
		t.Fatal(err)
	}
	if err := try(*own); err == nil || !strings.Contains(err.Error(), "bad certificate") {
		t.Fatal(err)
	}
}

func TestCertificateRenewal(t *testing.T) {
	w := newWorld(t)
	w.stopServer()
	w.renewBelow = 2 * pki.NodeLifetime // Always due.
	w.startServer()
	w.join()
	path := filepath.Join(w.agentDir(), "node.pem")
	before, _ := os.ReadFile(path)
	w.startAgent()
	w.eventually("a new certificate", func() bool { now, _ := os.ReadFile(path); return !bytes.Equal(before, now) })
	w.stopAgent()
	w.startAgent()
	r := w.submit(script("say:ok"))
	if got := w.log(r.ID); got != "ok\n" {
		t.Fatal("the renewed certificate does not work: ", got)
	}
}

// Reports and assignments cross on the wire constantly here. None of that may
// be mistaken for a lost run.
func TestManyRunsAtOnce(t *testing.T) {
	w := newWorld(t).up()
	var ids []string
	for i := range 60 {
		ids = append(ids, w.submit(api.RunSpec{CPUs: 0.05, Memory: 16 << 20, Command: []string{fmt.Sprintf("say:%d", i)}}).ID)
	}
	for i, id := range ids {
		if got := w.log(id); got != fmt.Sprintf("%d\n", i) {
			t.Errorf("run %d: log %q", i, got)
		}
		if r := w.get(id); r.State != api.Succeeded || w.rt.count(id) != 1 {
			t.Errorf("run %d: %s %q, started %d times", i, r.State, r.Reason, w.rt.count(id))
		}
	}
}

// A run says which assistant started it, by its own account.
func TestStartedByAnAssistant(t *testing.T) {
	w := newWorld(t).up()
	var r api.Run
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "img", Command: []string{"say:x"}}, 201, &r, api.AssistantHeader, " claude-code ")
	if r.Assistant != "claude-code" || w.until(r.ID, api.Succeeded).Assistant != "claude-code" {
		t.Fatalf("%+v", r)
	}
	if r = w.submit(script("say:x")); r.Assistant != "" {
		t.Fatalf("%+v", r)
	}
	for _, bad := range []string{strings.Repeat("x", 101), "a\tb", "a\xffb"} {
		w.must("POST", "/projects/default/runs", api.RunSpec{Image: "img"}, 400, nil, api.AssistantHeader, bad)
	}
	if status, b := w.call("GET", "/audit", nil); status != 200 || strings.Count(string(b), "img in project default, through the assistant claude-code") != 1 {
		t.Fatal(status, string(b))
	}
}
