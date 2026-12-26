package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"compufab/internal/api"
)

// This file is the part of the API about people, projects and signing in.

// The prefix makes browsers refuse the cookie unless it is Secure and belongs
// to exactly this host. Newer ones also let no script set it, such as one in an
// app at another port, which could otherwise sign people in as someone else.
const cookieName = "__Host-Http-cfab"

var errSignIn = &api.Error{Status: 401, Message: "sign in first: the session or API token is missing, wrong or expired"}

func remoteAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// identify finds out who is asking. A request that relies on a cookie must
// come from the portal itself, because browsers attach cookies to requests
// that other sites make too.
func (s *Server) identify(r *http.Request) (u user, err error) {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		u, err = s.store.userByToken(token)
	} else if c, cookieErr := r.Cookie(cookieName); cookieErr == nil {
		if err := http.NewCrossOriginProtection().Check(r); err != nil {
			return u, &api.Error{Status: 403, Message: "refused, because another website sent this request"}
		}
		u, err = s.store.userBySession(c.Value)
	} else {
		return u, errSignIn
	}
	if errors.Is(err, errNotFound) {
		return u, errSignIn
	}
	u.address = remoteAddress(r)
	return u, err
}

func setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

// throttle slows down guessing. After too many failures it refuses a name at
// that address for a while. An address with many failures over all names is not
// refused, since a whole lab may share one, but gets only one try per second.
// It also limits how many passwords are checked at once, and how many of those
// can come from one address, since each is slow on purpose.
type throttle struct {
	mu      sync.Mutex
	fails   map[string][]time.Time
	waiting map[string]int // By address.
	busy    chan struct{}
}

const (
	maxFails     = 10 // For one name.
	maxFailsHere = 100
	failWindow   = 15 * time.Minute
	maxWaiting   = 5
	failPause    = time.Second
)

var (
	errGuessing = &api.Error{Status: 429, Message: "too many failed attempts; try again in 15 minutes"}
	errBusyHere = &api.Error{Status: 429, Message: "too many people are signing in from your address; try again in a moment"}
)

// site is what counts as one address. Whoever has one of IPv6 has billions.
func site(address string) string {
	ip, err := netip.ParseAddr(address)
	if err != nil || ip.Unmap().Is4() {
		return address
	}
	net, _ := ip.WithZone("").Prefix(64)
	return net.String()
}

// recent counts the failures of a key that still matter. It needs the lock.
func (t *throttle) recent(key string) int {
	t.fails[key] = slices.DeleteFunc(t.fails[key], func(at time.Time) bool { return time.Since(at) > failWindow })
	if len(t.fails[key]) == 0 {
		delete(t.fails, key)
	}
	return len(t.fails[key])
}

func (t *throttle) allow(name, address string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.recent(name+"\x00"+site(address)) < maxFails
}

// slowed reports whether an address has failed so often that it has to wait.
func (t *throttle) slowed(address string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.recent(site(address)) >= maxFailsHere
}

func (t *throttle) failed(name, address string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.fails) > 100_000 { // From a thousand addresses or more. Start over rather than grow.
		clear(t.fails)
	}
	for _, key := range []string{site(address), name + "\x00" + site(address)} {
		t.fails[key] = append(t.fails[key], time.Now())
		t.fails[key] = t.fails[key][max(0, len(t.fails[key])-maxFailsHere):]
	}
}

// enter waits for its turn to check a password. It returns nil if there are too
// many from that address already.
func (t *throttle) enter(address string) (leave func()) {
	key := site(address)
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := t.waiting[key]; n >= maxWaiting || n > 0 && t.recent(key) >= maxFailsHere {
		return nil
	}
	t.waiting[key]++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.waiting[key]--; t.waiting[key] == 0 {
			delete(t.waiting, key)
		}
	}
}

// checkPassword compares a password without revealing whether the user exists.
func (s *Server) checkPassword(ctx context.Context, name, password, address string) (ok bool, err error) {
	entry, err := s.store.passwordEntryFor(name)
	if err != nil {
		return false, err
	}
	leave := s.signIns.enter(address)
	if leave == nil {
		return false, errBusyHere
	}
	defer func() {
		if !ok && s.signIns.slowed(address) {
			time.AfterFunc(failPause, leave) // Hanging up does not make it shorter.
		} else {
			leave()
		}
	}()
	select {
	case s.signIns.busy <- struct{}{}:
		defer func() { <-s.signIns.busy }()
	case <-ctx.Done():
		return false, errBusyHere // Nobody reads this any more.
	}
	if entry == "" {
		passwordEntry(password, make([]byte, 16), passwordRounds) // Take as long as a real check.
		return false, nil
	}
	return passwordMatches(entry, password), nil
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) error {
	if err := http.NewCrossOriginProtection().Check(r); err != nil {
		return &api.Error{Status: 403, Message: "refused, because another website sent this request"}
	}
	var req api.SignIn
	if err := read(w, r, &req); err != nil {
		return err
	}
	if len(req.Password) > 1024 || len(req.User) > 100 || len(req.TokenName) > 100 {
		return &api.Error{Status: 400, Message: "too long"}
	}
	by := actor{req.User, remoteAddress(r)}
	how, mayReset := "a password", false
	if req.Code == "" && !s.signIns.allow(by.name, by.address) {
		return errGuessing
	}
	if req.Code != "" { // Too long to guess, so there is no need to count these.
		name, reset, err := s.store.useCode(req.Code)
		if errors.Is(err, errNotFound) {
			return &api.Error{Status: 401, Message: "this sign-in link is wrong, expired or already used"}
		} else if err != nil {
			return err
		}
		by.name, mayReset, how = name, reset, "a sign-in link"
	} else if ok, err := s.checkPassword(r.Context(), req.User, req.Password, by.address); err != nil {
		return err
	} else if !ok {
		s.signIns.failed(by.name, by.address)
		if !plainName.MatchString(by.name) { // It can be anything, even a password.
			by.name = "(not a user name)"
		}
		if !s.signIns.slowed(by.address) { // The log has seen enough of these by then.
			if err := s.store.noteFailedSignIn(by); err != nil {
				return err
			}
		}
		return &api.Error{Status: 401, Message: "the user name or password is wrong"}
	}
	if req.TokenName != "" {
		t, err := s.store.newToken(by, req.TokenName)
		if err != nil {
			return err
		}
		return send(w, 201, t)
	}
	session, err := s.store.newSession(by, mayReset, how)
	if err != nil {
		return err
	}
	setCookie(w, session, int(sessionLifetime.Seconds()))
	u, err := s.store.user(by.name)
	if err != nil {
		return err
	}
	return send(w, 200, api.Me{User: u, ChoosePassword: mayReset || !u.Password})
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request, u user) error {
	if err := s.store.endSession(u); err != nil {
		return err
	}
	setCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, u user) error {
	var req api.PasswordChange
	if err := read(w, r, &req); err != nil {
		return err
	}
	if n := len([]rune(req.New)); n < 10 || len(req.New) > 1024 {
		return &api.FieldError{Field: "new", Message: "must have at least 10 characters"}
	}
	if u.Password && !u.mayReset {
		if !s.signIns.allow(u.Name, u.address) {
			return errGuessing
		}
		if ok, err := s.checkPassword(r.Context(), u.Name, req.Current, u.address); err != nil {
			return err
		} else if !ok {
			s.signIns.failed(u.Name, u.address)
			return &api.FieldError{Field: "current", Message: "is wrong"}
		}
	}
	entry, err := hashPassword(req.New)
	if err != nil {
		return err
	}
	if err := s.store.setPassword(u, entry); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) addToken(w http.ResponseWriter, r *http.Request, u user) error {
	var req api.NewToken
	if err := read(w, r, &req); err != nil {
		return err
	}
	if req.Name = strings.TrimSpace(req.Name); req.Name == "" || len(req.Name) > 100 {
		return &api.FieldError{Field: "name", Message: "must be 1 to 100 characters"}
	}
	t, err := s.store.newToken(u.actor(), req.Name)
	if err != nil {
		return err
	}
	return send(w, 201, t)
}

// Names end up in web addresses and command lines, so keep them plain.
var plainName = regexp.MustCompile(`^[a-z0-9][a-z0-9._@-]{0,62}$`)

func checkName(name string) error {
	if !plainName.MatchString(name) {
		return &api.FieldError{Field: "name", Message: "must be 1 to 63 lowercase letters, digits, or . _ @ -, and start with a letter or digit"}
	}
	return nil
}

func (s *Server) addUser(w http.ResponseWriter, r *http.Request, u user) error {
	req := api.NewUser{Role: api.Member}
	if err := read(w, r, &req); err != nil {
		return err
	}
	if err := checkName(req.Name); err != nil {
		return err
	}
	if req.Role != api.Admin && req.Role != api.Member {
		return &api.FieldError{Field: "role", Message: `must be "member" or "admin"`}
	}
	switch err := s.store.addUser(u.actor(), req); {
	case errors.Is(err, errTaken):
		return &api.Error{Status: 409, Field: "name", Message: err.Error()}
	case errors.Is(err, errNotFound):
		return &api.FieldError{Field: "projects", Message: "one of these does not exist"}
	case err != nil:
		return err
	}
	c, err := s.store.newCode(u.actor(), req.Name, true, inviteLifetime)
	if err != nil {
		return err
	}
	return send(w, 201, c)
}

func (s *Server) changeUser(w http.ResponseWriter, r *http.Request, u user) error {
	var c api.UserChange
	if err := read(w, r, &c); err != nil {
		return err
	}
	name := r.PathValue("name")
	if name == u.Name && (c.Role != nil || c.Disabled != nil) { // This also guarantees that one administrator always remains.
		return &api.Error{Status: 400, Message: "you cannot change your own role or disable yourself; ask another administrator"}
	}
	if c.Role != nil && *c.Role != api.Admin && *c.Role != api.Member {
		return &api.FieldError{Field: "role", Message: `must be "member" or "admin"`}
	}
	if c.Identity != nil && c.Identity.UID != 0 {
		if err := c.Identity.Check(); err != nil {
			return err
		}
	}
	if err := s.store.changeUser(u.actor(), name, c); err != nil {
		return err
	}
	x, err := s.store.user(name)
	if err != nil {
		return err
	}
	return send(w, 200, x)
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request, u user) error {
	ps, err := s.store.projects(u)
	if err != nil {
		return err
	}
	rs, err := s.store.runs(`WHERE r.` + active)
	if err != nil {
		return err
	}
	for i := range ps {
		p := &ps[i]
		var used usage
		for _, x := range rs {
			if x.Project == p.Name && x.State == api.Queued {
				p.Queued++
			} else if x.Project == p.Name {
				used.add(claimOf(x, time.Now()).need)
			}
		}
		p.Used = api.Quota{CPUs: float64(used.cpus) / 1000, Memory: api.Bytes(used.mem), GPUs: int(used.gpus), Runs: used.runs}
	}
	return send(w, 200, ps)
}

func checkQuota(q api.Quota) error {
	switch {
	case !(q.CPUs >= 0 && q.CPUs < 1e9):
		return &api.FieldError{Field: "cpus", Message: "must be 0 for no limit, or more"}
	case q.Memory < 0:
		return &api.FieldError{Field: "memory", Message: "must be 0 for no limit, or more"}
	case q.GPUs < 0:
		return &api.FieldError{Field: "gpus", Message: "must be 0 for no limit, or more"}
	case q.Runs < 0:
		return &api.FieldError{Field: "runs", Message: "must be 0 for no limit, or more"}
	}
	return nil
}

func (s *Server) addProject(w http.ResponseWriter, r *http.Request, u user) error {
	var req api.NewProject
	if err := read(w, r, &req); err != nil {
		return err
	}
	if err := errors.Join(checkName(req.Name), checkQuota(req.Quota)); err != nil {
		return err
	}
	err := s.store.addProject(u.actor(), req)
	if errors.Is(err, errTaken) {
		return &api.Error{Status: 409, Field: "name", Message: err.Error()}
	} else if err != nil {
		return err
	}
	return send(w, 201, api.Project{Name: req.Name, Quota: req.Quota, Members: []string{}})
}

func (s *Server) changeQuota(w http.ResponseWriter, r *http.Request, u user) error {
	var q api.Quota
	if err := read(w, r, &q); err != nil {
		return err
	}
	if err := checkQuota(q); err != nil {
		return err
	}
	if err := s.store.setQuota(u.actor(), r.PathValue("project"), q); err != nil {
		return err
	}
	s.place()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) setMember(in bool) handler {
	return func(w http.ResponseWriter, r *http.Request, u user) error {
		if err := s.store.setMember(u.actor(), r.PathValue("project"), r.PathValue("user"), in); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}
