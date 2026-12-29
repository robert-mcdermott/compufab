package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"compufab/internal/agent"
	"compufab/internal/api"
)

func (w *world) team(name string) api.TeamApp {
	w.t.Helper()
	var a api.TeamApp
	w.must("GET", "/team-apps/"+name, nil, 200, &a)
	return a
}

func (w *world) teamIs(name string, want api.TeamState) (a api.TeamApp) {
	w.t.Helper()
	w.eventually(name+" to be "+string(want), func() bool { a = w.team(name); return a.State == want })
	return a
}

func (w *world) addTeam(req api.NewTeamApp) api.TeamApp {
	w.t.Helper()
	var a api.TeamApp
	w.must("POST", "/team-apps", req, 201, &a)
	return a
}

func (w *world) change(name string, c api.TeamAppChange) (a api.TeamApp) {
	w.t.Helper()
	w.must("PATCH", "/team-apps/"+name, c, 200, &a)
	return a
}

// TestTeamApp follows an app that a team shares, and those who must not get in.
func TestTeamApp(t *testing.T) {
	w := newWorld(t, withPorts(2)).up()
	w.must("PUT", "/templates/notes", webApp(api.Template{Title: "Notes", Workspace: "/files", Command: []string{"say:hello", "serve:go"}, Env: map[string]string{"A": "1", "B": "1"}}), 200, nil)
	w.must("POST", "/projects", api.NewProject{Name: "ops"}, 201, nil)
	w.must("POST", "/users", api.NewUser{Name: "ann", Role: api.Member, Projects: []string{"ops"}}, 201, nil)
	w.must("POST", "/users", api.NewUser{Name: "bob", Role: api.Member, Projects: []string{"default"}}, 201, nil)
	req := api.NewTeamApp{Name: "wiki", Project: "ops", Template: "notes", TeamAppSettings: api.TeamAppSettings{Title: "Our wiki", CPUs: 0.5, Env: map[string]string{"B": "2"}},
		Secrets: map[string]string{"PASSWORD": "s3cret-value"}}
	for field, spoil := range map[string]func(*api.NewTeamApp){
		"name":     func(x *api.NewTeamApp) { x.Name = "Wiki" },
		"project":  func(x *api.NewTeamApp) { x.Project = "none" },
		"template": func(x *api.NewTeamApp) { x.Template = "none" },
		"memory":   func(x *api.NewTeamApp) { x.Memory = 1 },
		"secrets":  func(x *api.NewTeamApp) { x.Secrets = map[string]string{"B": "x"} },
	} {
		bad := req
		spoil(&bad)
		if status, b := w.call("POST", "/team-apps", bad); status != 400 || !strings.Contains(string(b), `"field":"`+field+`"`) {
			t.Errorf("%s: %d %s", field, status, b)
		}
	}
	bad := req
	bad.Name = "abcdefghij" // It could be the ID of a run.
	w.must("POST", "/team-apps", bad, 400, nil)
	bad = req
	bad.CPUs = 64
	w.must("POST", "/team-apps", bad, 400, nil)
	a := w.addTeam(req)
	w.must("POST", "/team-apps", req, 409, nil)
	if m := a.Manage; a.Title != "Our wiki" || a.CanOpen || m == nil || m.Run == "" || !slices.Equal(m.Secrets, []string{"PASSWORD"}) || m.Spec.CPUs != 0.5 || m.Spec.Env["B"] != "2" || m.Spec.App.IdleAfter != 0 {
		t.Fatalf("%+v %+v", a, m)
	}
	run := a.Manage.Run
	w.until(run, api.Running)

	portal := "https://" + w.addr
	ann, bob, admin, nobody := w.signIn("ann"), w.signIn("bob"), w.signIn("admin"), w.tab()
	leads := func(b *tab, to, want string) {
		t.Helper()
		if resp, _ := b.do("GET", portal+to, ""); resp.Header.Get("Location") != want {
			t.Errorf("%s leads to %q, want %q", to, resp.Header.Get("Location"), want)
		}
	}
	leads(ann, "/open/wiki?to=/files/x", "/#/open/wiki?to=%2Ffiles%2Fx&wait=1") // Not yet.
	w.rt.release("go")
	a = w.teamIs("wiki", api.TeamRunning)
	if a.ReadyAt == nil || a.Manage.Node != "node-1" || a.Manage.FilesOn != "node-1" {
		t.Fatalf("%+v %+v", a, a.Manage)
	}

	origin, used := ann.open("wiki", true)
	ann.want(200, "home", "GET", origin+"/", "")
	ann.want(200, "", "PUT", origin+"/files/page", "our text")
	for _, b := range []*tab{bob, admin} {
		leads(b, "/open/wiki", "/#/open/wiki?wait=1")
		b.want(403, "Open this app from the portal", "GET", origin+"/", "")
		b.want(403, "already been used", "GET", used, "")
	}
	leads(nobody, "/open/wiki?to=/files/page", "/#/open/wiki?to=%2Ffiles%2Fpage")
	for _, to := range []string{"https://evil.example/", "//evil.example/", "/\\evil.example", "/.cfab/enter", "files"} {
		leads(nobody, "/open/wiki?to="+url.QueryEscape(to), "/#/open/wiki")
	}

	// A bookmark of a page in the app works for a member who is signed in.
	fresh := w.signIn("ann")
	resp, _ := fresh.do("GET", origin+"/files/page?a=1&b=2", "", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document")
	for range 3 {
		if resp.StatusCode != 303 {
			t.Fatal(resp.StatusCode)
		}
		resp, _ = fresh.do("GET", resp.Header.Get("Location"), "")
		if to := resp.Header.Get("Location"); strings.HasPrefix(to, "/") {
			if to != "/files/page?a=1&b=2" {
				t.Fatal(to)
			}
			break
		}
	}
	fresh.want(200, "our text", "GET", origin+"/files/page", "")
	leads(bob, "/open/wiki?to=/files/page", "/#/open/wiki?to=%2Ffiles%2Fpage&wait=1")

	// The app hears who is there, and nobody can pretend.
	var got struct{ Header http.Header }
	r := ann.request("GET", origin+"/echo", "", "CompuFab-User", "admin")
	r.Header["CompuFab_User"], r.Header["compufab-user"] = []string{"admin"}, []string{"admin"}
	answer, err := ann.hc.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	if err := json.NewDecoder(answer.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for k, v := range got.Header {
		if strings.EqualFold(strings.ReplaceAll(k, "_", "-"), api.VisitorHeader) {
			if seen++; !slices.Equal(v, []string{"ann"}) {
				t.Errorf("%s: %q", k, v)
			}
		}
	}
	if seen != 1 {
		t.Errorf("%d headers: %v", seen, got.Header)
	}

	// Its run belongs to no person.
	for _, what := range []string{"/stop", "/lock", "/unlock", "/extend"} {
		w.must("POST", "/runs/"+run+what, nil, 409, nil)
	}
	var rs []api.Run
	if w.must("GET", "/runs", nil, 200, &rs); len(rs) != 1 || rs[0].TeamApp != "wiki" {
		t.Fatalf("%+v", rs)
	}
	if w.must("GET", "/runs?mine=1", nil, 200, &rs); len(rs) != 0 {
		t.Fatalf("%+v", rs)
	}

	// The secret is in the container, and nowhere else.
	cfg, _ := w.rt.config(run)
	if !slices.Contains(cfg.Env, "PASSWORD=s3cret-value") || !slices.Contains(cfg.Env, "A=1") || !slices.Contains(cfg.Env, "B=2") {
		t.Errorf("%q", cfg.Env)
	}
	for _, path := range []string{"/team-apps", "/team-apps/wiki", "/runs", "/runs/" + run, "/audit", "/events", "/nodes", "/runs/" + run + "/logs"} {
		if status, b := w.call("GET", path, nil); status != 200 || bytes.Contains(b, []byte("s3cret")) {
			t.Errorf("%s: %d %s", path, status, b)
		}
	}

	// What members see, and others do not.
	inPortal := func(b *tab, method, path string) (int, string) {
		resp, body := b.do(method, portal+"/api/v1"+path, "", "Sec-Fetch-Site", "same-origin")
		return resp.StatusCode, body
	}
	if status, body := inPortal(ann, "GET", "/team-apps"); status != 200 || !strings.Contains(body, `"can_open":true`) || strings.Contains(body, "manage") || strings.Contains(body, "PASSWORD") {
		t.Error(status, body)
	}
	if status, body := inPortal(bob, "GET", "/team-apps"); status != 200 || strings.TrimSpace(body) != "[]" {
		t.Error(status, body)
	}
	for _, x := range []struct {
		b      *tab
		method string
		path   string
		want   int
	}{{bob, "GET", "/team-apps/wiki", 404}, {ann, "POST", "/team-apps/wiki/stop", 403}, {ann, "DELETE", "/team-apps/wiki", 403},
		{ann, "POST", "/team-apps", 403}, {ann, "PATCH", "/team-apps/wiki", 403}, {ann, "POST", "/team-apps/wiki/start", 403},
		{ann, "GET", "/runs/" + run, 404}, {ann, "GET", "/runs/" + run + "/logs", 404}, {bob, "POST", "/runs/" + run + "/stop", 404}} {
		if status, body := inPortal(x.b, x.method, x.path); status != x.want {
			t.Errorf("%s %s: %d %s", x.method, x.path, status, body)
		}
	}
	if _, body := inPortal(ann, "GET", "/runs"); strings.TrimSpace(body) != "[]" {
		t.Error(body)
	}
	if _, body := inPortal(bob, "GET", "/nodes"); strings.Contains(body, "wiki") {
		t.Error(body)
	}

	// Who leaves the project is out at once, also of what is open already.
	c, rd, err := ann.socket(origin, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	w.must("DELETE", "/projects/ops/members/ann", nil, 204, nil)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, _, err := readFrame(rd); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the WebSocket is still open: ", err)
	}
	ann.want(403, "Open this app", "GET", origin+"/", "")
	leads(ann, "/open/wiki", "/#/open/wiki?wait=1")
}

// An app that ends starts again, after longer and longer, at the same address
// and with its files.
func TestTeamAppStartsAgain(t *testing.T) {
	w := newWorld(t, withPorts(2), func(w *world) { w.againAfter = 200 * time.Millisecond }).up()
	w.must("PUT", "/templates/notes", webApp(api.Template{Workspace: "/files", Command: []string{"say:up", "serve"}}), 200, nil)
	w.must("PUT", "/templates/broken", webApp(api.Template{Command: []string{"say:up", "exit:3"}}), 200, nil)
	a := w.addTeam(api.NewTeamApp{Name: "wiki", Project: "default", Template: "notes"})
	run := a.Manage.Run
	w.teamIs("wiki", api.TeamRunning)
	b := w.signIn("admin")
	origin, _ := b.open("wiki", true)
	b.want(200, "", "PUT", origin+"/files/page", "our text")

	for i, copy := range []string{run, run + "-2"} {
		if err := w.rt.Stop(t.Context(), "cfab-"+copy, 0); err != nil {
			t.Fatal(err)
		}
		w.eventually("it to have started again", func() bool { a = w.team("wiki"); return a.Manage.Restarts == i+1 && a.State == api.TeamRunning })
	}
	if m := a.Manage; m.Run != run || m.LastEnd != "exited with code 143" || m.LastEndAt == nil {
		t.Fatalf("%+v", m)
	}
	b.want(200, "our text", "GET", origin+"/files/page", "")
	if status, got := w.call("GET", "/runs/"+run+"/logs", nil); status != 200 || strings.Count(string(got), "up\n") != 3 || !strings.Contains(string(got), startedAgain) {
		t.Fatal(status, string(got))
	}

	// So it does when the server, the agent or the whole machine restarts.
	w.stopServer()
	w.startServer()
	w.ready("node-1")
	w.teamIs("wiki", api.TeamRunning)
	if n := w.rt.count(run + "-3"); n != 1 {
		t.Fatal("started again without need: ", n)
	}
	b = w.signIn("admin")
	origin, _ = b.open("wiki", true)
	b.want(200, "our text", "GET", origin+"/files/page", "")
	w.stopAgent()
	w.rt.lose(run + "-3")
	w.startAgent()
	w.eventually("it to be back after the machine lost it", func() bool {
		a = w.team("wiki")
		return a.State == api.TeamRunning && a.Manage.Run == run && w.get(run).Attempt == 4
	})

	// One that never works is tried less and less often, and says why.
	w.addTeam(api.NewTeamApp{Name: "bad", Project: "default", Template: "broken"})
	began := time.Now()
	w.eventually("four attempts", func() bool { return w.team("bad").Manage.Restarts >= 4 })
	if took := time.Since(began); took < (200+400+800)*time.Millisecond {
		t.Errorf("four attempts within %s", took)
	}
	if a = w.team("bad"); a.State != api.TeamStarting || !strings.Contains(a.Reason, "exited with code 3") {
		t.Fatalf("%+v", a)
	}
	w.must("DELETE", "/team-apps/bad", nil, 204, nil)
	w.must("GET", "/team-apps/bad", nil, 404, nil)
}

func TestTeamAppChanges(t *testing.T) {
	w := newWorld(t, withPorts(2)).up()
	notes := webApp(api.Template{Title: "Notes", Workspace: "/files", Env: map[string]string{"V": "1"}})
	w.must("PUT", "/templates/notes", notes, 200, nil)
	first := w.addTeam(api.NewTeamApp{Name: "wiki", Project: "default", Template: "notes", Secrets: map[string]string{"KEY": "one", "OLD": "x"}}).Manage.Run
	w.teamIs("wiki", api.TeamRunning)
	b := w.signIn("admin")
	origin, _ := b.open("wiki", true)
	b.want(200, "", "PUT", origin+"/files/page", "our text")
	env := func() []string { cfg, _ := w.rt.config(w.team("wiki").Manage.Run); return cfg.Env }
	last := first
	restarted := func(what string) {
		t.Helper()
		if a := w.teamIs("wiki", api.TeamRunning); a.Manage.Run == last {
			t.Fatal(what, " did not start it again")
		} else {
			last = a.Manage.Run
		}
		b.want(200, "our text", "GET", origin+"/files/page", "") // The same address, cookie and files.
	}

	// Only people care about the title.
	a := w.change("wiki", api.TeamAppChange{Settings: &api.TeamAppSettings{Title: "Our wiki"}})
	if a.Title != "Our wiki" || a.State != api.TeamRunning || a.Manage.Run != first || w.get(first).Spec.Name != "Our wiki" {
		t.Fatalf("%+v", a)
	}

	// A new version of the template changes nothing by itself.
	notes.Env = map[string]string{"V": "2"}
	w.must("PUT", "/templates/notes", notes, 200, nil)
	if m := w.team("wiki").Manage; m.Version != 1 || m.Latest != 2 || m.Previous != 0 || m.Run != first {
		t.Fatalf("%+v", m)
	}
	w.change("wiki", api.TeamAppChange{Version: new(int)})
	restarted("the update")
	if m := w.team("wiki").Manage; m.Version != 2 || m.Previous != 1 || !slices.Contains(env(), "V=2") {
		t.Fatalf("%+v", m)
	}
	w.change("wiki", api.TeamAppChange{Version: new(1)})
	restarted("going back")
	if m := w.team("wiki").Manage; m.Version != 1 || m.Previous != 2 || !slices.Contains(env(), "V=1") {
		t.Fatalf("%+v", m)
	}
	w.change("wiki", api.TeamAppChange{Settings: &api.TeamAppSettings{Title: "Our wiki", Memory: 1 << 29}, Secrets: map[string]string{"KEY": "two"}, Remove: []string{"OLD"}})
	restarted("the change")
	if got := env(); !slices.Contains(got, "KEY=two") || slices.ContainsFunc(got, func(x string) bool { return strings.HasPrefix(x, "OLD=") }) || w.get(last).Spec.Memory != 1<<29 {
		t.Fatalf("%q", got)
	}
	if a := w.change("wiki", api.TeamAppChange{Settings: &a.Manage.Settings, Version: new(1)}); a.Manage.Settings.Memory != 0 {
		t.Fatalf("%+v", a.Manage.Settings) // They replace what there was.
	}
	restarted("the change back")
	if a := w.change("wiki", api.TeamAppChange{}); a.Manage.Run != last || a.State != api.TeamRunning {
		t.Fatalf("%+v", a)
	}

	w.must("PATCH", "/team-apps/wiki", api.TeamAppChange{Version: new(9)}, 400, nil)
	w.must("PATCH", "/team-apps/wiki", api.TeamAppChange{Remove: []string{"NONE"}}, 400, nil)
	w.must("PATCH", "/team-apps/wiki", api.TeamAppChange{Secrets: map[string]string{"NOT GOOD=": "x"}}, 400, nil)
	w.must("DELETE", "/templates/notes", nil, 204, nil)
	w.must("PATCH", "/team-apps/wiki", api.TeamAppChange{Version: new(int)}, 409, nil)
	if m := w.team("wiki").Manage; m.Latest != 0 {
		t.Fatalf("%+v", m)
	}

	// Stopped is stopped, whatever else changes.
	w.must("POST", "/team-apps/wiki/stop", nil, 200, nil)
	w.teamIs("wiki", api.TeamStopped)
	b.want(503, "This app is stopped", "GET", origin+"/", "")
	w.change("wiki", api.TeamAppChange{Settings: &api.TeamAppSettings{Env: map[string]string{"NEW": "1"}}})
	time.Sleep(1200 * time.Millisecond) // The server looks every second.
	if a := w.team("wiki"); a.State != api.TeamStopped || a.Manage.Run != last {
		t.Fatalf("%+v", a)
	}
	w.must("POST", "/team-apps/wiki/start", nil, 200, nil)
	restarted("starting it")
	if !slices.Contains(env(), "NEW=1") {
		t.Fatalf("%q", env())
	}

	w.must("DELETE", "/team-apps/wiki", nil, 409, nil)
	if w.rt.volumeCount() != 1 {
		t.Fatal(w.rt.volumeCount())
	}
	w.must("DELETE", "/team-apps/wiki?files=delete", nil, 204, nil)
	b.want(404, "no app here", "GET", origin+"/", "")
	w.eventually("the files to go", func() bool { return w.rt.volumeCount() == 0 })
	w.must("PATCH", "/team-apps/wiki", api.TeamAppChange{}, 404, nil)
	w.must("DELETE", "/team-apps/wiki", nil, 404, nil)
	w.must("POST", "/team-apps/wiki/stop", nil, 404, nil)
	w.must("POST", "/team-apps/wiki/start", nil, 404, nil)
	w.must("PUT", "/templates/notes", notes, 200, nil)
	w.addTeam(api.NewTeamApp{Name: "wiki", Project: "default", Template: "notes"}) // The name is free again.
	w.teamIs("wiki", api.TeamRunning)
	origin, _ = b.open("wiki", true)
	b.want(404, "", "GET", origin+"/files/page", "")
}

// Without files, an app goes wherever there is room. With files, it stays.
func TestTeamAppsAndMachines(t *testing.T) {
	w := newWorld(t, withPorts(3)).up()
	w.must("PUT", "/templates/notes", webApp(api.Template{Workspace: "/files"}), 200, nil)
	w.addTeam(api.NewTeamApp{Name: "wiki", Project: "default", Template: "notes"})
	w.addTeam(api.NewTeamApp{Name: "page", Project: "default", Template: "notes", TeamAppSettings: api.TeamAppSettings{NoFiles: true}})
	w.teamIs("wiki", api.TeamRunning)
	if a := w.teamIs("page", api.TeamRunning); a.Manage.FilesOn != "" || a.Manage.Node != "node-1" {
		t.Fatalf("%+v", a.Manage)
	}
	var ps []api.Project
	if w.must("GET", "/projects", nil, 200, &ps); ps[0].Used.CPUs != 2 {
		t.Fatalf("%+v", ps)
	}
	w.must("POST", "/nodes/node-1/drain", nil, 204, nil)
	time.Sleep(1200 * time.Millisecond)
	if a := w.team("page"); a.State != api.TeamRunning || a.Manage.Node != "node-1" { // There is nowhere to go.
		t.Fatalf("%+v", a)
	}
	w.add("node-2")
	w.eventually("the app without files to move", func() bool { a := w.team("page"); return a.State == api.TeamRunning && a.Manage.Node == "node-2" })
	if a := w.team("wiki"); a.State != api.TeamRunning || a.Manage.Node != "node-1" || a.Manage.FilesOn != "node-1" {
		t.Fatalf("%+v", a)
	}

	// Its files go with their machine. It must not begin elsewhere as if nothing had happened.
	w.must("DELETE", "/nodes/node-1", nil, 409, nil)
	w.must("DELETE", "/nodes/node-1?force=1", nil, 204, nil)
	a := w.teamIs("wiki", api.TeamStopped)
	if !strings.Contains(a.Reason, "its files were on node-1, which was removed") || a.Manage.FilesOn != "" {
		t.Fatalf("%+v %+v", a, a.Manage)
	}
	w.must("POST", "/team-apps/wiki/start", nil, 200, nil)
	if a := w.teamIs("wiki", api.TeamRunning); a.Manage.Node != "node-2" || a.Reason != "" {
		t.Fatalf("%+v", a)
	}
}

// A machine that is lent only at some hours is no place for something that
// should always be there.
func TestTeamAppNeedsAllHours(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	w.must("PUT", "/templates/notes", webApp(api.Template{}), 200, nil)
	until := time.Now().Add(time.Hour)
	w.offer(agent.Offer{Hours: otherHours(), LendUntil: &until})
	w.eventually("the hours", func() bool { return w.nodeNamed("node-1").Info.Offer.Lending != nil })
	if status, b := w.call("POST", "/team-apps", api.NewTeamApp{Name: "wiki", Project: "default", Template: "notes"}); status == 201 {
		var a api.TeamApp
		w.eventually("the reason", func() bool { a = w.team("wiki"); return strings.Contains(a.Reason, "hours") })
		if a.State != api.TeamWaiting {
			t.Fatalf("%+v", a)
		}
		w.offer(agent.Offer{})
		w.teamIs("wiki", api.TeamRunning)
	} else if status != 400 || !strings.Contains(string(b), "hours") {
		t.Fatal(status, string(b))
	}
}

// With names of their own, apps have an address that says what they are.
func TestTeamAppDomain(t *testing.T) {
	w := newWorld(t, func(w *world) { w.opts.AppDomain = "apps.test" }).up()
	w.must("PUT", "/templates/notes", webApp(api.Template{}), 200, nil)
	w.addTeam(api.NewTeamApp{Name: "wiki", Project: "default", Template: "notes"})
	w.teamIs("wiki", api.TeamRunning)
	b := w.signIn("admin")
	origin, _ := b.open("wiki", true)
	if origin != "https://wiki.apps.test" {
		t.Fatal(origin)
	}
	b.want(200, "home", "GET", origin+"/", "")
	w.tab().want(403, "Open this app from the portal", "GET", origin+"/", "", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document")
}

func TestTeamAppWithoutAddresses(t *testing.T) {
	w := newWorld(t).up()
	w.must("PUT", "/templates/notes", webApp(api.Template{}), 200, nil)
	w.must("POST", "/team-apps", api.NewTeamApp{Name: "wiki", Project: "default", Template: "notes"}, 503, nil)
}

// The log of an app that runs for months keeps its newest part, also when the
// runtime begins a new one.
func TestTeamAppLog(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	w.must("PUT", "/templates/notes", webApp(api.Template{Command: []string{"say:a first line that is long", "serve"}}), 200, nil)
	run := w.addTeam(api.NewTeamApp{Name: "wiki", Project: "default", Template: "notes"}).Manage.Run
	w.teamIs("wiki", api.TeamRunning)
	logs := func() string { _, b := w.call("GET", "/runs/"+run+"/logs", nil); return string(b) }
	w.eventually("the first line", func() bool { return logs() == "a first line that is long\n" })
	w.rt.cutLog(run, "new\n")
	w.eventually("the next one", func() bool { return logs() == "a first line that is long\nnew\n" })
	w.rt.cutLog(run, "new\nand more\n")
	w.eventually("the one after", func() bool { return logs() == "a first line that is long\nnew\nand more\n" })
}

func TestLogParts(t *testing.T) {
	t.Parallel()
	s := &Server{dir: t.TempDir()}
	if err := os.Mkdir(s.dir+"/logs", 0o700); err != nil {
		t.Fatal(err)
	}
	follower := &logReader{s: s, id: "x"}
	defer follower.Close()
	var followed, sent int64
	block := bytes.Repeat([]byte("0123456789abcde\n"), 1<<16) // 1 MiB.
	for range 3 {                                             // Each time, the server continues where it was.
		_, last := s.logParts("x")
		p := &partWriter{s: s, id: "x"}
		if err := p.open(last); err != nil {
			t.Fatal(err)
		}
		if at := int64(last)*logPartSize + p.size; at != sent {
			t.Fatalf("continues at %d, want %d", at, sent)
		}
		for range 19 {
			n, err := p.Write(block)
			if sent += int64(n); err != nil || n != len(block) {
				t.Fatal(n, err)
			}
			m, err := follower.copyTo(new(bytes.Buffer))
			if followed += m; err != nil {
				t.Fatal(err)
			}
		}
		if err := p.f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if first, last := s.logParts("x"); first != 2 || last != 3 || followed != sent {
		t.Fatalf("parts %d to %d; followed %d of %d", first, last, followed, sent)
	}
	var all bytes.Buffer
	late := &logReader{s: s, id: "x"}
	defer late.Close()
	if _, err := late.copyTo(&all); err != nil || int64(all.Len()) != sent-2*logPartSize || !bytes.HasPrefix(all.Bytes(), block[:32]) {
		t.Fatal(all.Len(), err)
	}
	if err := s.removeLog("x"); err != nil || len(s.logFiles("x")) != 1 {
		t.Fatal(err, s.logFiles("x"))
	}
}
