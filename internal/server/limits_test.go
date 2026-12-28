package server

import (
	"archive/tar"
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"compufab/internal/api"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

// A machine that sends without end must not use up the server's memory.
func TestEndlessReport(t *testing.T) {
	near, far := net.Pipe()
	go tunnel.Serve(t.Context(), far, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"node":{"problem":"ok"}}{"node":{"problem":"`)
		for junk := strings.Repeat("x", 1<<20); ; {
			if _, err := io.WriteString(w, junk); err != nil {
				return
			}
		}
	}))
	x := &session{peer: tunnel.NewPeer(near)}
	defer x.peer.Close()
	got := make(chan api.Snapshot, 2)
	if err := x.watch(t.Context(), got); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Error(err)
	}
	if len(got) != 1 || (<-got).Node.Problem != "ok" {
		t.Error("the report before it was lost")
	}
}

// Many empty files with long names take up space too.
func TestOutputNames(t *testing.T) {
	var files [][2]string
	for _, c := range "abcdefgh" {
		files = append(files, [2]string{strings.Repeat(string(c), 4000), ""})
	}
	src := func() io.Reader { return strings.NewReader(string(tarOf("outputs", files...))) }
	dest := filepath.Join(t.TempDir(), "x.tar")
	if o, err := saveOutputs(dest, src(), "outputs", 30_000); err != nil || o == nil || !strings.Contains(o.Note, "larger than the limit") {
		t.Errorf("%+v %v", o, err)
	}
	if o, err := saveOutputs(dest, src(), "outputs", 60_000); err != nil || o == nil || o.Files != len(files) {
		t.Errorf("%+v %v", o, err)
	}
}

func TestHugeOutput(t *testing.T) {
	try := func(size, limit int64) (*api.Outputs, error) {
		var b bytes.Buffer
		if err := tar.NewWriter(&b).WriteHeader(&tar.Header{Name: "out/x", Typeflag: tar.TypeReg, Mode: 0o644, Size: size, Format: tar.FormatPAX}); err != nil {
			t.Fatal(err)
		}
		more := &io.LimitedReader{R: endless{}, N: 1 << 30}
		o, err := saveOutputs(filepath.Join(t.TempDir(), "x.tar"), io.MultiReader(&b, more), "out", limit)
		if more.N != 1<<30 {
			t.Error("began to copy it")
		}
		return o, err
	}
	// This one would also make a sum overflow, and so get past the limit.
	if o, err := try(math.MaxInt64, 1<<20); err != nil || o == nil || !strings.Contains(o.Note, "larger than the limit") {
		t.Errorf("%+v %v", o, err)
	}
	// No disk has room for this one.
	if _, err := try(1<<60, 1<<62); !errors.Is(err, errFull) {
		t.Error(err)
	}
}

// Podman sometimes sends nothing at all when a container has just ended. That
// does not mean that the job left nothing.
func TestEmptyArchive(t *testing.T) {
	w := newWorld(t).up()
	w.rt.mu.Lock()
	w.rt.empty, w.rt.silent = 2, 2
	w.rt.mu.Unlock()
	r := w.submit(script("write:a.txt=results", "say:the end"))
	w.until(r.ID, api.Succeeded)
	w.eventually("the files", func() bool { r := w.get(r.ID); return r.Outputs != nil && r.Outputs.State == "ready" })
	if _, b := w.call("GET", "/runs/"+r.ID+"/outputs/a.txt", nil); string(b) != "results" {
		t.Fatalf("%s", b)
	}
	if got := w.log(r.ID); got != "the end\n" {
		t.Fatalf("log: %q", got)
	}
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	if w.rt.empty != 0 || w.rt.silent != 0 {
		t.Fatal("this tested nothing")
	}
}

type endless struct{}

func (endless) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// A machine that says whatever it likes, but with a valid certificate.
func TestRogueNode(t *testing.T) {
	w := newWorld(t)
	w.join()
	cert, err := pki.LoadPair(filepath.Join(w.agentDir(), "node.pem"))
	if err != nil {
		t.Fatal(err)
	}
	var id atomic.Value // Of the run it was given.
	id.Store("")
	say := make(chan string)
	node := `"node":{"cpus":4,"memory":8589934592,"os":"linux","level":1,"offer":{"cpus":4,"memory":8589934592,"disk":0}}`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/watch", func(rw http.ResponseWriter, r *http.Request) {
		for text := "{" + node + "}"; ; {
			io.WriteString(rw, text)
			rw.(http.Flusher).Flush()
			select {
			case x := <-say:
				text = `{` + node + `,"runs":[{"id":"` + id.Load().(string) + `",` + x + `}]}`
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("PUT /v1/runs/{id}", func(_ http.ResponseWriter, r *http.Request) { id.Store(r.PathValue("id")) })
	c, err := tls.Dial("tcp", w.addr, &tls.Config{ServerName: pki.ServerName, InsecureSkipVerify: true, Certificates: []tls.Certificate{cert}, NextProtos: []string{tunnel.Proto}})
	if err != nil {
		t.Fatal(err)
	}
	go tunnel.Serve(t.Context(), c, mux)
	w.ready("node-1")
	r := w.submit(script("say:x"))
	w.eventually("the run to arrive", func() bool { return id.Load() != "" })

	say <- `"state":"running","started_at":"9999-12-31T23:59:59-23:59","use":{"cpus":1e308,"memory":"5000TiB"},"reason":"` + strings.Repeat("x", 9000) + `"`
	got := w.until(r.ID, api.Running)
	if got.StartedAt == nil || time.Since(*got.StartedAt).Abs() > time.Hour || len(got.Reason) > 2100 {
		t.Errorf("%v, %d characters", got.StartedAt, len(got.Reason))
	}
	for _, path := range []string{"/runs", "/nodes", "/load", "/pool", "/events"} { // These still work for everybody.
		var any json.RawMessage
		w.must("GET", path, nil, 200, &any)
	}
	for _, state := range []string{"queued", "assigned", "stopping", ""} { // It would start again, though its owner did not want that.
		say <- `"state":"` + state + `"`
	}
	// What it says about workspaces changes nothing for other machines, and the numbers stay sane.
	say <- `"state":"running"}],"volumes":{"cfab-ws-a":"5000TiB","cfab-ws-b":"5000TiB","cfab-ws-":"1GiB","other":"1GiB"},"x":[{"y":1`
	w.eventually("the sizes", func() bool { return w.nodeNamed("node-1").WorkspaceDisk == 1<<50 })
	for _, path := range []string{"/nodes", "/load", "/pool", "/workspaces"} {
		var any json.RawMessage
		w.must("GET", path, nil, 200, &any)
	}
	say <- `"state":"running","reason":"still here"`
	w.eventually("the last report", func() bool { return w.get(r.ID).Reason == "still here" })
	if got := w.get(r.ID); got.State != api.Running || got.Attempt != 1 {
		t.Errorf("%+v", got)
	}
}

// What an outsider types as a name does not get into the log as it is.
func TestStrangeNames(t *testing.T) {
	w := newWorld(t)
	if status, _, _ := w.browser("POST", "/sign-in", "", api.SignIn{User: "x\t\x1b[2Jy\n", Password: "guess"}); status != 401 {
		t.Fatal(status)
	}
	var log []api.AuditEntry
	w.must("GET", "/audit", nil, 200, &log)
	if log[0].Action != "sign-in.failed" || log[0].User != "(not a user name)" {
		t.Errorf("%+v", log[0])
	}
}

// Nothing here is for the pages of apps, which may be at the same host.
func TestHeaders(t *testing.T) {
	w := newWorld(t)
	for _, path := range []string{"/", "/api/v1/whoami", "/open/x"} {
		resp, err := w.hc.Get("https://" + w.addr + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		h := resp.Header
		if h.Get("Cross-Origin-Resource-Policy") != "same-origin" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cross-Origin-Opener-Policy") != "same-origin" {
			t.Errorf("%s: %v", path, h)
		}
	}
}
