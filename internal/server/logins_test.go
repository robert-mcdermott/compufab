package server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"compufab/internal/api"
	"compufab/internal/container"
)

const tool = "ghcr.io/acme/tool:1"

func (w *world) saveLogin(registry string, c api.ImageLoginChange, status int, says ...string) {
	w.t.Helper()
	got, b := w.call("PUT", "/registries/"+registry, c)
	if got != status {
		w.t.Fatalf("%d %s", got, b)
	}
	for _, s := range says {
		if !strings.Contains(string(b), s) {
			w.t.Errorf("%s does not say %q", b, s)
		}
	}
}

func (w *world) logins() (out []api.ImageLogin) {
	w.t.Helper()
	w.must("GET", "/registries", nil, 200, &out)
	return out
}

func (f *fakeRuntime) pulled() []pull {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pulls)
}

func image(name string, steps ...string) api.RunSpec {
	return api.RunSpec{Image: name, Command: steps}
}

func TestPrivateImage(t *testing.T) {
	w := newWorld(t).up()
	w.rt.private = map[string]container.Login{tool: {User: "bot", Password: "s3cret-token"}}
	w.must("POST", "/projects", api.NewProject{Name: "web"}, 201, nil)
	w.must("POST", "/projects", api.NewProject{Name: "ops"}, 201, nil)
	w.must("PUT", "/projects/web/members/admin", nil, 204, nil)

	// Without a login, it fails as it always has.
	if r := w.until(w.submit(image(tool)).ID, api.Failed); !strings.Contains(r.Reason, "unauthorized") {
		t.Fatal(r.Reason)
	}

	w.saveLogin("ghcr.io/acme", api.ImageLoginChange{User: "bot", Password: "s3cret-token", Projects: []string{"web"}}, 204)
	if l := w.logins(); len(l) != 1 || l[0].Registry != "ghcr.io/acme" || l[0].User != "bot" || !slices.Equal(l[0].Projects, []string{"web"}) || l[0].UsedAt != nil || l[0].ChangedBy != "admin" {
		t.Fatalf("%+v", l)
	}

	// Other projects are refused, not even administrators get around that.
	for _, name := range []string{tool, "GHCR.IO/acme/tool:1", "ghcr.io/acme/tool@sha256:0123"} {
		if status, b := w.call("POST", "/projects/ops/runs", image(name)); status != 400 || !strings.Contains(string(b), "the project ops may not use the images at ghcr.io/acme") {
			t.Fatal(status, string(b))
		}
	}

	in := func(project string, spec api.RunSpec) string {
		t.Helper()
		var r api.Run
		w.must("POST", "/projects/"+project+"/runs", spec, 201, &r)
		return r.ID
	}
	id := in("web", image(tool, "say:x", "wait:go"))
	w.until(id, api.Running)
	p := w.rt.pulled()
	if last := p[len(p)-1]; last.image != tool || last.login == nil || *last.login != (container.Login{User: "bot", Password: "s3cret-token"}) {
		t.Fatalf("%+v", last)
	}
	if w.logins()[0].UsedAt == nil {
		t.Error("nobody can see that it was used")
	}

	// Now it is there. The next run needs no login, and others still may not use it, whatever they call it.
	w.until(in("web", image(tool)), api.Succeeded)
	if n := len(w.rt.pulled()); n != len(p) {
		t.Fatal("downloaded again")
	}
	w.rt.mu.Lock()
	w.rt.alias = map[string]string{"tool:1": tool, "sha256:0123": tool}
	w.rt.mu.Unlock()
	for _, name := range []string{"tool:1", "sha256:0123"} {
		if r := w.until(in("ops", image(name)), api.Failed); !strings.Contains(r.Reason, "is from ghcr.io/acme") {
			t.Errorf("%s: %s", name, r.Reason)
		}
	}
	w.until(in("ops", image("img")), api.Succeeded)

	// The password is in the database, and nowhere else.
	cfg, _ := w.rt.config(id)
	where := []string{string(mustJSON(cfg))}
	filepath.WalkDir(w.dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && !strings.Contains(path, "cfab.db") {
			b, _ := os.ReadFile(path)
			where = append(where, path+": "+string(b))
		}
		return nil
	})
	for _, path := range []string{"/registries", "/audit", "/runs", "/runs/" + id, "/nodes"} {
		_, b := w.call("GET", path, nil)
		where = append(where, path+": "+string(b))
	}
	for _, x := range where {
		if strings.Contains(x, "s3cret") {
			t.Errorf("the password is in %.300s", x)
		}
	}
	if len(where) < 10 {
		t.Fatal("this looked at too little: ", len(where))
	}
	if _, b := w.call("GET", "/audit", nil); !strings.Contains(string(b), `"machine node-1, for run `+id+`"`) {
		t.Errorf("%s", b)
	}
	w.rt.release("go")
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// What was allowed when a run was submitted may not be when it starts.
func TestLoginTakenAway(t *testing.T) {
	w := newWorld(t).up()
	w.rt.private = map[string]container.Login{tool: {User: "bot", Password: "new"}}
	mine := api.ImageLoginChange{User: "bot", Password: "old", Projects: []string{"default"}}
	w.saveLogin("ghcr.io/acme", mine, 204)
	r := w.until(w.submit(image(tool)).ID, api.Failed)
	if !strings.Contains(r.Reason, "with the login for ghcr.io/acme: unauthorized") {
		t.Fatal(r.Reason)
	}
	w.saveLogin("ghcr.io/acme", api.ImageLoginChange{User: "bot", Password: "new", Projects: []string{"default"}}, 204)

	node := w.nodeNamed("node-1")
	w.must("POST", "/nodes/node-1/drain", nil, 204, nil)
	waiting := w.submit(image(tool))
	w.must("POST", "/projects", api.NewProject{Name: "web"}, 201, nil)
	w.saveLogin("ghcr.io/acme", api.ImageLoginChange{User: "bot", Projects: []string{"web"}}, 204)
	w.must("POST", "/nodes/"+node.ID+"/resume", nil, 204, nil)
	if r := w.until(waiting.ID, api.Failed); !strings.Contains(r.Reason, "may not use the images at ghcr.io/acme") {
		t.Fatal(r.Reason)
	}

	// The password was kept through that change.
	w.saveLogin("ghcr.io/acme", api.ImageLoginChange{User: "bot", Everyone: true}, 204)
	w.until(w.submit(image(tool)).ID, api.Succeeded)
	w.must("DELETE", "/registries/ghcr.io/acme", nil, 204, nil)
	w.must("DELETE", "/registries/ghcr.io/acme", nil, 404, nil)
	if len(w.logins()) != 0 {
		t.Fatal("it is still there")
	}
}

// A run that waits for its login can be stopped, and one that a restart of the
// agent interrupts asks again.
func TestWaitingForALogin(t *testing.T) {
	w := newWorld(t).up()
	w.rt.private = map[string]container.Login{tool: {User: "bot", Password: "x"}}
	w.saveLogin("ghcr.io/acme", api.ImageLoginChange{User: "bot", Password: "x", Everyone: true}, 204)
	w.rt.pulling = make(chan struct{}) // Only for images that nobody has.
	w.rt.mu.Lock()
	delete(w.rt.private, tool)
	w.rt.mu.Unlock()
	r := w.submit(image(tool))
	w.eventually("the download to begin", func() bool { return len(w.rt.pulled()) == 1 })
	w.stopAgent()
	w.rt.mu.Lock()
	w.rt.private = map[string]container.Login{tool: {User: "bot", Password: "x"}}
	w.rt.mu.Unlock()
	w.startAgent()
	w.until(r.ID, api.Succeeded)
	for i, p := range w.rt.pulled() {
		if p.login == nil || p.login.Password != "x" {
			t.Errorf("download %d had %+v", i, p.login)
		}
	}
}

func TestLoginsThatAreRefused(t *testing.T) {
	w := newWorld(t).up()
	some, all := []string{"default"}, api.ImageLoginChange{User: "bot", Password: "x", Everyone: true}
	w.saveLogin("acme", all, 400, `"registry"`)
	w.saveLogin("ghcr.io/acme/tool:1", all, 400, `"registry"`)
	w.saveLogin("ghcr.io", api.ImageLoginChange{Password: "x", Projects: some}, 400, `"user"`)
	w.saveLogin("ghcr.io", api.ImageLoginChange{User: "bot", Projects: some}, 400, `"password"`)
	w.saveLogin("ghcr.io", api.ImageLoginChange{User: "bot", Password: "x"}, 400, `"projects"`)
	w.saveLogin("ghcr.io", api.ImageLoginChange{User: "bot", Password: "x", Everyone: true, Projects: some}, 400, `"projects"`)
	w.saveLogin("ghcr.io", api.ImageLoginChange{User: "bot", Password: "x", Projects: []string{"nope"}}, 400, "there is no project named nope")
	if len(w.logins()) != 0 {
		t.Fatal("something was saved")
	}
	// Nobody else could use public images any more.
	w.saveLogin("docker.io", api.ImageLoginChange{User: "bot", Password: "x", Projects: some}, 400, "has to be for everyone")
	w.saveLogin("index.docker.io%2Fv1%2F", all, 204)
	w.saveLogin("docker.io/acme", api.ImageLoginChange{User: "bot", Password: "x", Projects: some}, 204)
	w.saveLogin("docker.io/acme", api.ImageLoginChange{User: "other", Projects: some}, 400, "is needed for another user")
	if l := w.logins(); len(l) != 2 || l[0].Registry != "docker.io" || !l[0].Everyone {
		t.Fatalf("%+v", l)
	}
	for i := range mostLogins - 2 {
		w.saveLogin(fmt.Sprintf("r%d.example.org", i), all, 204)
	}
	w.saveLogin("one.more.example.org", all, 409, "too many")
	w.saveLogin("docker.io", all, 204) // Those that are there can still change.
	w.become("ann", "default")
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		path := "/registries/docker.io"
		if method == "GET" {
			path = "/registries"
		}
		w.must(method, path, all, 403, nil)
	}
}

// Apps are no way around it.
func TestPrivateApp(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	w.must("POST", "/projects", api.NewProject{Name: "web"}, 201, nil)
	w.must("PUT", "/templates/ours", api.Template{Image: tool, Port: 80}, 200, nil)
	w.saveLogin("ghcr.io/acme", api.ImageLoginChange{User: "bot", Password: "x", Projects: []string{"web"}}, 204)
	if status, b := w.call("POST", "/projects/default/apps", api.Launch{Template: "ours"}); status != 400 || !strings.Contains(string(b), "the project default may not use") {
		t.Fatal(status, string(b))
	}
}
