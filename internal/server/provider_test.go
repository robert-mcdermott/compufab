package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"compufab/internal/api"
	"compufab/internal/oidc/oidctest"
)

func withProvider(t *testing.T, entra bool, change ...func(*SignInProvider)) (*oidctest.StandIn, func(*world)) {
	x := oidctest.New(t, entra)
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte(oidctest.Secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &SignInProvider{Issuer: x.Issuer, Client: oidctest.Client, SecretFile: file, Name: "Lab ID", HTTP: x.HTTP}
	for _, c := range change {
		c(p)
	}
	return x, func(w *world) { w.opts.SignIn = p }
}

// as makes the stand-in sign someone else in.
func as(x *oidctest.StandIn, sub, label string) {
	x.Set(func(s *oidctest.Settings) { s.Who = map[string]any{"sub": sub, "preferred_username": label} })
}

func (b *tab) api(method, path, body string, header ...string) (int, string) {
	b.w.t.Helper()
	resp, got := b.do(method, "https://"+b.w.portalHost()+"/api/v1"+path, body, header...)
	return resp.StatusCode, got
}

// away asks the portal where to go, and signs in there. It returns the address
// that the provider sends the browser back to.
func (b *tab) away(x *oidctest.StandIn, path, body string) string {
	b.w.t.Helper()
	status, got := b.api("POST", path, body)
	var to api.SignInAddress
	if err := json.Unmarshal([]byte(got), &to); err != nil || status != 200 {
		b.w.t.Fatal(status, got)
	}
	back, err := x.Visit(to.Address)
	if err != nil {
		b.w.t.Fatal(err)
	}
	return back.String()
}

// back follows it. Like real browsers, it does not bring the session's cookie
// from another site. It returns the page that the portal shows then.
func (b *tab) back(address string) string {
	b.w.t.Helper()
	host := b.cookies[hostOnly(b.w.portalHost())]
	session, had := host[cookieName]
	delete(host, cookieName)
	resp, body := b.do("GET", address, "", "Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate")
	if _, has := host[cookieName]; had && !has {
		host[cookieName] = session
	}
	if resp.StatusCode != 303 || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		b.w.t.Fatal(resp.StatusCode, resp.Header, body)
	}
	return resp.Header.Get("Location")
}

func (b *tab) whoami() string {
	b.w.t.Helper()
	status, got := b.api("GET", "/whoami", "")
	var me api.Me
	if status != 200 || json.Unmarshal([]byte(got), &me) != nil {
		return ""
	}
	return me.Name
}

func (b *tab) connect(x *oidctest.StandIn) (int, string) {
	b.w.t.Helper()
	if to := b.back(b.away(x, "/me/connection", "")); to != "/#/account?connect=1" {
		b.w.t.Fatal(to)
	}
	return b.api("PUT", "/me/connection", "")
}

const elsewhere = "/sign-in/elsewhere"

func unknownTo(page string) string {
	return "/#" + url.Values{"problem": {"unknown"}, "to": {page}}.Encode()
}

func TestSignInElsewhere(t *testing.T) {
	for _, entra := range []bool{false, true} {
		t.Run(map[bool]string{false: "standard", true: "entra"}[entra], func(t *testing.T) {
			x, with := withProvider(t, entra)
			w := newWorld(t, with)
			for _, name := range []string{"ann", "bob"} {
				w.must("POST", "/users", api.NewUser{Name: name, Role: api.Member}, 201, nil)
			}
			new := w.tab()
			if status, got := new.api("GET", "/sign-in", ""); status != 200 || !strings.Contains(got, `"provider":"Lab ID"`) {
				t.Fatal(status, got)
			}

			// The provider knows her, but that alone gives nobody an account, even
			// with a name that fits one.
			as(x, "sub-ann", "ann")
			if to := new.back(new.away(x, elsewhere, `{"to":"#/apps"}`)); to != unknownTo("#/apps") || new.whoami() != "" {
				t.Fatal(to, new.whoami())
			}

			ann, bob := w.signIn("ann"), w.signIn("bob")
			status, got := ann.connect(x)
			if status != 200 || !strings.Contains(got, `"connected":"ann"`) {
				t.Fatal(status, got)
			}
			if to := new.back(new.away(x, elsewhere, `{"to":"#/runs/abc?x=1"}`)); to != "/#/runs/abc?x=1" || new.whoami() != "ann" {
				t.Fatal(to, new.whoami())
			}
			if status, got := bob.connect(x); status != 409 || !strings.Contains(got, "already connected with another account") {
				t.Fatal(status, got)
			}

			// People may be called something else later. That changes nothing.
			as(x, "sub-ann", "ann.smith@example.org")
			if new = w.tab(); new.back(new.away(x, elsewhere, `{}`)) != "/#/" || new.whoami() != "ann" {
				t.Fatal(new.whoami())
			}
			if _, got := new.api("GET", "/whoami", ""); !strings.Contains(got, `"connected":"ann.smith@example.org"`) {
				t.Fatal(got)
			}
			as(x, "sub-other", "ann.smith@example.org")
			if to := w.tab().back(w.tab().away(x, elsewhere, `{}`)); !strings.Contains(to, "problem=expired") { // Another browser.
				t.Fatal(to)
			}
			if new = w.tab(); new.back(new.away(x, elsewhere, `{}`)) != unknownTo("#/") {
				t.Fatal(new.whoami())
			}

			// Connecting once more replaces the old connection.
			if status, got := ann.connect(x); status != 200 {
				t.Fatal(status, got)
			}
			if new.back(new.away(x, elsewhere, `{}`)); new.whoami() != "ann" {
				t.Fatal(new.whoami())
			}
			as(x, "sub-ann", "ann")
			if new = w.tab(); new.back(new.away(x, elsewhere, `{}`)) != unknownTo("#/") {
				t.Fatal(new.whoami())
			}
			if status, got := bob.connect(x); status != 200 { // It is free again.
				t.Fatal(status, got)
			}

			yes := true
			w.must("PATCH", "/users/bob", api.UserChange{Disabled: &yes}, 200, nil)
			if to := new.back(new.away(x, elsewhere, `{}`)); !strings.Contains(to, "problem=disabled") || new.whoami() != "" {
				t.Fatal(to)
			}

			// It outlives a restart.
			as(x, "sub-other", "ann")
			w.stopServer()
			w.startServer()
			if new = w.tab(); new.back(new.away(x, elsewhere, `{}`)) != "/#/" || new.whoami() != "ann" {
				t.Fatal(new.whoami())
			}
			if status, got := new.api("DELETE", "/me/connection", ""); status != 204 {
				t.Fatal(status, got)
			}
			if status, _ := new.api("DELETE", "/me/connection", ""); status != 404 {
				t.Fatal(status)
			}
			if new = w.tab(); new.back(new.away(x, elsewhere, `{}`)) != unknownTo("#/") {
				t.Fatal(new.whoami())
			}

			var log []api.AuditEntry
			w.must("GET", "/audit", nil, 200, &log)
			seen := map[string]bool{}
			for _, e := range log {
				seen[strings.Join([]string{e.User, e.Action, e.Detail}, "|")] = true
			}
			for _, want := range []string{"ann|account.connect|with ann at Lab ID", "ann|sign-in|with Lab ID", "ann|account.disconnect|",
				"ann|sign-in.failed|through Lab ID, not connected with an account", "ann|sign-in.failed|through Lab ID, disabled"} {
				if !seen[want] {
					t.Errorf("not in the audit log: %s", want)
				}
			}
		})
	}
}

// What someone could try, and what can go wrong.
func TestSignInElsewhereRefused(t *testing.T) {
	x, with := withProvider(t, false)
	w := newWorld(t, with)
	w.must("POST", "/users", api.NewUser{Name: "ann", Role: api.Member}, 201, nil)
	w.must("POST", "/users", api.NewUser{Name: "eve", Role: api.Member}, 201, nil)
	ann, eve := w.signIn("ann"), w.signIn("eve")
	host := hostOnly(w.addr)

	b := w.tab()
	resp, _ := b.do("POST", "https://"+w.addr+"/api/v1"+elsewhere, `{}`)
	if c := resp.Cookies(); len(c) != 1 || c[0].Name != attemptCookie || !c[0].Secure || !c[0].HttpOnly || c[0].SameSite != http.SameSiteLaxMode || c[0].Path != "/" || c[0].Domain != "" || !ours(c[0].Name+"=x") {
		t.Errorf("%+v", c)
	}
	if status, _ := b.api("POST", elsewhere, `{}`, "Sec-Fetch-Site", "cross-site"); status != 403 {
		t.Error("another website began to sign someone in:", status)
	}
	if status, _ := ann.api("POST", "/me/connection", "", "Sec-Fetch-Site", "same-site"); status != 403 {
		t.Error("an app began to connect an account:", status)
	}
	for _, to := range []string{"https://evil.example/", "//evil.example", "#/x\\r\\nSet-Cookie: a=b", "#code=abc", "#/" + strings.Repeat("x", 400), "/#/apps", "#/<script>"} {
		if got := b.back(b.away(x, elsewhere, `{"to":"`+to+`"}`)); got != unknownTo("#/") {
			t.Errorf("%s leads to %s", to, got)
		}
	}

	// Every attempt counts once, and only in the browser that began it.
	address := ann.away(x, "/me/connection", "")
	if to := eve.back(address); !strings.Contains(to, "problem=expired") {
		t.Error("the link of someone else:", to)
	}
	mine := ann.cookies[host][attemptCookie]
	if to := ann.back(address); to != "/#/account?connect=1" {
		t.Fatal(to)
	}
	proof := ann.cookies[host][attemptCookie]
	if to := ann.back(address); !strings.Contains(to, "problem=expired") {
		t.Error("the same link again:", to)
	}
	ann.cookies[host][attemptCookie] = mine
	if to := ann.back(address); !strings.Contains(to, "problem=failed") { // The provider takes a code only once.
		t.Error("the same link again, with its cookie:", to)
	}
	eve.cookies[host][attemptCookie] = proof
	if status, got := eve.api("PUT", "/me/connection", ""); status != 409 {
		t.Error("the proof of someone else:", status, got)
	}
	for name, v := range map[string]string{"changed": proof[:len(proof)-2] + "AA", "empty": "", "not base64": "%%%", "short": "AAAA"} {
		ann.cookies[host][attemptCookie] = v
		if status, _ := ann.api("PUT", "/me/connection", ""); status != 409 {
			t.Error("a proof that is", name, status)
		}
	}
	ann.cookies[host][attemptCookie] = proof
	if status, _ := ann.api("POST", "/sign-out", ""); status != 204 {
		t.Fatal(status)
	}
	if status, _ := ann.api("PUT", "/me/connection", ""); status != 401 {
		t.Error("connected after signing out:", status)
	}
	if status, _ := w.call("POST", "/me/connection", nil); status != 400 {
		t.Error("with a token instead of a browser:", status)
	}

	x.Set(func(s *oidctest.Settings) { s.Refuse = "access_denied" })
	if to := b.back(b.away(x, elsewhere, `{}`)); !strings.Contains(to, "problem=refused") {
		t.Error(to)
	}
	if to := eve.back(eve.away(x, "/me/connection", "")); to != "/#/account?problem=refused" {
		t.Error(to)
	}
	x.Set(func(s *oidctest.Settings) { s.Refuse, s.Secret = "", "a new one" })
	if to := b.back(b.away(x, elsewhere, `{}`)); !strings.Contains(to, "problem=failed") {
		t.Error(to)
	}
	if err := os.WriteFile(w.opts.SignIn.SecretFile, []byte("a new one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if to := b.back(b.away(x, elsewhere, `{}`)); to != unknownTo("#/") {
		t.Error("a new secret needs a restart:", to)
	}
	x.Set(func(s *oidctest.Settings) {
		s.Spoil = func(_, claims map[string]any) { claims["iss"] = "https://evil.example" }
	})
	if to := b.back(b.away(x, elsewhere, `{}`)); !strings.Contains(to, "problem=failed") || b.whoami() != "" {
		t.Error(to)
	}
}

func TestProviderAway(t *testing.T) {
	x, with := withProvider(t, false)
	x.Set(func(s *oidctest.Settings) {
		s.Broken = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "", 503) }
	})
	w := newWorld(t, with) // The server starts anyway.
	b := w.tab()
	if status, got := b.api("POST", elsewhere, `{}`); status != 502 || !strings.Contains(got, "Lab ID cannot be reached") {
		t.Fatal(status, got)
	}
	if w.signIn("admin").whoami() != "admin" {
		t.Fatal("a local account needs the provider")
	}
	x.Set(func(s *oidctest.Settings) { s.Broken = nil })
	if to := b.back(b.away(x, elsewhere, `{}`)); to != unknownTo("#/") {
		t.Fatal(to)
	}
}

func TestWithoutProvider(t *testing.T) {
	w := newWorld(t)
	b := w.signIn("admin")
	if status, got := b.api("GET", "/sign-in", ""); status != 200 || strings.Contains(got, "provider") {
		t.Fatal(status, got)
	}
	for _, x := range [][2]string{{"POST", elsewhere}, {"POST", "/me/connection"}, {"PUT", "/me/connection"}, {"DELETE", "/me/connection"}} {
		if status, got := b.api(x[0], x[1], `{}`); status != 404 {
			t.Error(x, status, got)
		}
	}
	if resp, _ := b.do("GET", "https://"+w.addr+callbackPath+"?code=x&state=y", ""); resp.StatusCode != 404 {
		t.Error(resp.StatusCode)
	}
}

func TestNewAccounts(t *testing.T) {
	x, with := withProvider(t, true, func(p *SignInProvider) { p.NewAccounts = true })
	w := newWorld(t, with)
	w.must("POST", "/users", api.NewUser{Name: "ann", Role: api.Admin}, 201, nil)
	in := func(sub, label string) *tab {
		t.Helper()
		as(x, sub, label)
		b := w.tab()
		if to := b.back(b.away(x, elsewhere, `{}`)); to != "/#/" {
			t.Fatal(to)
		}
		return b
	}
	for _, who := range [][3]string{
		{"1", "Ann@Example.org", "ann2"}, {"2", "ann@elsewhere.example", "ann3"}, {"1", "ann@example.org", "ann2"}, {"3", "admin@example.org", "admin2"},
		{"4", "jo.lee_partner.example#EXT#@lab.example", "jo.lee_partner.example-ext"}, {"5", "Zoë B", "zo-b"}, {"6", "漢字", "user"}, {"7", "@@", "user2"},
		{"8", strings.Repeat("x", 90), strings.Repeat("x", 50)},
	} {
		if got := in(who[0], who[1]).whoami(); got != who[2] {
			t.Errorf("%s is %s, want %s", who[1], got, who[2])
		}
	}
	var us []api.User
	w.must("GET", "/users", nil, 200, &us)
	for _, u := range us {
		if u.Name != "admin" && u.Name != "ann" && (u.Role != api.Member || len(u.Projects) != 0 || u.Password || u.Connected == "") {
			t.Errorf("%+v", u)
		}
	}
	if len(us) != 10 {
		t.Error(len(us))
	}
	// Another provider may call other people by the same subject.
	w.stopServer()
	y, with := withProvider(t, false)
	with(w)
	w.startServer()
	as(y, "1", "someone")
	if b := w.tab(); b.back(b.away(y, elsewhere, `{}`)) != unknownTo("#/") {
		t.Error("in as", b.whoami())
	}
	var now []api.User
	w.must("GET", "/users", nil, 200, &now)
	for _, u := range now {
		if u.Connected != "" {
			t.Errorf("%+v", u)
		}
	}
}

func TestProviderSettings(t *testing.T) {
	w := newWorld(t)
	w.stopServer()
	good := filepath.Join(w.dir, "secret")
	empty := filepath.Join(w.dir, "empty")
	os.WriteFile(good, []byte("x"), 0o600)
	os.WriteFile(empty, []byte("\n"), 0o600)
	for why, p := range map[string]SignInProvider{
		"no such file":  {Issuer: "https://x.example", Client: "x", SecretFile: good + "2"},
		"is empty":      {Issuer: "https://x.example", Client: "x", SecretFile: empty},
		"https://":      {Issuer: "http://x.example", Client: "x", SecretFile: good},
		"the client ID": {Issuer: "https://x.example", SecretFile: good},
	} {
		if _, err := Open(filepath.Join(w.dir, "server"), Options{Log: w.logger("server"), SignIn: &p}); err == nil || !strings.Contains(err.Error(), why) {
			t.Error(why, err)
		}
	}
	for issuer, name := range map[string]string{"https://login.microsoftonline.com/x/v2.0": "Microsoft", "https://login.example.org:444/x": "login.example.org"} {
		if p, err := newProvider(SignInProvider{Issuer: issuer, Client: "x", SecretFile: good}); err != nil || p.name != name {
			t.Error(p.name, err)
		}
	}
}
