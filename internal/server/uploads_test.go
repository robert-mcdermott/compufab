package server

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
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
	"compufab/internal/container"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

// upload sends files, and returns their ID.
func (w *world) upload(files ...[2]string) api.Upload {
	w.t.Helper()
	var u api.Upload
	w.must("POST", "/uploads", string(tarOf(".", files...)), 201, &u)
	return u
}

func withFiles(u api.Upload, steps ...string) api.RunSpec {
	return api.RunSpec{Upload: u.ID, Command: steps}
}

// uploads are the archives on the server's disk.
func (w *world) uploads() (out []string) {
	w.t.Helper()
	list, err := os.ReadDir(filepath.Join(w.serverDir(), "uploads"))
	if err != nil {
		w.t.Fatal(err)
	}
	for _, f := range list {
		out = append(out, f.Name())
	}
	return out
}

// inJob lists what a run's container has in /job, with the content of files.
func (m *machine) inJob(id string) (out []string) {
	_, made := m.rt.config(id)
	for _, f := range made {
		if strings.HasPrefix(f.Path, "/job") {
			out = append(out, f.Path+"="+string(f.Data))
		}
	}
	return out
}

func TestFilesForAJob(t *testing.T) {
	w := newWorld(t).up()
	u := w.upload([2]string{"train.py", "print()"}, [2]string{"data/deep/a b.csv", "1,2"}, [2]string{"empty/", ""})
	if left := time.Until(u.ExpiresAt); u.Files != 2 || u.Size != 10 || u.Note != "" || left < 23*time.Hour || left > 25*time.Hour {
		t.Fatalf("%+v", u)
	}
	r := w.submit(withFiles(u, "say:x", "wait:go"))
	if r.Sent == nil || r.Sent.Files != 2 || r.Sent.Size != 10 {
		t.Fatalf("%+v", r.Sent)
	}
	w.until(r.ID, api.Running)
	cfg, made := w.rt.config(r.ID)
	want := []string{"/job=", "/job/train.py=print()", "/job/data=", "/job/data/deep=", "/job/data/deep/a b.csv=1,2", "/job/empty="}
	if got := w.inJob(r.ID); !slices.Equal(got, want) || cfg.Dir != "/job" {
		t.Fatalf("%q in %s", got, cfg.Dir)
	}
	for _, f := range made { // Images differ in the user they run as.
		if strings.HasPrefix(f.Path, "/job") && f.Mode&0o666 != 0o666 {
			t.Errorf("%s has the mode %o", f.Path, f.Mode)
		}
	}
	if cfg, _ := w.rt.config(w.running("wait:go")); cfg.Dir != "" {
		t.Fatal("every job starts in ", cfg.Dir)
	}

	// They can be looked at from the start.
	var list api.OutputList
	w.must("GET", "/runs/"+r.ID+"/sent", nil, 200, &list)
	if len(list.Files) != 2 || list.Files[0].Path != "train.py" || list.Files[1].Path != "data/deep/a b.csv" {
		t.Fatalf("%+v", list)
	}
	if _, b := w.call("GET", "/runs/"+r.ID+"/sent/data/deep/a%20b.csv", nil); string(b) != "1,2" {
		t.Fatalf("%q", b)
	}
	if status, b := w.call("GET", "/runs/"+r.ID+"/sent/train.py", nil, "Range", "bytes=0-4"); status != 206 || string(b) != "print" {
		t.Fatalf("%d %q", status, b)
	}
	if status, b := w.call("GET", "/runs/"+r.ID+"/sent.tar", nil); status != 200 || !strings.Contains(string(b), "print()") {
		t.Fatal(status, len(b))
	}
	w.must("GET", "/runs/"+r.ID+"/sent.tar", nil, 206, nil, "Range", "bytes=0-9")
	w.must("GET", "/runs/"+r.ID+"/sent/other", nil, 404, nil)

	// They are for one job, whoever asks, unless it is the same request again.
	if status, b := w.call("POST", "/projects/default/runs", api.RunSpec{Image: "img", Upload: u.ID}); status != 400 || !strings.Contains(string(b), `"field":"upload"`) {
		t.Fatal(status, string(b))
	}
	w.must("DELETE", "/uploads/"+u.ID, nil, 404, nil)
	other, once := w.upload([2]string{"x", "y"}), []string{"Idempotency-Key", "one"}
	var first, second api.Run
	spec := api.RunSpec{Image: "img", Command: []string{"say:x"}, Upload: other.ID}
	w.must("POST", "/projects/default/runs", spec, 201, &first, once...)
	w.must("POST", "/projects/default/runs", spec, 200, &second, once...)
	if first.ID != second.ID {
		t.Fatal(first.ID, second.ID)
	}
	mine := w.upload([2]string{"x", "y"})
	w.become("ann", "default")
	for _, path := range []string{"/sent", "/sent.tar", "/sent/train.py"} {
		w.must("GET", "/runs/"+r.ID+path, nil, 404, nil)
	}
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "img", Upload: mine.ID}, 400, nil)
	w.must("DELETE", "/uploads/"+mine.ID, nil, 404, nil)
	plain := w.submit(script("say:x"))
	w.must("GET", "/runs/"+plain.ID+"/sent", nil, 404, nil)
	w.must("GET", "/runs/"+plain.ID+"/sent.tar", nil, 404, nil)
	w.rt.release("go")
}

// running starts a job, and returns its ID once it runs.
func (w *world) running(steps ...string) string {
	w.t.Helper()
	id := w.submit(script(steps...)).ID
	w.until(id, api.Running)
	return id
}

func TestUploadsThatAreRefused(t *testing.T) {
	w := newWorld(t, func(w *world) { w.opts.MaxUpload = 100 << 10 }).up()
	refused := func(status int, body, want string) {
		t.Helper()
		if got, b := w.call("POST", "/uploads", body); got != status || !strings.Contains(string(b), want) {
			t.Errorf("%d %s, want %d %s", got, b, status, want)
		}
	}
	all := string(tarOf(".", [2]string{"a", strings.Repeat("x", 3000)}))
	refused(400, "", "not a complete tar archive")
	refused(400, string(tarOf(".", [2]string{"empty/", ""})), "no files in this")
	refused(400, "hello", "not a complete tar archive")
	refused(400, strings.Repeat("hello", 1000), "not a complete tar archive")
	refused(400, all[:2000], "not a complete tar archive")
	refused(413, string(tarOf(".", [2]string{"a", strings.Repeat("x", 101<<10)})), "at most 100 KiB")
	if got := w.uploads(); len(got) != 0 {
		t.Fatal("this is left: ", got)
	}
	var info api.ServerInfo
	if w.must("GET", "/server", nil, 200, &info); info.MaxUpload != 100<<10 {
		t.Fatalf("%+v", info)
	}

	// Only plain files below the directory get anywhere.
	var b bytes.Buffer
	out := tar.NewWriter(&b)
	for _, h := range []tar.Header{{Name: "../up", Typeflag: tar.TypeReg}, {Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "pipe", Typeflag: tar.TypeFifo}, {Name: "/etc/a", Typeflag: tar.TypeReg}, {Name: "run.sh", Typeflag: tar.TypeReg, Mode: 0o4755, Uid: 7}} {
		if err := out.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	out.Close()
	var u api.Upload
	if w.must("POST", "/uploads", b.String(), 201, &u); u.Files != 2 || u.Note != "3 links or special files were left out" {
		t.Fatalf("%+v", u)
	}
	r := w.submit(withFiles(u, "wait:go"))
	w.until(r.ID, api.Running)
	if got := w.inJob(r.ID); !slices.Equal(got, []string{"/job=", "/job/etc=", "/job/etc/a=", "/job/run.sh="}) {
		t.Fatalf("%q", got)
	}
	_, made := w.rt.config(r.ID)
	for _, f := range made {
		if f.Path == "/job/run.sh" && (f.Mode != 0o777 || f.UID != 0) {
			t.Fatalf("%+v", f)
		}
	}
	w.rt.release("go")

	// A job that cannot have them is refused, and they still wait for another.
	u = w.upload([2]string{"a", strings.Repeat("x", 50<<10)})
	for field, spec := range map[string]api.RunSpec{
		"disk":           {Disk: 16 << 20},
		"outputs":        {Outputs: "/job/results"},
		"workspace_path": {Workspace: "main", WorkspacePath: "/job"},
		"upload":         {Upload: "../logs/x"},
	} {
		spec.Image, spec.Upload = "img", cmp.Or(spec.Upload, u.ID)
		if field == "disk" { // As if they were large.
			w.set(`UPDATE uploads SET size = ? WHERE id = ?`, 16<<20, u.ID)
		}
		if status, b := w.call("POST", "/projects/default/runs", spec); status != 400 || !strings.Contains(string(b), `"field":"`+field+`"`) {
			t.Errorf("%s: %d %s", field, status, b)
		}
	}
	w.must("DELETE", "/uploads/"+u.ID, nil, 204, nil)
	w.must("DELETE", "/uploads/"+u.ID, nil, 404, nil)
	for range mostUnused {
		u = w.upload([2]string{"a", "x"})
	}
	refused(429, all, "without starting a job")

	// Those that nobody uses go after a day, with what a crash has left of one.
	w.set(`UPDATE uploads SET created_at = 0, files = 0 WHERE id = ?`, u.ID)
	part := w.srv.uploadPath(u.ID) + ".part"
	if err := os.WriteFile(part, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "img", Upload: u.ID}, 400, nil) // It never arrived.
	if err := w.srv.deleteUnused(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := w.uploads(); len(got) != mostUnused || slices.ContainsFunc(got, func(x string) bool { return strings.HasPrefix(x, u.ID) }) {
		t.Fatal(got)
	}
	w.until(r.ID, api.Succeeded)
	if err := w.srv.deleteUnused(time.Now().AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if got := w.uploads(); len(got) != 1 {
		t.Fatal("only those of the run should be left: ", got)
	}
}

func (w *world) set(query string, args ...any) {
	w.t.Helper()
	if _, err := w.srv.store.db.Exec(query, args...); err != nil {
		w.t.Fatal(err)
	}
}

// No disk has room for this one.
func TestUploadsNeedRoom(t *testing.T) {
	w := newWorld(t, func(w *world) { w.opts.MaxUpload = 1 << 62 })
	var b bytes.Buffer
	if err := tar.NewWriter(&b).WriteHeader(&tar.Header{Name: "x", Typeflag: tar.TypeReg, Size: 1 << 60, Format: tar.FormatPAX}); err != nil {
		t.Fatal(err)
	}
	w.must("POST", "/uploads", b.String(), 507, nil)
}

// A sender that disappears leaves nothing behind.
func TestUploadBreaksOff(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	body, in := io.Pipe()
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://"+w.addr+"/api/v1/uploads", body)
	req.Header.Set("Authorization", "Bearer "+w.token)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := w.hc.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	in.Write(tarOf(".", [2]string{"a", strings.Repeat("x", 100<<10)})[:50<<10])
	w.eventually("it to begin", func() bool { return len(w.uploads()) == 1 })
	cancel()
	in.Close()
	<-done
	w.eventually("it to go", func() bool {
		var n int // The file goes first, and then what the database knows of it.
		if err := w.srv.store.db.QueryRow(`SELECT count(*) FROM uploads`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 0 && len(w.uploads()) == 0
	})
}

// Files get there completely, whatever breaks on the way.
func TestFilesArriveInTheEnd(t *testing.T) {
	w := newWorld(t).up()
	large := strings.Repeat("0123456789abcdef", 1<<18) // More than all buffers between them hold.
	calls := make(chan struct{}, 100)
	breaks := 0
	w.rt.mu.Lock()
	w.rt.unpack = func() {
		calls <- struct{}{}
		if breaks++; breaks == 1 {
			w.wire.cut(false)
		}
	}
	w.rt.mu.Unlock()
	r := w.submit(withFiles(w.upload([2]string{"large", large}, [2]string{"last", "one"}), "say:x", "wait:go"))
	w.until(r.ID, api.Running)
	if len(calls) < 2 || w.rt.unpacks != 1 || w.rt.count(r.ID) != 1 {
		t.Fatalf("it was sent %d times, arrived %d times, and the job started %d times", len(calls), w.rt.unpacks, w.rt.count(r.ID))
	}
	if got := w.inJob(r.ID); !slices.Equal(got, []string{"/job=", "/job/large=" + large, "/job/last=one"}) {
		t.Fatal(len(got), " files")
	}
	w.rt.release("go")
	w.until(r.ID, api.Succeeded)
}

// An agent that restarts while files arrive asks for them again.
func TestFilesAndAgentRestart(t *testing.T) {
	w := newWorld(t).up()
	reached, on := make(chan struct{}), make(chan struct{})
	w.rt.mu.Lock()
	w.rt.unpack = func() { close(reached); <-on }
	w.rt.mu.Unlock()
	r := w.submit(withFiles(w.upload([2]string{"a", "b"}), "say:x"))
	<-reached
	if got := w.get(r.ID); got.State != api.Preparing {
		t.Fatal(got.State)
	}
	w.rt.mu.Lock()
	w.rt.unpack = nil
	w.rt.mu.Unlock()
	stop := w.stopAgent
	go func() { time.Sleep(50 * time.Millisecond); close(on) }()
	stop()
	w.startAgent()
	if w.until(r.ID, api.Succeeded); w.rt.count(r.ID) != 1 {
		t.Fatal(w.rt.count(r.ID))
	}
}

// One can stop a job that still waits for its files.
func TestStopWhileFilesArrive(t *testing.T) {
	w := newWorld(t).up()
	reached, on := make(chan struct{}, 9), make(chan struct{})
	w.rt.mu.Lock()
	w.rt.unpack = func() { reached <- struct{}{}; <-on }
	w.rt.mu.Unlock()
	r := w.submit(withFiles(w.upload([2]string{"a", "b"}), "say:x"))
	<-reached
	w.must("POST", "/runs/"+r.ID+"/stop", nil, 202, nil)
	w.until(r.ID, api.Cancelled)
	close(on)
	w.eventually("the container to go", func() bool { return !w.rt.exists(r.ID) })
	w.eventually("the records to go", func() bool {
		left, _ := filepath.Glob(filepath.Join(w.agentDir(), "runs", "*"))
		return len(left) == 0
	})
	if w.rt.count(r.ID) != 0 {
		t.Fatal("it started")
	}
}

func TestFilesThatDoNotFit(t *testing.T) {
	w := newWorld(t).up()
	w.rt.mu.Lock()
	w.rt.full = true
	w.rt.mu.Unlock()
	r := w.until(w.submit(withFiles(w.upload([2]string{"a", "b"}), "say:x")).ID, api.Failed)
	if want := "could not put the files that were sent into the container: no space left on device"; r.Reason != want || w.rt.count(r.ID) != 0 {
		t.Fatal(r.Reason)
	}
}

// A job that starts again elsewhere finds them as they were sent.
func TestFilesGoAlongToAnotherMachine(t *testing.T) {
	w := newWorld(t).up()
	spec := withFiles(w.upload([2]string{"a", "b"}), "wait:go")
	spec.OnNodeLoss = api.Rerun
	r := w.submit(spec)
	w.until(r.ID, api.Running)
	other := w.add("node-2")
	w.must("DELETE", "/nodes/node-1?force=1", nil, 204, nil)
	w.eventually("it to run elsewhere", func() bool { r := w.get(r.ID); return r.State == api.Running && r.Node == "node-2" })
	second := api.AssignmentID(r.ID, 2)
	if got := other.inJob(second); !slices.Equal(got, []string{"/job=", "/job/a=b"}) {
		t.Fatalf("%q", got)
	}
	other.rt.release("go")
	w.until(r.ID, api.Succeeded)
}

// Files that were sent stay as long as what the run left, also if that is nothing.
func TestSentFilesAreKept(t *testing.T) {
	w := newWorld(t).up()
	var ids []string
	for _, step := range []string{"write:a.txt=results", "say:nothing"} {
		id := w.submit(withFiles(w.upload([2]string{"a", "b"}), step)).ID
		w.until(id, api.Succeeded)
		w.eventually("its files", func() bool {
			var n int
			w.srv.store.db.QueryRow(`SELECT outputs_done FROM runs WHERE id = ?`, id).Scan(&n)
			return n == 1
		})
		w.age(id, 5)
		ids = append(ids, id)
	}
	var s api.Storage
	if w.must("GET", "/storage", nil, 200, &s); s.Sent == 0 {
		t.Fatalf("%+v", s)
	}
	w.must("PUT", "/storage/keep", api.Keep{OutputDays: 30}, 204, nil)
	for _, id := range ids {
		if r := w.get(id); r.Sent.Until == nil || time.Until(*r.Sent.Until).Round(24*time.Hour) != 25*24*time.Hour {
			t.Fatalf("%+v", r.Sent)
		}
	}
	w.must("PUT", "/storage/keep", api.Keep{OutputDays: 3}, 409, nil)
	w.must("PUT", "/storage/keep?force=1", api.Keep{OutputDays: 3}, 204, nil)
	w.eventually("them to go", func() bool { return len(w.uploads()) == 0 })
	for _, id := range ids {
		w.eventually("this to be noted", func() bool { return w.get(id).Sent.DeletedAt != nil })
		if r := w.get(id); r.Sent.Files != 1 || r.Sent.Until != nil {
			t.Fatalf("%+v", r.Sent)
		}
		for _, path := range []string{"/sent", "/sent.tar", "/sent/a"} {
			w.must("GET", "/runs/"+id+path, nil, 410, nil)
		}
	}
}

func TestFilesInBackups(t *testing.T) {
	w := newWorld(t).up()
	ended := w.submit(withFiles(w.upload([2]string{"a", "b"}), "say:x")).ID
	w.until(ended, api.Succeeded)
	w.eventually("the container to go", func() bool { return !w.rt.exists(ended) })
	w.stopAgent()
	waiting := w.submit(withFiles(w.upload([2]string{"c", "d"}), "say:y")).ID
	w.upload([2]string{"e", "f"}) // For no job yet.
	all, few := w.backup(true), w.backup(false)
	w.replace(all, true)
	if got := w.uploads(); len(got) != 3 {
		t.Fatal(got)
	}
	w.replace(few, true)
	if got := w.uploads(); len(got) != 1 {
		t.Fatal(got)
	}
	w.must("GET", "/runs/"+ended+"/sent", nil, 404, nil)
	var list api.OutputList
	if w.must("GET", "/runs/"+waiting+"/sent", nil, 200, &list); list.Files[0].Path != "c" {
		t.Fatalf("%+v", list)
	}

	// Without its files, a job must not start.
	gone := w.submit(withFiles(w.upload([2]string{"g", "h"}), "say:z")).ID
	if err := os.Remove(w.srv.uploadPath(w.get(gone).Spec.Upload)); err != nil {
		t.Fatal(err)
	}
	w.startAgent()
	w.until(waiting, api.Succeeded)
	if r := w.until(gone, api.Failed); r.Reason != "the files that were sent with it are no longer on the server" || w.rt.count(gone) != 0 {
		t.Fatalf("%+v", r)
	}
}

// With shared storage, an image must not decide where files end up.
func TestFilesBesideSharedStorage(t *testing.T) {
	w := newWorld(t)
	dir := filepath.Join(w.dir, "lab")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w.join()
	w.offer(agent.Offer{Shares: map[string]string{"lab": dir}})
	w.startAgent()
	w.ready("node-1")
	w.must("PATCH", "/users/admin", map[string]any{"identity": api.Identity{UID: 5001, GID: 5000}}, 200, nil)
	for _, image := range []string{"img", "has-job", "linked-job"} {
		spec := withFiles(w.upload([2]string{"a", "b"}), "wait:go")
		spec.Image, spec.Workspace = image, "shared/lab"
		r := w.submit(spec)
		if image != "img" {
			if r := w.until(r.ID, api.Failed); !strings.Contains(r.Reason, "its image has something at /job") {
				t.Fatal(r.Reason)
			}
			continue
		}
		w.until(r.ID, api.Running)
		_, made := w.rt.config(r.ID)
		if i := slices.IndexFunc(made, func(f container.File) bool { return f.Path == "/job/a" }); i < 0 || made[i].UID != 5001 || made[i].GID != 5000 {
			t.Fatalf("%+v", made)
		}
	}
	w.rt.release("go")
}

// An older agent would start a job without its files, and does not know that an image needs a login.
func TestOldAgentsGetNoFilesOrLogins(t *testing.T) {
	w := newWorld(t)
	w.join()
	cert, err := pki.LoadPair(filepath.Join(w.agentDir(), "node.pem"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/watch", func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode(api.Snapshot{Node: api.NodeInfo{CPUs: 4, Memory: 8 << 30, OS: "linux", Level: 1, Offer: api.Offer{Amount: api.Amount{CPUs: 4, Memory: 8 << 30}}}})
		rw.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	c, err := tls.Dial("tcp", w.addr, &tls.Config{ServerName: pki.ServerName, InsecureSkipVerify: true, Certificates: []tls.Certificate{cert}, NextProtos: []string{tunnel.Proto}})
	if err != nil {
		t.Fatal(err)
	}
	go tunnel.Serve(t.Context(), c, mux)
	w.ready("node-1")
	spec := withFiles(w.upload([2]string{"a", "b"}), "say:x")
	spec.Image = "img"
	if status, b := w.call("POST", "/projects/default/runs", spec); status != 400 || !strings.Contains(string(b), "Agents need version 0.8 or newer") {
		t.Fatal(status, string(b))
	}
	w.saveLogin("ghcr.io/acme", api.ImageLoginChange{User: "bot", Password: "x", Everyone: true}, 204)
	if status, b := w.call("POST", "/projects/default/runs", image(tool)); status != 400 || !strings.Contains(string(b), "Agents need version 0.9 or newer") {
		t.Fatal(status, string(b))
	}
	w.submit(script("say:x"))
}
