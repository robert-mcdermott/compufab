package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"compufab/internal/agent"
	"compufab/internal/api"
	"compufab/internal/container"
)

func TestMain(m *testing.M) {
	agent.System = "linux"                                                // Whatever the tests run on.
	agent.Helper = func() ([]byte, error) { return []byte("relay"), nil } // The fake runtime has its own.
	agent.CgroupOf = func(pid int) string { box, _ := gpuProcesses.Load(pid); return fmt.Sprint("0::/", box) }
	code := m.Run()
	if all := flag.Lookup("test.run").Value.String()+flag.Lookup("test.skip").Value.String()+flag.Lookup("test.list").Value.String() == ""; all && code == 0 {
		for _, x := range unseen() {
			fmt.Println("no test got this answer, which is in openapi.json:", x)
			code = 1
		}
	}
	os.Exit(code)
}

func withPorts(n int) func(*world) { return func(w *world) { w.appPorts = n } }

// tab is a person's browser. Like real ones, it sends a cookie to every port
// of the host that set it.
type tab struct {
	w       *world
	cookies map[string]map[string]string // By host, then name.
	hc      *http.Client
}

func (w *world) tab() *tab {
	b := &tab{w: w, cookies: map[string]map[string]string{}}
	tr := w.hc.Transport.(checked).Transport.Clone()
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if strings.HasSuffix(addr, ".test:443") { // Every made-up name is the server.
			addr = w.addr
		}
		return new(net.Dialer).DialContext(ctx, network, addr)
	}
	b.hc = &http.Client{Transport: checked{tr, w.t}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return b
}

// signIn returns a browser in which name is signed in to the portal.
func (w *world) signIn(name string) *tab {
	w.t.Helper()
	var c api.SignInCode
	w.must("POST", "/users/"+name+"/code", nil, 201, &c)
	b := w.tab()
	if resp, body := b.do("POST", "https://"+w.portalHost()+"/api/v1/sign-in", fmt.Sprintf(`{"code":%q}`, c.Code)); resp.StatusCode != 200 {
		w.t.Fatal(resp.StatusCode, body)
	}
	return b
}

func (w *world) portalHost() string {
	if w.opts.AppDomain != "" {
		return "portal.test"
	}
	return w.addr
}

func (b *tab) request(method, address, body string, header ...string) *http.Request {
	b.w.t.Helper()
	req, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		b.w.t.Fatal(err)
	}
	for name, v := range b.cookies[req.URL.Hostname()] {
		req.AddCookie(&http.Cookie{Name: name, Value: v})
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return req
}

func (b *tab) keep(resp *http.Response) {
	host := resp.Request.URL.Hostname()
	for _, c := range resp.Cookies() {
		if b.cookies[host] == nil {
			b.cookies[host] = map[string]string{}
		}
		if b.cookies[host][c.Name] = c.Value; c.MaxAge < 0 {
			delete(b.cookies[host], c.Name)
		}
	}
}

func (b *tab) do(method, address, body string, header ...string) (*http.Response, string) {
	b.w.t.Helper()
	resp, err := b.hc.Do(b.request(method, address, body, header...))
	if err != nil {
		b.w.t.Fatal(err)
	}
	defer resp.Body.Close()
	b.keep(resp)
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		b.w.t.Fatal(err)
	}
	return resp, string(data)
}

// open clicks the Open button. It returns the app's origin and the link with
// the ticket, which it has used unless told to keep it.
func (b *tab) open(run string, use bool) (origin, ticket string) {
	b.w.t.Helper()
	resp, body := b.do("GET", "https://"+b.w.portalHost()+"/open/"+run, "")
	ticket = resp.Header.Get("Location")
	u, err := url.Parse(ticket)
	if resp.StatusCode != 303 || err != nil || u.Host == "" {
		b.w.t.Fatal(resp.StatusCode, body, ticket)
	}
	origin = "https://" + u.Host
	if use {
		if resp, body := b.do("GET", ticket, "", "Sec-Fetch-Site", "same-site"); resp.StatusCode != 303 || resp.Header.Get("Location") != "/" {
			b.w.t.Fatal(resp.StatusCode, body)
		}
	}
	return origin, ticket
}

func (b *tab) want(status int, text, method, address, body string, header ...string) {
	b.w.t.Helper()
	if resp, got := b.do(method, address, body, header...); resp.StatusCode != status || !strings.Contains(got, text) {
		b.w.t.Fatalf("%s %s: got %d %q, want %d %q", method, address, resp.StatusCode, got, status, text)
	}
}

func webApp(t api.Template) api.Template {
	t.Image, t.Port, t.Ready = "img", 8000, "/ready"
	if t.Command == nil {
		t.Command = []string{"serve"}
	}
	return t
}

func (w *world) launch(l api.Launch) api.Run {
	w.t.Helper()
	var r api.Run
	w.must("POST", "/projects/default/apps", l, 201, &r)
	return r
}

func (w *world) appReady(id string) api.Run {
	w.t.Helper()
	var r api.Run
	w.eventually("the app to be ready", func() bool { r = w.get(id); return r.App != nil && r.App.Ready })
	return r
}

// An app gets the directory that it keeps files in, whether or not it lasts.
func TestAppWithoutWorkspace(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	w.must("PUT", "/templates/web", webApp(api.Template{Workspace: "/files"}), 200, nil)
	for workspace, volumes := range map[string]int{"": 1, "none": 0} {
		r := w.appReady(w.launch(api.Launch{Template: "web", Workspace: workspace}).ID)
		cfg, made := w.rt.config(r.ID)
		if n := len(slices.DeleteFunc(slices.Clone(made), func(f container.File) bool { return f.Path != "/files" || f.Mode != 0o777 })); n != 1 || len(cfg.Mounts) != volumes {
			t.Errorf("%q: %+v %+v", workspace, made, cfg.Mounts)
		}
		w.must("POST", "/runs/"+r.ID+"/stop", nil, 202, nil)
		w.until(r.ID, api.Cancelled)
	}
	w.must("PUT", "/templates/web", webApp(api.Template{}), 200, nil) // This one keeps no files at all.
	r := w.appReady(w.launch(api.Launch{Template: "web"}).ID)
	if _, made := w.rt.config(r.ID); slices.ContainsFunc(made, func(f container.File) bool { return f.Path == "/files" || f.Path == "" }) {
		t.Errorf("%+v", made)
	}
}

// TestApp follows the way this is meant to be used, and then what must not
// work: getting in with only a link.
func TestApp(t *testing.T) {
	w := newWorld(t, withPorts(3)).up()
	admin := w.token
	w.must("PUT", "/templates/web", webApp(api.Template{Title: "Web", Workspace: "/files", Command: []string{"say:hello", "serve:go"}}), 200, nil)
	w.become("ann", "default")
	r := w.launch(api.Launch{Template: "web"})
	if r.Spec.Name != "Web" || r.Spec.Workspace != "main" || r.Spec.App.Version != 1 {
		t.Fatalf("%+v", r.Spec)
	}
	w.until(r.ID, api.Running)
	ann := w.token
	w.token = admin
	w.must("POST", "/users", api.NewUser{Name: "bob", Role: api.Member, Projects: []string{"default"}}, 201, nil)
	annTab, bobTab, adminTab, thief := w.signIn("ann"), w.signIn("bob"), w.signIn("admin"), w.tab()
	portal := "https://" + w.addr

	time.Sleep(100 * time.Millisecond)
	if got := w.get(r.ID); got.App == nil || got.App.Ready {
		t.Fatalf("not ready yet, but %+v", got.App)
	}
	if resp, _ := annTab.do("GET", portal+"/open/"+r.ID, ""); resp.Header.Get("Location") != "/#/runs/"+r.ID {
		t.Fatal("opened too early:", resp.Header)
	}
	w.rt.release("go")
	w.appReady(r.ID)

	origin, used := annTab.open(r.ID, true)
	annTab.want(200, "home", "GET", origin+"/", "")
	annTab.want(200, "", "PUT", origin+"/files/notebook", "my work")
	annTab.want(200, "my work", "GET", origin+"/files/notebook", "")

	// Nobody else gets in: not with the address, not with a used ticket, not
	// by asking for one, and not with one that was made for another browser.
	_, fresh := annTab.open(r.ID, false)
	for who, b := range map[string]*tab{"bob": bobTab, "admin": adminTab, "thief": thief} {
		b.want(403, "Open this app from the portal", "GET", origin+"/", "")
		b.want(403, `<a href="https://`+w.addr+`/#/apps">`, "GET", origin+"/", "")
		b.want(403, "Open this app from the portal", "GET", origin+"/files/notebook", "", "Sec-Fetch-Mode", "navigate")
		b.want(403, "already been used", "GET", used, "")
		b.want(403, "already been used", "GET", fresh, "")
		if resp, _ := b.do("GET", portal+"/open/"+r.ID, ""); resp.Header.Get("Location") != "/#/runs/"+r.ID {
			t.Fatal(who, resp.Header)
		}
	}
	// Nor with their own app's cookie under another name.
	bobTab.cookies["127.0.0.1"][appCookie+r.ID] = "guess"
	bobTab.want(403, "Open this app", "GET", origin+"/", "")

	w.token = ann
	w.must("POST", "/runs/"+r.ID+"/stop", nil, 202, nil)
	w.until(r.ID, api.Cancelled)
	annTab.want(410, "has ended", "GET", origin+"/", "")

	// A new run finds the file, at an address of its own.
	again := w.launch(api.Launch{Template: "web"})
	w.appReady(again.ID)
	next, _ := annTab.open(again.ID, true)
	if next == origin {
		t.Fatal("used the same address again right away")
	}
	annTab.want(200, "my work", "GET", next+"/files/notebook", "")
	if _, ok := annTab.cookies["127.0.0.1"][appCookie+r.ID]; ok {
		t.Fatal("the cookie of the app that ended is still there")
	}
	annTab.want(404, "no app here", "GET", strings.Replace(portal, w.addr, w.opts.AppListeners[2].Addr().String(), 1)+"/", "")
}

func TestAppRequests(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	w.must("PUT", "/templates/web", webApp(api.Template{}), 200, nil)
	r := w.launch(api.Launch{Template: "web"})
	w.appReady(r.ID)
	b := w.signIn("admin")
	origin, _ := b.open(r.ID, true)
	b.cookies["127.0.0.1"]["color"] = "green"

	_, body := b.do("GET", origin+"/echo?a=1;b=%zz", "", "X-Forwarded-For", "1.2.3.4")
	var got struct {
		Host, Query, Path string
		Header            http.Header
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err, body)
	}
	if got.Host != strings.TrimPrefix(origin, "https://") || got.Query != "a=1;b=%zz" || got.Header.Get("Cookie") != "color=green" ||
		got.Header.Get("X-Forwarded-Proto") != "https" || got.Header.Get("X-Forwarded-For") != "127.0.0.1" {
		t.Fatalf("%+v", got)
	}

	b.want(200, `"path":"/echo/a%2Fb"`, "GET", origin+"/echo/a%2Fb", "")

	resp, _ := b.do("GET", origin+"/cookies", "")
	if c := resp.Header.Values("Set-Cookie"); len(c) != 1 || c[0] != "color=blue; Path=/; HttpOnly" {
		t.Fatalf("%q", c)
	}
	if h := resp.Header; h.Get("Strict-Transport-Security")+h.Get("Clear-Site-Data") != "" ||
		!slices.Equal(h.Values("Content-Security-Policy"), []string{"img-src 'self'", "frame-ancestors 'self'"}) {
		t.Fatal(h)
	}
	if resp, _ := b.do("GET", origin+"/moved", ""); resp.Header.Get("Location") != origin+"/echo?x=1" {
		t.Fatal(resp.Header)
	}

	for _, c := range []struct {
		status int
		method string
		header []string
	}{
		{200, "GET", []string{"Sec-Fetch-Site", "same-origin"}},
		{200, "POST", []string{"Sec-Fetch-Site", "same-origin"}},
		{200, "GET", []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}},
		{403, "GET", []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "iframe"}},
		{403, "GET", []string{"Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "no-cors", "Sec-Fetch-Dest", "script"}},
		{403, "POST", []string{"Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}},
		{403, "POST", []string{"Origin", "https://127.0.0.1:1"}},
		{403, "GET", []string{"Service-Worker", "script"}},
	} {
		if resp, body := b.do(c.method, origin+"/echo", "", c.header...); resp.StatusCode != c.status {
			t.Errorf("%s %q: %d %s", c.method, c.header, resp.StatusCode, body)
		}
	}

	if _, _, err := b.socket(origin, "https://elsewhere.example"); err == nil {
		t.Error("another website could open a WebSocket")
	}
	c, rd, err := b.socket(origin, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, msg := range []string{"one", "two"} {
		c.Write(frame(1, msg))
		if _, got, err := readFrame(rd); err != nil || string(got) != msg {
			t.Fatalf("%q %v", got, err)
		}
	}
}

// socket opens a WebSocket to an app.
func (b *tab) socket(origin, from string) (net.Conn, *bufio.Reader, error) {
	host := strings.TrimPrefix(origin, "https://")
	c, err := tls.Dial("tcp", host, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		return nil, nil, err
	}
	b.request("GET", origin+"/socket", "", "Connection", "Upgrade", "Upgrade", "websocket", "Origin", from,
		"Sec-WebSocket-Version", "13", "Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==").Write(c)
	rd := bufio.NewReader(c)
	resp, err := http.ReadResponse(rd, nil)
	if err == nil && resp.StatusCode != 101 {
		c.Close()
		err = errors.New(resp.Status)
	}
	return c, rd, err
}

// TestAppAccessEnds checks that what is already open ends, too.
func TestAppAccessEnds(t *testing.T) {
	for _, how := range []string{"sign out", "disable", "stop", "server"} {
		t.Run(how, func(t *testing.T) {
			w := newWorld(t, withPorts(1)).up()
			admin := w.token
			w.must("PUT", "/templates/web", webApp(api.Template{}), 200, nil)
			w.become("ann", "default")
			r := w.launch(api.Launch{Template: "web"})
			w.appReady(r.ID)
			w.token = admin
			b := w.signIn("ann")
			origin, _ := b.open(r.ID, true)
			c, rd, err := b.socket(origin, origin)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			slow, err := b.hc.Do(b.request("GET", origin+"/slow", ""))
			if err != nil {
				t.Fatal(err)
			}
			defer slow.Body.Close()
			stream := bufio.NewReader(slow.Body)
			if line, err := stream.ReadString('\n'); line != "first\n" { // Arrives before the answer is complete.
				t.Fatal(line, err)
			}
			switch how {
			case "sign out":
				b.do("POST", "https://"+w.addr+"/api/v1/sign-out", "")
			case "disable":
				w.must("PATCH", "/users/ann", map[string]any{"disabled": true}, 200, nil)
			case "stop":
				w.must("POST", "/runs/"+r.ID+"/stop", nil, 202, nil)
			case "server":
				began := time.Now()
				w.stopServer()
				if took := time.Since(began); took > 2*time.Second {
					t.Errorf("stopping took %s", took)
				}
			}
			c.SetReadDeadline(time.Now().Add(10 * time.Second))
			if _, _, err := readFrame(rd); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Error("the WebSocket is still open: ", err)
			}
			if _, err := stream.ReadString('\n'); err == nil {
				t.Error("the stream is still open")
			}
			if how == "sign out" || how == "disable" {
				b.want(403, "Open this app", "GET", origin+"/", "")
				if !w.rt.running(r.ID) {
					t.Error("the app should go on")
				}
			}
		})
	}
}

func TestAppSurvivesInterruptions(t *testing.T) {
	w := newWorld(t, withPorts(2)).up()
	w.must("PUT", "/templates/web", webApp(api.Template{}), 200, nil)
	r := w.launch(api.Launch{Template: "web"})
	w.appReady(r.ID)
	b := w.signIn("admin")
	origin, _ := b.open(r.ID, true)
	works := func(what string) {
		t.Helper()
		w.eventually(what, func() bool {
			resp, body := b.do("GET", origin+"/", "")
			return resp.StatusCode == 200 && body == "home"
		})
	}
	w.wire.cut(true)
	w.eventually("the server to notice", func() bool { return w.get(r.ID).State == api.Unreachable })
	b.want(503, "not connected", "GET", origin+"/", "")
	w.wire.cut(false)
	works("the app to be back after a cut")
	w.stopAgent()
	w.startAgent()
	works("the app to be back after its agent restarted")
	if w.get(r.ID).App.ReadyAt == nil || w.rt.count(r.ID) != 1 {
		t.Fatal("started again")
	}
}

func TestAppDomain(t *testing.T) {
	w := newWorld(t, func(w *world) { w.opts.AppDomain = "apps.test" }).up()
	admin := w.token
	w.must("PUT", "/templates/web", webApp(api.Template{}), 200, nil)
	w.become("ann", "default")
	r := w.launch(api.Launch{Template: "web"})
	w.appReady(r.ID)
	w.token = admin
	w.must("POST", "/users", api.NewUser{Name: "bob", Role: api.Member}, 201, nil)
	ann, bob := w.signIn("ann"), w.signIn("bob")
	origin, ticket := ann.open(r.ID, false)
	if origin != "https://"+r.ID+".apps.test" {
		t.Fatal(origin)
	}
	ann.want(403, "already been used", "GET", ticket, "", "Sec-Fetch-Site", "cross-site") // Such as from a mail.
	ann.want(303, "", "GET", ticket, "", "Sec-Fetch-Site", "same-site")
	ann.want(200, "home", "GET", origin+"/", "")
	ann.want(200, "", "GET", origin+"/echo", "", "Service-Worker", "script")
	bob.want(403, "Open this app", "GET", origin+"/", "")
	if _, got := bob.do("GET", origin+"/", ""); strings.Contains(got, "<a ") { // It would lead nowhere.
		t.Error(got)
	}
	bob.want(403, "already been used", "GET", ticket, "")
	ann.want(404, "no app here", "GET", "https://nothing.apps.test/", "")
	ann.want(200, "ok", "GET", "https://portal.test/healthz", "")
	c, err := w.srv.serverCert()
	if err != nil || c.Leaf.VerifyHostname(r.ID+".apps.test") != nil {
		t.Fatal(err, c.Leaf.DNSNames)
	}
}

func TestPortalAddress(t *testing.T) {
	for _, x := range []struct {
		g          *gateway
		host, want string
	}{
		{&gateway{portal: 8443}, "fab.example.org:8500", "https://fab.example.org:8443/#/apps"},
		{&gateway{portal: 443}, "fab.example.org:8500", "https://fab.example.org/#/apps"},
		{&gateway{portal: 8443}, "[fd00::1]:8500", "https://[fd00::1]:8443/#/apps"},
		{&gateway{portal: 443}, "[fd00::1]:8500", "https://[fd00::1]/#/apps"},
		{&gateway{portal: 8443, domain: "apps.example.org"}, "x.apps.example.org:8443", ""},
	} {
		if got := x.g.apps(&http.Request{Host: x.host}); got != x.want {
			t.Errorf("%s: %q", x.host, got)
		}
	}
}

func TestAppAddresses(t *testing.T) {
	w := newWorld(t, withPorts(2)).up()
	w.must("PUT", "/templates/web", webApp(api.Template{CPUs: 0.5, Memory: 1 << 28}), 200, nil)
	b := w.signIn("admin")
	start := func() (string, string) {
		r := w.launch(api.Launch{Template: "web"})
		w.appReady(r.ID)
		origin, _ := b.open(r.ID, true)
		return r.ID, origin
	}
	one, at1 := start()
	_, at2 := start()
	if at1 == at2 {
		t.Fatal("two apps at one address")
	}
	if again, _ := b.open(one, true); again != at1 {
		t.Fatal("the address changed")
	}
	third := w.launch(api.Launch{Template: "web"})
	w.appReady(third.ID)
	if resp, _ := b.do("GET", "https://"+w.addr+"/open/"+third.ID, ""); resp.Header.Get("Location") != "/#/runs/"+third.ID {
		t.Fatal(resp.Header)
	}
	w.must("POST", "/runs/"+one+"/stop", nil, 202, nil)
	w.until(one, api.Cancelled)
	if at, _ := b.open(third.ID, true); at != at1 {
		t.Fatal(at, at1)
	}
	b.want(200, "home", "GET", at1+"/", "")

	w.stopServer()
	w.appPorts = 0
	w.startServer()
	w.ready("node-1")
	w.must("POST", "/projects/default/apps", map[string]any{"template": "web"}, 503, nil)
}

func TestIdle(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	w.must("PUT", "/templates/web", webApp(api.Template{IdleAfter: api.Duration(time.Hour), Background: []string{"/files/layout"}}), 200, nil)
	r := w.launch(api.Launch{Template: "web"})
	w.appReady(r.ID)
	b := w.signIn("admin")
	origin, _ := b.open(r.ID, true)
	c, rd, err := b.socket(origin, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	used := func(ago time.Duration) {
		w.srv.used.mu.Lock()
		defer w.srv.used.mu.Unlock()
		w.srv.used.last[r.ID] = time.Now().Add(-ago)
	}
	warned := func() bool { return w.get(r.ID).App.StopsAt != nil }
	used(45 * time.Minute)
	if warned() {
		t.Fatal("warned too early")
	}
	// What counts as use, and what does not.
	for what, x := range map[string]struct {
		do     func()
		counts bool
	}{
		"polling": {func() {
			b.want(200, "home", "GET", origin+"/", "", "Sec-Fetch-Mode", "cors", "Sec-Fetch-Site", "same-origin")
		}, false},
		"a ping":      {func() { c.Write(frame(9, "")); readFrame(rd) }, false},
		"a message":   {func() { c.Write(frame(1, "x")); readFrame(rd) }, true},
		"a page":      {func() { b.want(200, "home", "GET", origin+"/", "", "Sec-Fetch-Mode", "navigate") }, true},
		"saving":      {func() { b.want(200, "", "PUT", origin+"/files/a", "x") }, true},
		"its layout":  {func() { b.want(200, "", "PUT", origin+"/files/layout", "x") }, false},
		"a neighbor":  {func() { b.want(200, "", "PUT", origin+"/files/layouts", "x") }, true},
		"opening it":  {func() { b.open(r.ID, true) }, true},
		"asking":      {func() { w.must("POST", "/runs/"+r.ID+"/extend", nil, 200, nil) }, true},
		"only a look": {func() { w.get(r.ID) }, false},
	} {
		used(55 * time.Minute)
		if !warned() {
			t.Fatal("no warning")
		}
		if x.do(); warned() == x.counts {
			t.Errorf("%s: counts as use: %v", what, !x.counts)
		}
	}

	// A locked app is not stopped, neither by the clock nor by a person.
	w.must("POST", "/runs/"+r.ID+"/lock", nil, 200, nil)
	used(2 * time.Hour)
	if got := w.get(r.ID); got.LockedBy != "admin" || got.App.StopsAt != nil {
		t.Fatalf("%+v", got)
	}
	time.Sleep(1200 * time.Millisecond) // One round of the clock.
	w.must("POST", "/runs/"+r.ID+"/stop", nil, 409, nil)
	w.must("POST", "/runs/"+r.ID+"/unlock", nil, 200, nil)
	if warned() {
		t.Fatal("unlocking should start the clock again")
	}

	used(2 * time.Hour)
	if got := w.until(r.ID, api.Cancelled); got.Reason != "nobody used it for 1h" {
		t.Fatalf("%q", got.Reason)
	}
	w.must("POST", "/runs/"+r.ID+"/extend", nil, 409, nil)
	w.must("POST", "/runs/"+r.ID+"/lock", nil, 409, nil)
}

// TestBusyAppIsNotIdle uses short real times, because the agent measures.
func TestBusyAppIsNotIdle(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	w.must("PUT", "/templates/web", webApp(api.Template{CPUs: 0.5, IdleAfter: api.Duration(7 * time.Second)}), 200, nil)
	idle, busy := w.launch(api.Launch{Template: "web"}), w.launch(api.Launch{Template: "web"})
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			w.rt.mu.Lock()
			w.rt.cpu[busy.ID] += 50 * time.Millisecond // Half a CPU.
			w.rt.cpu[idle.ID] += time.Millisecond
			w.rt.mu.Unlock()
			select {
			case <-time.After(100 * time.Millisecond):
			case <-done:
				return
			}
		}
	}()
	w.until(idle.ID, api.Cancelled)
	if got := w.get(busy.ID); got.State != api.Running {
		t.Fatalf("%+v", got)
	}
}

func TestSocketFollowsFrames(t *testing.T) {
	long := string(frame(2, ""))[:1] + "\xfe\x01\x00abcd" + strings.Repeat("\x01", 256)
	huge := "\x82\xff\x00\x00\x00\x00\x00\x01\x00\x00abcd" + strings.Repeat("\x81", 65536)
	for _, x := range []struct {
		data string
		want int
	}{
		{string(frame(1, "hello")) + string(frame(9, "ping")) + string(frame(2, "")), 2},
		{long + string(frame(10, "")) + string(frame(1, "x")), 2},
		{huge + string(frame(8, "")), 1},
	} {
		for _, step := range []int{1, 2, 3, 7, 1000, 1 << 20} {
			n := 0
			s := &socket{used: func() { n++ }}
			for part := range slices.Chunk([]byte(x.data), step) {
				s.follow(part)
			}
			if n != x.want {
				t.Fatalf("steps of %d: %d messages, want %d", step, n, x.want)
			}
		}
	}
}

func TestTemplates(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	var ts []api.Template
	w.must("GET", "/templates", nil, 200, &ts)
	if len(ts) != 2 || ts[0].Name != "jupyterlab" || ts[0].Version != 1 || ts[0].CreatedBy != "" || ts[0].GPUs != 0 {
		t.Fatalf("%+v", ts)
	}
	if p := ts[0].Env["PYTHONUSERBASE"]; !strings.HasPrefix(p, ts[0].Workspace+"/") { // Packages are to be there next time.
		t.Fatalf("%+v", ts[0])
	}
	if ts[1].Name != "jupyterlab-gpu" || ts[1].GPUs != 1 || ts[1].GPUMemory != 8<<30 || ts[1].Port != ts[0].Port {
		t.Fatalf("%+v", ts)
	}
	var x api.Template
	w.must("PUT", "/templates/web", webApp(api.Template{}), 200, &x)
	if x.Title != "web" || x.Open != "/" || x.CPUs != 1 || x.Version != 1 || x.CreatedBy != "admin" {
		t.Fatalf("%+v", x)
	}
	w.must("PUT", "/templates/web", webApp(api.Template{}), 200, &x)
	if x.Version != 1 {
		t.Fatal("saving the same made a new version")
	}
	r := w.launch(api.Launch{Template: "web", Name: "mine", CPUs: 0.5})
	w.must("PUT", "/templates/web", webApp(api.Template{Title: "Web 2"}), 200, &x)
	if got := w.get(r.ID); x.Version != 2 || got.Spec.App.Version != 1 || got.Spec.Name != "mine" || got.Spec.CPUs != 0.5 {
		t.Fatalf("%+v %+v", x, got.Spec)
	}
	for field, bad := range map[string]api.Template{
		"port": {Image: "img"}, "image": {Port: 1}, "open": {Image: "img", Port: 1, Open: "https://elsewhere.example/"},
		"ready": {Image: "img", Port: 1, Ready: "//elsewhere.example"}, "workspace": {Image: "img", Port: 1, Workspace: "/proc"},
		"idle_after": {Image: "img", Port: 1, IdleAfter: 1}, "name": {Name: "other"}, "background": {Image: "img", Port: 1, Background: []string{"/"}},
	} {
		status, b := w.call("PUT", "/templates/bad", bad)
		if !strings.Contains(string(b), `"field":"`+field+`"`) || status != 400 {
			t.Errorf("%s: %d %s", field, status, b)
		}
	}
	for body, field := range map[string]string{
		`{"template":"nothing"}`: "template", `{"template":"web","workspace":"main"}`: "workspace", `{"template":"web","disk":"lots"}`: "disk",
		`{"template":"web","idle_after":"soon"}`: "idle_after", `{"template":"jupyterlab","workspace":"unknown"}`: "workspace",
	} {
		status, b := w.call("POST", "/projects/default/apps", body)
		if !strings.Contains(string(b), `"field":"`+field+`"`) || status != 400 {
			t.Errorf("%s: %d %s", body, status, b)
		}
	}
	w.must("POST", "/projects/default/runs", map[string]any{"image": "img", "app": map[string]any{"port": 80}}, 400, nil)
	w.must("DELETE", "/templates/web", nil, 204, nil)
	w.must("DELETE", "/templates/web", nil, 404, nil)
	w.must("POST", "/projects/default/apps", map[string]any{"template": "web"}, 400, nil)
	w.must("GET", "/templates/web", nil, 200, &ts)
	if len(ts) != 2 || ts[0].Version != 2 {
		t.Fatalf("%+v", ts)
	}

	// A new release brings new built-in templates, but does not undo changes.
	next := builtIn[0]
	next.Title = "Newer"
	release := []api.Template{next}
	upgrade := func(want string) {
		t.Helper()
		if err := w.srv.store.addBuiltIn(release); err != nil {
			t.Fatal(err)
		}
		if x, _, err := w.srv.store.template("jupyterlab", 0); err != nil || x.Title != want {
			t.Fatal(x.Title, err)
		}
	}
	upgrade("Newer")
	next.Title = "Ours"
	w.must("PUT", "/templates/jupyterlab", next, 200, nil)
	upgrade("Ours")

	w.become("ann", "default")
	w.must("GET", "/templates", nil, 200, nil)
	w.must("PUT", "/templates/mine", webApp(api.Template{}), 403, nil)
	w.must("DELETE", "/templates/jupyterlab", nil, 403, nil)
}

func TestWorkspaces(t *testing.T) {
	w := newWorld(t).up()
	second := w.add("node-2")
	files := func(ws string, steps ...string) api.RunSpec {
		s := script(steps...)
		s.Workspace = ws
		return s
	}
	list := func() map[string]api.Workspace {
		t.Helper()
		var ws []api.Workspace
		w.must("GET", "/workspaces", nil, 200, &ws)
		out := map[string]api.Workspace{}
		for _, x := range ws {
			out[x.Name] = x
		}
		return out
	}
	w.must("POST", "/projects/default/runs", map[string]any{"image": "img", "workspace": "data"}, 400, nil) // Not made yet.
	w.must("POST", "/workspaces", api.NewWorkspace{Name: "data"}, 201, nil)
	w.must("POST", "/workspaces", api.NewWorkspace{Name: "data"}, 409, nil)
	w.must("POST", "/workspaces", api.NewWorkspace{Name: "none"}, 400, nil)

	// A new workspace goes to the emptier node, and stays there.
	filler := w.submit(script("wait:filler"))
	home, other := w.machine, second
	if w.until(filler.ID, api.Running).Node == "node-1" {
		home, other = second, w.machine
	}
	first := w.submit(files("data", "wait:first"))
	if got := w.until(first.ID, api.Running); got.Node != home.name {
		t.Fatalf("on %s", got.Node)
	}
	w.machine.rt.release("filler")
	second.rt.release("filler")
	w.until(filler.ID, api.Succeeded)
	next := w.submit(files("data", "say:x")) // Now the other node would be the fuller one.
	if got := w.until(next.ID, api.Succeeded); got.Node != home.name {
		t.Fatalf("on %s", got.Node)
	}
	if x := list()["data"]; !slices.Equal(x.Nodes, []string{home.name}) || !slices.Equal(x.Runs, []string{first.ID}) || x.LastUsed == nil {
		t.Fatalf("%+v", x)
	}
	if n := w.nodeNamed(home.name); n.Workspaces != 1 || n.Reserved.Disk != 5<<30 {
		t.Fatalf("%+v", n)
	}
	cfg, made := home.rt.config(first.ID)
	if len(cfg.Mounts) != 1 || cfg.Mounts[0].Type != "volume" || cfg.Mounts[0].Target != "/workspace" ||
		!slices.Contains(cfg.Env, "CFAB_WORKSPACE=/workspace") || made[1].Path != "/workspace" || made[1].Mode != 0o777 {
		t.Fatalf("%+v %+v", cfg, made)
	}

	// While its node is away, a run waits for it and says so.
	home.wire.cut(true)
	w.nodeState(home.name, api.NodeOffline)
	waits := w.submit(files("data", "say:x"))
	want := "waiting for " + home.name + ", which has the workspace data: not connected"
	w.eventually(want, func() bool { return w.get(waits.ID).Reason == want })
	for _, n := range w.get(waits.ID).Waiting.Nodes {
		if n.Node == other.name && n.Why != "does not have the workspace data" {
			t.Fatalf("%+v", n)
		}
	}
	home.wire.cut(false)
	w.until(waits.ID, api.Succeeded)
	big := files("data")
	big.CPUs = 64
	big.Image = "img"
	if status, b := w.call("POST", "/projects/default/runs", big); status != 400 || !strings.Contains(string(b), "which has the workspace data") {
		t.Fatal(status, string(b))
	}

	// It cannot be deleted while in use. Afterwards its files go, too.
	w.must("DELETE", "/workspaces/data", nil, 409, nil)
	home.rt.release("first")
	w.until(first.ID, api.Succeeded)
	w.must("DELETE", "/workspaces/data", nil, 204, nil)
	w.must("DELETE", "/workspaces/data", nil, 404, nil)
	w.eventually("the files to be deleted", func() bool { return home.rt.volumeCount() == 0 })

	// "main" makes itself. Others have their own.
	w.until(w.submit(files("main", "say:x")).ID, api.Succeeded)
	admin, node := w.token, list()["main"].Nodes[0]
	w.become("ann", "default")
	if len(list()) != 0 {
		t.Fatal(list())
	}
	w.until(w.submit(files("main", "say:x")).ID, api.Succeeded)
	w.token = admin
	status, b := w.call("DELETE", "/nodes/"+node, nil)
	if status != 409 || !strings.Contains(string(b), "workspaces") {
		t.Fatal(status, string(b))
	}
	w.must("DELETE", "/nodes/"+node+"?force=1", nil, 204, nil)
	if x, ok := list()["main"]; ok {
		t.Fatalf("%+v", x)
	}
	w.until(w.submit(files("main", "say:x")).ID, api.Succeeded) // A new one, elsewhere.
}

func TestSharedStorage(t *testing.T) {
	w := newWorld(t)
	dir := filepath.Join(w.dir, "lab")
	if err := os.MkdirAll(dir+"/admin", 0o755); err != nil {
		t.Fatal(err)
	}
	w.join()
	w.offer(agent.Offer{Shares: map[string]string{"lab": dir + "/{user}", "gone": "/does/not/exist"}})
	w.startAgent()
	w.ready("node-1")
	w.add("node-2")
	if got := w.nodeNamed("node-1").Info.Offer.Shares; !slices.Equal(got, []string{"lab"}) {
		t.Fatalf("%q", got)
	}
	spec := script("say:x")
	spec.Image, spec.Workspace = "img", "shared/lab"
	w.must("POST", "/projects/default/runs", spec, 400, nil) // Whose files would it write?
	var ws []api.Workspace
	w.must("GET", "/workspaces", nil, 200, &ws)
	if len(ws) != 1 || ws[0].Name != "shared/lab" || !ws[0].Shared || ws[0].Note == "" || !slices.Equal(ws[0].Nodes, []string{"node-1"}) {
		t.Fatalf("%+v", ws)
	}
	who := api.Identity{UID: 5001, GID: 5000, Groups: []int{7000}}
	w.must("PATCH", "/users/admin", map[string]any{"identity": map[string]any{"uid": 5001}}, 400, nil)
	w.must("PATCH", "/users/admin", map[string]any{"identity": who}, 200, nil)
	spec.Command = []string{"wait:done"}
	r := w.submit(spec)
	if got := w.until(r.ID, api.Running); got.Node != "node-1" {
		t.Fatal(got.Node)
	}
	cfg, made := w.rt.config(r.ID)
	if cfg.User != "5001:5000" || !slices.Equal(cfg.Groups, []string{"7000"}) || cfg.Mounts[0].Type != "bind" || cfg.Mounts[0].Source != dir+"/admin" ||
		!slices.Contains(cfg.Env, "HOME=/cfab-home") {
		t.Fatalf("%+v", cfg)
	}
	if home := made[1]; home.Path != "/cfab-home" || home.UID != 5001 || home.GID != 5000 || home.Mode != 0o700 {
		t.Fatalf("%+v", made)
	}
	w.rt.release("done")
	w.until(r.ID, api.Succeeded)

	// Nobody can lead the agent, which works as root, into the storage.
	bad := spec
	bad.Outputs = "/cfab-home/a/b"
	w.must("POST", "/projects/default/runs", bad, 400, nil)
	bad.Outputs = "/tmp/a/b"
	w.must("POST", "/projects/default/runs", bad, 400, nil)
	bad.Outputs, bad.WorkspacePath = "", "/cfab-home"
	w.must("POST", "/projects/default/runs", bad, 400, nil)
	bad.WorkspacePath = "/srv/a"
	w.must("POST", "/projects/default/runs", bad, 400, nil)
	bad.WorkspacePath, bad.Image, bad.Command = "", "linked", []string{"say:x"}
	if got := w.until(w.submit(bad).ID, api.Failed); !strings.Contains(got.Reason, "has a link at /workspace") {
		t.Fatal(got.Reason)
	}
	if err := os.Chmod(dir, 0o777); err != nil { // Anybody could put a link there.
		t.Fatal(err)
	}
	if got := w.until(w.submit(spec).ID, api.Failed); !strings.Contains(got.Reason, "must belong to root") {
		t.Fatal(got.Reason)
	}

	spec.Workspace = "shared/other"
	if status, b := w.call("POST", "/projects/default/runs", spec); status != 400 || !strings.Contains(string(b), "has the shared storage other") {
		t.Fatal(status, string(b))
	}
	w.must("PATCH", "/users/admin", map[string]any{"identity": map[string]any{"uid": 0}}, 200, nil)
	spec.Workspace = "shared/lab"
	w.must("POST", "/projects/default/runs", spec, 400, nil)

	// A runtime that shifts user IDs would write files as the wrong user.
	w.stopAgent()
	w.rt.mapped = true
	w.startAgent()
	w.eventually("the share to go", func() bool { return w.nodeNamed("node-1").Info.Offer.Shares == nil })
}

// What stays in workspaces counts towards the disk space on offer.
func TestIdleWorkspaces(t *testing.T) {
	w := newWorld(t)
	w.join()
	w.offer(agent.Offer{Disk: 8 << 30})
	w.rt.MakeVolume(t.Context(), "cfab-ws-other", map[string]string{"cfab.node": "another"}) // Not ours.
	w.rt.grow("cfab-ws-other", 100<<30)
	w.startAgent()
	w.ready("node-1")
	size := func() (n api.Bytes) {
		var ws []api.Workspace
		w.must("GET", "/workspaces", nil, 200, &ws)
		for _, x := range ws {
			n += x.Size
		}
		if n != w.nodeNamed("node-1").WorkspaceDisk {
			return -1 // Not at the same moment.
		}
		return n
	}

	spec := script("wait:one")
	spec.Image, spec.Disk, spec.Workspace = "img", 6<<30, "main"
	r := w.submit(spec)
	w.until(r.ID, api.Running)
	cfg, _ := w.rt.config(r.ID)
	volume := cfg.Mounts[0].Source
	if got := w.nodeNamed("node-1").Reserved.Disk; got != 6<<30 {
		t.Fatal(got.Human())
	}
	w.rt.grow(volume, 5<<30-7)
	large := script("say:x")
	large.Image, large.Disk = "img", 4<<30
	waits := w.submit(large)

	// Until it has been measured, a workspace counts as large as it can be.
	done := w.rt.slowly()
	w.rt.release("one")
	w.until(r.ID, api.Succeeded)
	if got := w.nodeNamed("node-1"); got.Reserved.Disk != 6<<30 || got.ActiveRuns != 0 {
		t.Fatalf("%+v", got)
	}
	done()
	w.eventually("its size", func() bool { return size() == 5<<30 })
	w.eventually("a reason", func() bool {
		return strings.Contains(w.get(waits.ID).Reason, "node-1, where workspaces take up 5 GiB of the 8 GiB of disk that it offers, and this needs 4 GiB more")
	})
	var pool api.Pool
	if w.must("GET", "/pool", nil, 200, &pool); pool.Offered.Disk != 8<<30 || pool.Free.Disk != 3<<30 {
		t.Fatalf("%+v", pool)
	}

	// A new agent knows it at once, or the run that waits would start now.
	w.stopAgent()
	done = w.rt.slowly()
	w.startAgent()
	w.ready("node-1")
	if got := w.nodeNamed("node-1").WorkspaceDisk; got != 5<<30 {
		t.Fatal(got.Human())
	}
	done()

	// A run in it needs only what it may add.
	spec.Command, spec.Disk = []string{"say:x"}, 8<<30
	w.until(w.submit(spec).ID, api.Succeeded)
	w.eventually("its size", func() bool { return size() == 5<<30 })
	if got := w.get(waits.ID); got.State != api.Queued {
		t.Fatalf("%+v", got)
	}
	w.must("DELETE", "/workspaces/main", nil, 204, nil)
	w.until(waits.ID, api.Succeeded)
	if got := w.nodeNamed("node-1"); got.Reserved.Disk != 0 || got.WorkspaceDisk != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestDiskLimit(t *testing.T) {
	w := newWorld(t)
	w.join()
	w.offer(agent.Offer{Disk: 8 << 30})
	w.startAgent()
	w.ready("node-1")
	spec := script("wait:never")
	spec.Disk, spec.Workspace = 1<<30, "main"
	r := w.submit(spec)
	w.until(r.ID, api.Running)
	if n := w.nodeNamed("node-1"); n.Reserved.Disk != 1<<30 || n.Info.Offer.Disk != 8<<30 {
		t.Fatalf("%+v", n)
	}
	large := script("say:x")
	large.Disk = 7<<30 + 1<<20
	waits := w.submit(large)
	if got := w.get(waits.ID).Reason; !strings.Contains(got, "of disk") {
		t.Fatal(got)
	}
	large.Image, large.Disk = "img", 9<<30
	if status, b := w.call("POST", "/projects/default/runs", large); status != 400 || !strings.Contains(string(b), "9 GiB of disk") {
		t.Fatal(status, string(b))
	}
	w.rt.mu.Lock()
	w.rt.disk[r.ID] = 3 << 30
	w.rt.mu.Unlock()
	if got := w.until(r.ID, api.Failed); got.Reason != "used 3 GiB of disk space (limit 1 GiB)" {
		t.Fatalf("%q", got.Reason)
	}
	w.until(waits.ID, api.Succeeded)
}
