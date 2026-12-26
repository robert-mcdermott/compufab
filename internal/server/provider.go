package server

import (
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/oidc"
)

// This file lets people sign in through a provider that their organization
// already has, such as Microsoft Entra ID. It is an extra: local accounts work
// with and without it.
//
// A provider only proves who someone is there. Which account here is theirs
// they show by signing in here once and connecting the two. Nothing is matched
// by name or email address, because those can be changed and reused.

// SignInProvider is how to reach one.
type SignInProvider struct {
	Issuer, Client string
	SecretFile     string // Read each time, so that it can be replaced.
	Name           string // What people call it.
	NewAccounts    bool   // Whether whoever it lets in gets an account.
	HTTP           *http.Client
}

type provider struct {
	*oidc.Provider
	name        string
	newAccounts bool
	seal        cipher.AEAD   // For what browsers keep while someone is away. Lost when the server stops.
	busy        chan struct{} // Limits how many answers are looked into at once.
}

func newProvider(o SignInProvider) (*provider, error) {
	secret := func() (string, error) {
		b, err := os.ReadFile(o.SecretFile)
		if err != nil {
			return "", err
		}
		if s := strings.TrimSpace(string(b)); s != "" {
			return s, nil
		}
		return "", errors.New("the file with the client secret is empty: " + o.SecretFile)
	}
	if _, err := secret(); err != nil {
		return nil, err
	}
	p, err := oidc.New(o.Issuer, o.Client, secret)
	if err != nil {
		return nil, err
	}
	p.HTTP = cmp.Or(o.HTTP, p.HTTP)
	name := o.Name
	if u, err := url.Parse(o.Issuer); err == nil && name == "" {
		if name = u.Hostname(); strings.HasPrefix(name, "login.microsoftonline.") {
			name = "Microsoft"
		}
	}
	key := make([]byte, 32)
	rand.Read(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	return &provider{p, name, o.NewAccounts, seal, make(chan struct{}, 8)}, err
}

// attempt is what the browser keeps while someone is away signing in. It is
// sealed, so that nobody can read or change it, and only that browser has it.
type attempt struct {
	Flow  oidc.Flow
	To    string // The page to go to afterwards.
	Until time.Time
	// To connect an account: the session that asked for it, and once the
	// provider has answered, who it says that is.
	Session []byte
	Person  oidc.Person
}

const (
	attemptCookie   = cookieName + "_away"
	attemptLifetime = 10 * time.Minute
	callbackPath    = "/sign-in/callback"
)

func (p *provider) keep(w http.ResponseWriter, a attempt) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	// Unlike the session's cookie it has to come along from another site.
	http.SetCookie(w, &http.Cookie{Name: attemptCookie, Value: base64.RawURLEncoding.EncodeToString(p.seal.Seal(nil, nil, b, nil)), Path: "/",
		MaxAge: int(attemptLifetime.Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	return nil
}

func forget(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: attemptCookie, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func (p *provider) kept(r *http.Request) (a attempt, ok bool) {
	c, err := r.Cookie(attemptCookie)
	if err != nil {
		return a, false
	}
	b, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return a, false
	}
	if b, err = p.seal.Open(nil, nil, b, nil); err != nil {
		return a, false
	}
	return a, json.Unmarshal(b, &a) == nil && time.Now().Before(a.Until)
}

var errNoProvider = &api.Error{Status: 404, Message: "this server has no other way to sign in than its own accounts"}

func (s *Server) signInOptions(w http.ResponseWriter, r *http.Request) error {
	var o api.SignInOptions
	if s.provider != nil {
		o.Provider = s.provider.name
	}
	return send(w, 200, o)
}

// Only pages of the portal can follow, never another site.
var portalPage = regexp.MustCompile(`^#/[A-Za-z0-9/._~%?=&+-]{0,300}$`)

// goAway begins an attempt and tells the portal where to send the browser.
func (s *Server) goAway(w http.ResponseWriter, r *http.Request, a attempt) error {
	flow, address, err := s.provider.Begin(r.Context(), "https://"+r.Host+callbackPath)
	if err != nil {
		s.log.Error("reaching the sign-in provider", "error", err)
		return &api.Error{Status: 502, Message: s.provider.name + " cannot be reached; try again in a moment, or sign in with a password"}
	}
	a.Flow, a.Until = flow, time.Now().Add(attemptLifetime)
	if !portalPage.MatchString(a.To) {
		a.To = "#/"
	}
	if err := s.provider.keep(w, a); err != nil {
		return err
	}
	return send(w, 200, api.SignInAddress{Address: address})
}

func (s *Server) signInElsewhere(w http.ResponseWriter, r *http.Request) error {
	if err := http.NewCrossOriginProtection().Check(r); err != nil {
		return &api.Error{Status: 403, Message: "refused, because another website sent this request"}
	}
	var req api.SignInElsewhere
	if err := read(w, r, &req); err != nil {
		return err
	}
	if s.provider == nil {
		return errNoProvider
	}
	return s.goAway(w, r, attempt{To: req.To})
}

// What the portal explains when someone comes back without being signed in.
const (
	notKnown   = "unknown"  // No account here is connected with theirs.
	notAllowed = "refused"  // The provider said no.
	notActive  = "disabled" // Their account here is.
	notNow     = "expired"  // It took too long, or it is not the attempt of this browser.
	notWorking = "failed"   // The log says why.
)

// comeBack is where the provider sends the browser. The browser does not send
// the session's cookie along, since it comes from another site.
func (s *Server) comeBack(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if s.provider == nil {
		http.NotFound(w, r)
		return
	}
	a, ok := s.provider.kept(r)
	problem := notNow
	if ok && a.Person.Subject == "" {
		problem = s.finish(w, r, &a)
	}
	if problem != "" || a.Session == nil { // Otherwise there is a new one.
		forget(w)
	}
	to := a.To
	switch {
	case problem == "":
	case a.Session != nil:
		to = "#/account?problem=" + problem
	default:
		to = "#" + url.Values{"problem": {problem}, "to": {cmp.Or(a.To, "#/")}}.Encode()
	}
	http.Redirect(w, r, "/"+to, http.StatusSeeOther)
}

func (s *Server) finish(w http.ResponseWriter, r *http.Request, a *attempt) (problem string) {
	p, address := s.provider, remoteAddress(r)
	if s.signIns.slowed(address) {
		return notWorking
	}
	select {
	case p.busy <- struct{}{}:
		defer func() { <-p.busy }()
	case <-r.Context().Done():
		return notWorking
	}
	who, err := p.Finish(r.Context(), a.Flow, r.URL.Query())
	var no *oidc.Refused
	switch {
	case errors.Is(err, oidc.ErrOtherFlow):
		return notNow
	case errors.As(err, &no):
		s.log.Warn("the sign-in provider lets someone not in", "error", no)
		return notAllowed
	case err != nil:
		s.log.Error("signing in through the provider", "error", err)
		s.signIns.failed("", address)
		return notWorking
	}
	if a.Session != nil { // The portal finishes this, because it can show the session.
		a.Flow, a.Person = oidc.Flow{}, who
		if err := p.keep(w, *a); err != nil {
			return notWorking
		}
		a.To = "#/account?connect=1"
		return ""
	}
	name, disabled, err := s.store.connected(p.Issuer, who)
	if errors.Is(err, errNotFound) && p.newAccounts {
		name, err = s.store.addConnected(p.Issuer, who, address, p.name)
	}
	if errors.Is(err, errNotFound) || disabled {
		problem = notKnown
		if disabled {
			problem = notActive
		}
		err = s.store.noteFailedSignIn(actor{plainOr(strings.ToLower(who.Label)), address}, "through "+p.name+", "+map[string]string{notKnown: "not connected with an account", notActive: "disabled"}[problem])
		if err == nil {
			return problem
		}
	}
	var session string
	if err == nil {
		session, err = s.store.newSession(actor{name, address}, false, p.name)
	}
	if err != nil {
		s.log.Error("signing in through the provider", "error", err)
		return notWorking
	}
	setCookie(w, session, int(sessionLifetime.Seconds()))
	return ""
}

func plainOr(name string) string {
	if plainName.MatchString(name) {
		return name
	}
	return "(not a user name)" // It can be anything, even a password.
}

// connect lets someone who is signed in prove who they are at the provider.
func (s *Server) connect(w http.ResponseWriter, r *http.Request, u user) error {
	switch {
	case s.provider == nil:
		return errNoProvider
	case u.session == nil:
		return &api.Error{Status: 400, Message: "only a browser that is signed in to the portal can do this"}
	}
	return s.goAway(w, r, attempt{Session: u.session, To: "#/account"})
}

// finishConnecting comes after that. By asking for the session again, it makes sure that
// both the account and the proof belong to the person at this browser.
func (s *Server) finishConnecting(w http.ResponseWriter, r *http.Request, u user) error {
	if s.provider == nil {
		return errNoProvider
	}
	a, ok := s.provider.kept(r)
	if !ok || a.Person.Subject == "" || u.session == nil || subtle.ConstantTimeCompare(a.Session, u.session) != 1 {
		return &api.Error{Status: 409, Message: "that took too long, or happened in another browser; start again"}
	}
	forget(w)
	err := s.store.connect(u, s.provider.Issuer, a.Person, s.provider.name)
	if errors.Is(err, errTaken) {
		return &api.Error{Status: 409, Message: a.Person.Label + " at " + s.provider.name + " is already connected with another account here"}
	} else if err != nil {
		return err
	}
	x, err := s.store.user(u.Name)
	if err != nil {
		return err
	}
	return send(w, 200, x)
}

func (s *Server) disconnect(w http.ResponseWriter, r *http.Request, u user) error {
	if err := s.store.disconnect(u); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// checkProvider tells the operator early about a mistake in the settings.
func (s *Server) checkProvider(ctx context.Context) {
	if s.provider == nil {
		return
	}
	if err := s.provider.Check(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("people cannot sign in through the provider for now; local accounts work", "provider", s.provider.name, "error", err)
	} else if err == nil {
		s.log.Info("people can also sign in through a provider", "provider", s.provider.name, "issuer", s.provider.Issuer, "client", s.provider.Client)
	}
}
