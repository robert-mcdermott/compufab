package server

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"compufab/internal/api"
	"compufab/internal/tunnel"
)

// This file lets a browser use an app that runs on some node. All of it goes
// through the server and the node's tunnel.
//
// Every app needs an origin of its own, or the pages of one could act on
// another, or on the portal. So each gets its own port, or its own host name
// where the operator has set up a domain for apps.
//
// Browsers send cookies to all ports of a host, so ports alone keep apps apart
// less well than names. The gateway makes up for that: it never passes on
// CompuFab's cookies, and refuses requests that come from another origin.
//
// An app of a team has its address for as long as it exists, whichever run it
// has at the moment. All members of its project get in.

const (
	ticketLifetime = time.Minute
	enterPath      = "/.cfab/open"
	appCookie      = cookieName + "-" // Followed by the run ID, or the name of a team's app.
	sweepEvery     = 2 * time.Second
)

type gateway struct {
	s      *Server
	domain string // Apps are at RUN.domain, or if empty, each at one of the ports.
	ports  []int
	portal int // The port of the portal, once the server runs.
	proxy  *httputil.ReverseProxy

	placing sync.Mutex // Held while choosing a port.
	mu      sync.Mutex
	live    map[*visit]bool
}

// visit is a request that is being served.
type visit struct {
	site, cookie string
	began        time.Time
	end          context.CancelFunc
}

// spot is what is at an address.
type spot struct {
	key  string   // The run's ID, or the name of the team's app. The two never look alike.
	run  run      // Without an ID if there is none at the moment.
	team *teamApp // Or nil.
}

// siteOf finds what a key stands for.
func (s *Server) siteOf(key string) (spot, error) {
	if api.CheckTeamAppName(key) != nil {
		x, err := s.store.run(key)
		if err == nil && (x.Spec.App == nil || x.team != "") {
			err = errNotFound
		}
		return spot{key: key, run: x}, err
	}
	a, err := s.store.teamApp(key)
	if err != nil {
		return spot{}, err
	}
	x := spot{key: key, team: &a}
	if a.runID != "" {
		x.run, err = s.store.run(a.runID)
	}
	return x, err
}

// runs reports whether the app is there to be used, as far as is known.
func (x *spot) runs() bool {
	return x.run.State == api.Running && x.run.readyAt != nil && !x.run.stopRequested
}

func newGateway(s *Server) *gateway {
	g := &gateway{s: s, domain: strings.ToLower(strings.Trim(s.AppDomain, ".")), live: map[*visit]bool{}}
	if g.domain == "" {
		for _, l := range s.AppListeners {
			g.ports = append(g.ports, l.Addr().(*net.TCPAddr).Port)
		}
	}
	g.proxy = &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", p.In.Context().Value(assignmentKey{}).(string)
			p.Out.URL.RawQuery = p.In.URL.RawQuery
			p.Out.Host = p.In.Host
			p.SetXForwarded()
			hideCookies(p.Out.Header)
			for k := range p.Out.Header { // Some apps cannot tell an underscore from a dash.
				if strings.EqualFold(strings.ReplaceAll(k, "_", "-"), api.VisitorHeader) {
					delete(p.Out.Header, k)
				}
			}
			p.Out.Header.Set(api.VisitorHeader, p.In.Context().Value(visitorKey{}).(string))
		},
		Transport: &http.Transport{DialContext: g.dial, DisableCompression: true, MaxIdleConnsPerHost: 16, IdleConnTimeout: 30 * time.Second,
			ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10},
		FlushInterval:  -1, // Apps stream progress.
		ModifyResponse: g.clean,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				s.log.Debug("reaching an app", "run", r.URL.Host, "error", err)
			}
			g.page(w, r, http.StatusBadGateway, "The app does not answer", "It may be busy or restarting. Its page in the portal shows how it is doing.", 0)
		},
		ErrorLog: slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	return g
}

// What a request to an app carries: which assignment it is for, who sent it,
// and what to call when its user does something.
type assignmentKey struct{}
type visitorKey struct{}
type usedKey struct{}

// open reports whether there is any address for apps.
func (g *gateway) open() bool { return g.domain != "" || len(g.ports) > 0 }

func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return strings.Trim(host, "[]")
}

// origin is where the portal is, for a browser at the address of an app. It is
// empty if apps have names of their own, which do not tell the portal's.
func (g *gateway) origin(r *http.Request) string {
	if g.domain != "" || g.portal == 0 {
		return ""
	}
	return "https://" + strings.TrimSuffix(net.JoinHostPort(hostOnly(r.Host), strconv.Itoa(g.portal)), ":443")
}

// apps is the portal's page about apps, or empty.
func (g *gateway) apps(r *http.Request) string {
	if at := g.origin(r); at != "" {
		return at + "/#/apps"
	}
	return ""
}

// label returns the part of a host name before the domain for apps.
func (g *gateway) label(host string) (string, bool) {
	if g.domain == "" {
		return "", false
	}
	return strings.CutSuffix(strings.ToLower(hostOnly(host)), "."+g.domain)
}

// find returns what a request is for.
func (g *gateway) find(r *http.Request) (spot, error) {
	if label, ok := g.label(r.Host); ok {
		return g.s.siteOf(label)
	}
	at, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if g.domain != "" || !ok {
		return spot{}, errNotFound
	}
	var key string
	if err := g.s.store.db.QueryRow(`SELECT name FROM team_apps WHERE app_port = ? UNION ALL SELECT id FROM runs WHERE app_port = ? LIMIT 1`,
		at.Port, at.Port).Scan(&key); err != nil {
		return spot{}, missing(err)
	}
	return g.s.siteOf(key)
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	at, err := g.find(r)
	if err != nil && !errors.Is(err, errNotFound) {
		g.broken(w, r, err)
		return
	}
	if err != nil {
		g.page(w, r, http.StatusNotFound, "There is no app here", "Open the portal to see your apps.", 0)
		return
	}
	if r.URL.Path == enterPath {
		g.enter(w, r, at)
		return
	}
	if why := foreign(r); why != "" {
		http.Error(w, why, http.StatusForbidden)
		return
	}
	var cookie string
	if c, err := r.Cookie(appCookie + at.key); err == nil {
		cookie = c.Value
	}
	x, visitor := at.run, ""
	if visitor, err = g.s.store.appSession(at.key, cookie); err != nil {
		g.broken(w, r, err)
		return
	} else if visitor == "" {
		if portal := g.origin(r); at.team != nil && portal != "" && r.Method == "GET" && r.Header.Get("Sec-Fetch-Mode") == "navigate" {
			// Someone has followed a link or a bookmark. The portal brings them back.
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, portal+"/open/"+at.key+"?to="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		g.page(w, r, http.StatusForbidden, "Open this app from the portal", "An address alone does not give access. Sign in to the portal, then open the app from there.", 0)
		return
	}
	switch {
	case at.team != nil && at.team.stopped:
		g.page(w, r, http.StatusServiceUnavailable, "This app is stopped", "An administrator can start it again.", 0)
		return
	case at.team != nil && (x.State.Final() || x.stopRequested):
		g.page(w, r, http.StatusServiceUnavailable, "The app is starting", "This page tries again by itself.", 3)
		return
	case x.State.Final():
		g.page(w, r, http.StatusGone, "This app has ended", "Launch it again from the portal. Files in your workspace are still there.", 0)
		return
	case x.State != api.Running || x.readyAt == nil:
		g.page(w, r, http.StatusServiceUnavailable, "The app is starting", "This page tries again by itself.", 3)
		return
	case !g.s.online(x.nodeID):
		g.page(w, r, http.StatusServiceUnavailable, "The app's machine is not connected", "The app may still be running there. This page tries again by itself.", 5)
		return
	case g.domain == "" && r.Header.Get("Service-Worker") != "":
		// It would stay in the browser and act on the next app at this port.
		http.Error(w, "service workers need apps to have their own host names", http.StatusForbidden)
		return
	}
	used := func() { g.s.used.touch(x.ID) }
	if x.Spec.App.InBackground(r.URL.Path) {
		used = func() {}
	}
	if r.Method != "GET" && r.Method != "HEAD" || r.Header.Get("Sec-Fetch-Mode") == "navigate" {
		used()
	}

	ctx := context.WithValue(r.Context(), assignmentKey{}, api.AssignmentID(x.ID, x.Attempt))
	ctx, cancel := context.WithCancel(context.WithValue(context.WithValue(ctx, visitorKey{}, visitor), usedKey{}, used))
	defer cancel()
	v := &visit{site: at.key, cookie: cookie, began: time.Now(), end: cancel}
	g.mu.Lock()
	g.live[v] = true
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.live, v)
		g.mu.Unlock()
	}()
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

// foreign explains why a request that a page of another origin caused is
// refused, or returns "". Following a link to the app is fine.
func foreign(r *http.Request) string {
	const why = "refused, because another website sent this request"
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		if o := r.Header.Get("Origin"); o != "" && !strings.EqualFold(o, "https://"+r.Host) {
			return why
		}
		return ""
	}
	if http.NewCrossOriginProtection().Check(r) != nil {
		return why
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return ""
	}
	if r.Method == "GET" && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" {
		return ""
	}
	return why
}

// dial connects the proxy to an app. Addr is its assignment ID and a port that
// means nothing.
func (g *gateway) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	id, _, _ := net.SplitHostPort(addr)
	name, attempt, _ := api.ParseAssignment(id)
	x, err := g.s.store.run(name)
	if err != nil {
		return nil, err
	}
	n := g.s.session(x.nodeID)
	if n == nil || x.Attempt != attempt {
		return nil, errors.New("the app's node is not connected")
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	c, err := n.peer.Dial(ctx, "/v1/runs/"+id+"/connect")
	var no *tunnel.Refused
	if errors.As(err, &no) {
		return nil, fmt.Errorf("agent: %w", no)
	}
	return c, err
}

// hideCookies takes CompuFab's own cookies out of a request.
func hideCookies(h http.Header) {
	var keep []string
	for _, line := range h.Values("Cookie") {
		for c := range strings.SplitSeq(line, ";") {
			if c = strings.TrimSpace(c); c != "" && !ours(c) {
				keep = append(keep, c)
			}
		}
	}
	h.Del("Cookie")
	if len(keep) > 0 {
		h.Set("Cookie", strings.Join(keep, "; "))
	}
}

// ours recognizes them, also under the name they had at first, and when written
// as a value without a name, which some browsers send as if it were the name.
func ours(cookie string) bool {
	name := strings.ToLower(strings.TrimLeft(cookie, "= \t"))
	return strings.HasPrefix(name, strings.ToLower(cookieName)) || strings.HasPrefix(name, "__host-cfab")
}

// clean takes out of an app's answer what would reach beyond the app.
func (g *gateway) clean(resp *http.Response) error {
	h := resp.Header
	cookies := h.Values("Set-Cookie")
	h.Del("Set-Cookie")
	for _, c := range cookies {
		if ours(c) {
			continue
		}
		// Without a domain a cookie belongs to this host only.
		parts := slices.DeleteFunc(strings.Split(c, ";"), func(p string) bool {
			k, _, _ := strings.Cut(p, "=")
			return strings.EqualFold(strings.TrimSpace(k), "domain")
		})
		h.Add("Set-Cookie", strings.Join(parts, ";"))
	}
	for _, k := range []string{"Strict-Transport-Security", "Clear-Site-Data", "Alt-Svc"} {
		h.Del(k)
	}
	h.Add("Content-Security-Policy", "frame-ancestors 'self'")
	// Apps do not know that they are reached over HTTPS.
	if u, err := url.Parse(h.Get("Location")); err == nil && u.Scheme == "http" && u.Host == resp.Request.Host {
		u.Scheme = "https"
		h.Set("Location", u.String())
	}
	if c, ok := resp.Body.(io.ReadWriteCloser); ok && resp.StatusCode == http.StatusSwitchingProtocols {
		resp.Body = &socket{ReadWriteCloser: c, used: resp.Request.Context().Value(usedKey{}).(func())}
	}
	return nil
}

// socket watches what a browser sends over a WebSocket. Messages count as use
// of the app. Pings do not, because browsers and apps send them by themselves.
type socket struct {
	io.ReadWriteCloser
	used func()
	head []byte // The header of a frame, as far as it has arrived.
	left uint64 // What is still to come of the frame.
}

func (s *socket) Write(p []byte) (int, error) {
	s.follow(p)
	return s.ReadWriteCloser.Write(p)
}

func (s *socket) follow(p []byte) {
	for len(p) > 0 {
		if s.left > 0 {
			n := min(s.left, uint64(len(p)))
			s.left -= n
			p = p[n:]
			continue
		}
		s.head = append(s.head, p[0])
		p = p[1:]
		if len(s.head) < 2 {
			continue
		}
		size, need := uint64(s.head[1]&0x7f), 2
		switch size {
		case 126:
			need = 4
		case 127:
			need = 10
		}
		if s.head[1]&0x80 != 0 {
			need += 4 // The mask.
		}
		if len(s.head) < need {
			continue
		}
		switch size {
		case 126:
			size = uint64(binary.BigEndian.Uint16(s.head[2:]))
		case 127:
			size = binary.BigEndian.Uint64(s.head[2:])
		}
		if s.head[0]&0x08 == 0 { // Not a ping, pong or close.
			s.used()
		}
		s.left, s.head = size, s.head[:0]
	}
}

// sweep ends requests whose user has lost access or whose app has ended.
// Requests are checked when they arrive, but a WebSocket can stay for days.
func (g *gateway) sweep() {
	for {
		select {
		case <-time.After(sweepEvery):
		case <-g.s.ctx.Done():
		}
		g.mu.Lock()
		var vs []*visit
		for v := range g.live {
			if time.Since(v.began) > sweepEvery || g.s.ctx.Err() != nil {
				vs = append(vs, v)
			}
		}
		g.mu.Unlock()
		known := map[[2]string]bool{}
		for _, v := range vs {
			key := [2]string{v.site, v.cookie}
			ok, seen := known[key]
			if !seen && g.s.ctx.Err() == nil {
				visitor, err := g.s.store.appSession(v.site, v.cookie)
				if ok = visitor != ""; err != nil {
					g.s.log.Error("checking who uses an app", "app", v.site, "error", err)
					ok = true // The next round will tell.
				}
				if x, err := g.s.store.run(v.site); err == nil && x.State.Final() {
					ok = false
				}
				known[key] = ok
			}
			if !ok {
				v.end()
			}
		}
		if g.s.ctx.Err() != nil {
			return
		}
	}
}

// address makes sure that an app has an address, and returns it. PortalHost is
// how the browser reached the portal.
func (g *gateway) address(x spot, portalHost string) (string, error) {
	if g.domain != "" {
		host := x.key + "." + g.domain
		if _, port, err := net.SplitHostPort(portalHost); err == nil {
			host = net.JoinHostPort(host, port)
		}
		return "https://" + host, nil
	}
	g.placing.Lock()
	defer g.placing.Unlock()
	x, err := g.s.siteOf(x.key)
	if err != nil {
		return "", err
	}
	port := x.run.port
	if x.team != nil {
		port = x.team.port
	}
	if !slices.Contains(g.ports, port) { // It has none, or the server now uses others.
		if port, err = g.s.store.givePort(x, g.ports); err != nil {
			return "", err
		}
	}
	return "https://" + net.JoinHostPort(hostOnly(portalHost), strconv.Itoa(port)), nil
}

// openApp sends a signed-in browser to an app that is its user's, or their
// team's, with a ticket that lets it in. Not even administrators get into the
// apps of others. A team's app can be opened at one of its pages, with ?to=PATH.
func (s *Server) openApp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	u, err := s.identify(r)
	known, page := err == nil, r.URL.Query().Get("to")
	var to string
	if known {
		to, err = s.ticketFor(u, r.Host, id, page)
	}
	if err != nil {
		// The portal explains what is wrong, or asks to sign in.
		s.log.Info("not opening an app", "app", id, "reason", err)
		to = "/#/runs/" + url.PathEscape(id)
		if api.CheckTeamAppName(id) == nil {
			q := url.Values{}
			if isPage(page) {
				q.Set("to", page)
			}
			if known { // So that the portal does not come right back.
				q.Set("wait", "1")
			}
			if to = "/#/open/" + id; len(q) > 0 {
				to += "?" + q.Encode()
			}
		}
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// isPage accepts an address within an app, and nothing that leads elsewhere.
func isPage(to string) bool {
	u, err := url.Parse(to)
	return err == nil && len(to) <= 2000 && strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "//") && !strings.ContainsAny(to, "\\\t\r\n") &&
		u.Host == "" && u.Scheme == "" && !strings.HasPrefix(u.Path, "/.cfab")
}

func (s *Server) ticketFor(u user, host, id, page string) (string, error) {
	x, err := s.siteOf(id)
	if err != nil {
		return "", err
	}
	mine := x.run.User == u.Name
	if x.team != nil {
		if mine, err = s.store.isMember(x.team.project, u.id); err != nil {
			return "", err
		}
	}
	switch {
	case !mine || u.session == nil:
		return "", errors.New("it belongs to someone else")
	case !x.runs() || x.team != nil && x.team.stopped:
		return "", errors.New("it is not running")
	}
	base, err := s.gate.address(x, host)
	if err != nil {
		return "", err
	}
	ticket, err := s.store.newTicket(u, x.key)
	to := base + enterPath + "?ticket=" + ticket
	if x.team != nil && isPage(page) {
		to += "&to=" + url.QueryEscape(page)
	}
	return to, err
}

// enter trades a ticket for a cookie that belongs to this app alone.
func (g *gateway) enter(w http.ResponseWriter, r *http.Request, x spot) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	// Whoever holds the ticket must also be the browser it was made for. With
	// ports, that browser sends its portal cookie here too. With names it does
	// not, but says whether the portal sent it.
	var portal []byte
	fine := false
	if g.domain == "" {
		if c, err := r.Cookie(cookieName); err == nil {
			portal, fine = hash([]byte(c.Value)), true
		}
	} else {
		site := r.Header.Get("Sec-Fetch-Site")
		fine = site == "" || site == "same-site" || site == "same-origin"
	}
	var cookie string
	err := error(errNotFound)
	if fine && r.Method == "GET" {
		cookie, err = g.s.store.useTicket(r.URL.Query().Get("ticket"), x.key, portal)
	}
	if errors.Is(err, errNotFound) {
		g.page(w, r, http.StatusForbidden, "This link has already been used", "Links to an app work once, for one person. Open the app from the portal.", 0)
		return
	} else if err != nil {
		g.broken(w, r, err)
		return
	}
	set := func(key, value string, age int) {
		http.SetCookie(w, &http.Cookie{Name: appCookie + key, Value: value, Path: "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	if g.domain == "" {
		returning := false
		for _, c := range r.Cookies() {
			id, ok := strings.CutPrefix(c.Name, appCookie)
			if !ok {
				continue
			}
			if id == x.key {
				returning = true
			} else if old, err := g.s.siteOf(id); errors.Is(err, errNotFound) || err == nil && old.team == nil && old.run.State.Final() {
				set(id, "", -1)
			}
		}
		if !returning { // What an earlier app at this port left in the browser.
			h.Set("Clear-Site-Data", `"cache", "storage"`)
		}
	}
	set(x.key, cookie, int(sessionLifetime.Seconds()))
	g.s.used.touch(x.run.ID)
	to := "/"
	if x.run.Spec.App != nil {
		to = x.run.Spec.App.Open
	}
	if page := r.URL.Query().Get("to"); x.team != nil && isPage(page) {
		to = page
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

var appPage = template.Must(template.New("").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>{{.Title}}</title>{{if .Again}}<meta http-equiv="refresh" content="{{.Again}}">{{end}}
<style>:root{color-scheme:light dark}body{font:16px/1.5 system-ui,sans-serif;max-width:32rem;margin:18vh auto;padding:0 1rem}h1{font-size:1.4rem}
a{display:inline-block;margin-top:.5rem;padding:.5rem .9rem;border-radius:8px;font-weight:600;text-decoration:none;color:#ffffff;background:#1d4ed8}
@media(prefers-color-scheme:dark){a{color:#0b1430;background:#5b8cff}}</style>
</head><body><h1>{{.Title}}</h1><p>{{.Text}}</p>{{if .Apps}}<a href="{{.Apps}}">Go to your apps</a>{{end}}</body></html>
`))

// page answers in place of an app. Again is after how many seconds the browser
// should try once more, or 0.
func (g *gateway) page(w http.ResponseWriter, r *http.Request, status int, title, text string, again int) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	appPage.Execute(w, map[string]any{"Title": title, "Text": text, "Again": again, "Apps": g.apps(r)})
}

func (g *gateway) broken(w http.ResponseWriter, r *http.Request, err error) {
	g.s.log.Error("opening an app", "error", err)
	g.page(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log has the details.", 0)
}

var errNoPorts = errors.New("every address for apps is in use")

// givePort chooses a port for an app: the one that has been free for longest.
// One that was in use until just now is taken only if there is no other, since
// its last user may still have it open.
// A team's app keeps its port, also while it is stopped.
func (s *Store) givePort(x spot, ports []int) (port int, err error) {
	rows, err := s.db.Query(`SELECT app_port, ` + active + `, coalesce(finished_at, 0) FROM runs WHERE app_port IS NOT NULL
		UNION ALL SELECT app_port, 1, 0 FROM team_apps WHERE app_port IS NOT NULL`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	busy, freed := map[int]bool{}, map[int]int64{}
	for rows.Next() {
		var p int
		var used bool
		var at int64
		if err := rows.Scan(&p, &used, &at); err != nil {
			return 0, err
		}
		busy[p], freed[p] = used, at
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()
	for _, p := range ports {
		if !busy[p] && (port == 0 || freed[p] < freed[port]) {
			port = p
		}
	}
	if port == 0 {
		return 0, errNoPorts
	}
	return port, s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE runs SET app_port = NULL WHERE app_port = ?`, port); err != nil {
			return err
		}
		if x.team != nil {
			return oneRow(tx.Exec(`UPDATE team_apps SET app_port = ? WHERE name = ?`, port, x.key))
		}
		return oneRow(tx.Exec(`UPDATE runs SET app_port = ? WHERE id = ?`, port, x.key))
	})
}

func (s *Store) newTicket(u user, site string) (string, error) {
	ticket, now := secret(""), time.Now()
	return ticket, s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM app_tickets WHERE expires_at < ?`, millis(now)); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM app_sessions WHERE run_id NOT IN (SELECT id FROM runs WHERE ` + active + ` UNION ALL SELECT name FROM team_apps)`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO app_tickets(hash, run_id, session, expires_at) VALUES(?, ?, ?, ?)`,
			hash([]byte(ticket)), site, u.session, millis(now.Add(ticketLifetime))); err != nil {
			return err
		}
		return audit(tx, u.actor(), "app.open", site, "")
	})
}

// useTicket trades a ticket for the secret of an app session. If portal is not
// nil, the ticket must have been made for that portal session.
func (s *Store) useTicket(ticket, site string, portal []byte) (cookie string, err error) {
	cookie = secret("")
	return cookie, s.tx(func(tx *sql.Tx) error {
		var session []byte
		if err := missing(tx.QueryRow(`DELETE FROM app_tickets WHERE hash = ? AND run_id = ? AND expires_at > ? AND (? OR session = ?) RETURNING session`,
			hash([]byte(ticket)), site, millis(time.Now()), portal == nil, portal).Scan(&session)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO app_sessions(hash, run_id, session) VALUES(?, ?, ?)`, hash([]byte(cookie)), site, session)
		return err
	})
}

// appSession returns who a cookie still lets into an app, or "" if nobody.
func (s *Store) appSession(site, cookie string) (visitor string, err error) {
	if cookie == "" {
		return "", nil
	}
	err = s.db.QueryRow(`SELECT u.name FROM app_sessions a JOIN sessions s ON s.hash = a.session JOIN users u ON u.id = s.user_id
		WHERE a.hash = ? AND a.run_id = ? AND s.expires_at > ? AND u.disabled_at IS NULL AND (
			EXISTS (SELECT 1 FROM runs r WHERE r.id = a.run_id AND r.user_id = u.id AND r.team_app IS NULL)
			OR EXISTS (SELECT 1 FROM team_apps t JOIN members m ON m.project_id = t.project_id WHERE t.name = a.run_id AND m.user_id = u.id))`,
		hash([]byte(cookie)), site, millis(time.Now())).Scan(&visitor)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return visitor, err
}
