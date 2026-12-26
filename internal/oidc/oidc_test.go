package oidc

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"compufab/internal/oidc/oidctest"
)

const back = "https://fab.example.org:8443/sign-in/callback"

func provider(t *testing.T, x *oidctest.StandIn) *Provider {
	t.Helper()
	p, err := New(x.Issuer, oidctest.Client, func() (string, error) { return oidctest.Secret, nil })
	if err != nil {
		t.Fatal(err)
	}
	p.HTTP = x.HTTP
	return p
}

// signIn goes all the way, as a browser and the server do together.
func signIn(t *testing.T, x *oidctest.StandIn, p *Provider) (Person, error) {
	t.Helper()
	f, address, err := p.Begin(t.Context(), back)
	if err != nil {
		return Person{}, err
	}
	u, err := x.Visit(address)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Scheme + "://" + u.Host + u.Path; got != back {
		t.Fatal(got)
	}
	return p.Finish(t.Context(), f, u.Query())
}

func TestSignIn(t *testing.T) {
	for _, entra := range []bool{false, true} {
		x := oidctest.New(t, entra)
		p := provider(t, x)
		if err := p.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		who, err := signIn(t, x, p)
		if err != nil || who != (Person{"sub-ann", "Ann@Example.org"}) {
			t.Fatal(who, err)
		}
		if x.Asked("keys") != 1 || x.Asked("openid-configuration") != 1 {
			t.Error("asked again for what it knew")
		}
		x.Rotate()
		if _, err := signIn(t, x, p); err != nil || x.Asked("keys") != 2 {
			t.Error("after a change of keys:", err, x.Asked("keys"))
		}
		x.Set(func(s *oidctest.Settings) {
			s.Metadata = func(m map[string]any) { delete(m, "token_endpoint_auth_methods_supported") }
		})
		if _, err := signIn(t, x, provider(t, x)); err != nil {
			t.Error("with the secret in the header:", err)
		}
	}
	x := oidctest.New(t, false)
	x.Set(func(s *oidctest.Settings) { s.EC = true })
	if _, err := signIn(t, x, provider(t, x)); err != nil {
		t.Error("ES256:", err)
	}
	x.Set(func(s *oidctest.Settings) {
		s.Spoil = func(head, claims map[string]any) {
			delete(head, "kid")
			claims["aud"] = []string{oidctest.Client, "other"}
		}
	})
	if _, err := signIn(t, x, provider(t, x)); err != nil {
		t.Error("without a key ID, for two audiences:", err)
	}
}

// Every one of these has to be refused, whoever signed it.
func TestBadTokens(t *testing.T) {
	now := time.Now().Unix()
	claim := func(name string, v any) func(*oidctest.Settings) {
		return func(s *oidctest.Settings) {
			s.Spoil = func(_, claims map[string]any) {
				if claims[name] = v; v == nil {
					delete(claims, name)
				}
			}
		}
	}
	header := func(name string, v any) func(*oidctest.Settings) {
		return func(s *oidctest.Settings) { s.Spoil = func(head, _ map[string]any) { head[name] = v } }
	}
	forge := func(f func(parts []string) []string) func(*oidctest.Settings) {
		return func(s *oidctest.Settings) {
			s.Forge = func(token string) string { return strings.Join(f(strings.Split(token, ".")), ".") }
		}
	}
	for name, x := range map[string]struct {
		change func(*oidctest.Settings)
		why    string
	}{
		"another issuer":         {claim("iss", "https://evil.example"), "it is from"},
		"no issuer":              {claim("iss", nil), "it is from"},
		"another application":    {claim("aud", "other"), "another application"},
		"no audience":            {claim("aud", nil), "another application"},
		"made for another party": {claim("azp", "other"), "another application"},
		"several, no party": {func(s *oidctest.Settings) {
			s.Spoil = func(_, c map[string]any) { c["aud"] = []string{oidctest.Client, "other"}; delete(c, "azp") }
		}, "another application"},
		"expired":         {claim("exp", now-120), "expired"},
		"never expires":   {claim("exp", nil), "expired"},
		"not yet valid":   {claim("nbf", now+600), "counts only from"},
		"another attempt": {claim("nonce", "other"), "another attempt"},
		"no nonce":        {claim("nonce", nil), "another attempt"},
		"nobody":          {claim("sub", ""), "who signed in"},
		"a number as sub": {claim("sub", 7), "cannot unmarshal"},
		"unsigned":        {header("alg", "none"), `signed with "none"`},
		"a shared secret": {header("alg", "HS256"), `signed with "HS256"`},
		"unknown rules":   {header("crit", []string{"b64"}), "rules"},
		"an unknown key":  {header("kid", "other"), "does not name"},
		"the encryption key": {func(s *oidctest.Settings) {
			s.Spoil = func(head, _ map[string]any) { head["kid"] = "enc-" + head["kid"].(string) }
		}, "does not name"},
		"a key not published": {func(s *oidctest.Settings) { s.Hidden = true }, "no key that CompuFab can use"},
		"no signature":        {forge(func(p []string) []string { return []string{p[0], p[1], ""} }), "signature is wrong"},
		"two parts":           {forge(func(p []string) []string { return p[:2] }), "three parts"},
		"changed afterwards": {forge(func(p []string) []string {
			b, _ := base64.RawURLEncoding.DecodeString(p[1])
			var c map[string]any
			json.Unmarshal(b, &c)
			c["sub"] = "sub-boss"
			b, _ = json.Marshal(c)
			return []string{p[0], base64.RawURLEncoding.EncodeToString(b), p[2]}
		}), "signature is wrong"},
		"nothing": {func(s *oidctest.Settings) { s.Forge = func(string) string { return "" } }, "no ID token"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := oidctest.New(t, false)
			s.Set(x.change)
			if who, err := signIn(t, s, provider(t, s)); err == nil || !strings.Contains(err.Error(), x.why) || who != (Person{}) {
				t.Errorf("%+v, %v; want %q", who, err, x.why)
			}
		})
	}
}

func TestAnswers(t *testing.T) {
	x := oidctest.New(t, false)
	p := provider(t, x)
	f, address, err := p.Begin(t.Context(), back)
	if err != nil {
		t.Fatal(err)
	}
	u, err := x.Visit(address)
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := p.Begin(t.Context(), back)
	with := func(name, v string) url.Values {
		q := maps.Clone(u.Query())
		q.Set(name, v)
		return q
	}
	for name, err := range map[string]error{
		"another flow":   second(p.Finish(t.Context(), other, u.Query())),
		"an empty flow":  second(p.Finish(t.Context(), Flow{}, url.Values{"code": {"x"}})),
		"no state":       second(p.Finish(t.Context(), f, with("state", ""))),
		"another issuer": second(p.Finish(t.Context(), f, with("iss", "https://evil.example"))),
	} {
		if !errors.Is(err, ErrOtherFlow) {
			t.Error(name, err)
		}
	}
	wrong := f
	wrong.Verifier = "wrong"
	if _, err := p.Finish(t.Context(), wrong, u.Query()); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Error("the wrong verifier:", err)
	}
	if _, err := p.Finish(t.Context(), f, u.Query()); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Error("a code used twice:", err)
	}
	x.Set(func(s *oidctest.Settings) { s.Refuse = "access_denied" })
	var no *Refused
	if _, err := signIn(t, x, p); !errors.As(err, &no) || no.Code != "access_denied" || strings.ContainsAny(no.Description, "\r\n") {
		t.Errorf("%q", err)
	}
	x.Set(func(s *oidctest.Settings) { s.Refuse, s.Secret = "", "a new one" })
	if _, err := signIn(t, x, p); err == nil || !strings.Contains(err.Error(), "invalid_client: AADSTS7000215") {
		t.Error("the wrong secret:", err)
	}
	p.Secret = func() (string, error) { return "a new one", nil }
	if _, err := signIn(t, x, p); err != nil {
		t.Error("the new secret:", err)
	}
	x.Set(func(s *oidctest.Settings) {
		s.Who = map[string]any{"sub": "x", "name": "  Evil\x1b[31m\u202e" + strings.Repeat("é", 300)}
	})
	if who, err := signIn(t, x, p); err != nil || strings.ContainsAny(who.Label, "\x1b\u202e") || len([]rune(who.Label)) != 201 {
		t.Errorf("%q %v", who.Label, err)
	}
}

func second(_ Person, err error) error { return err }

func TestProviderTrouble(t *testing.T) {
	x := oidctest.New(t, true)
	p := provider(t, x)
	p.Issuer = x.URL + "/common/v2.0"
	if err := p.Check(t.Context()); err == nil || !strings.Contains(err.Error(), "the ID of your own") {
		t.Error("the address for everybody:", err)
	}
	p.Issuer = x.Issuer + "/"
	if err := p.Check(t.Context()); err == nil || !strings.Contains(err.Error(), "calls itself") {
		t.Error("another spelling:", err)
	}
	for name, b := range map[string]http.HandlerFunc{
		"status 503": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "{}", 503) },
		`"text/html"`: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<h1>Hi")
		},
		"status 302": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://evil.example/", 302) },
	} {
		x.Set(func(s *oidctest.Settings) { s.Broken = b })
		if err := provider(t, x).Check(t.Context()); err == nil || !strings.Contains(err.Error(), name) {
			t.Error(name, err)
		}
	}
	x.Set(func(s *oidctest.Settings) { s.Broken = nil })
	for _, name := range []string{"authorization_endpoint", "token_endpoint", "jwks_uri"} {
		for _, bad := range []string{"", "http://127.0.0.1/x", "http://login.example.org/x", "javascript:alert(1)"} {
			x.Set(func(s *oidctest.Settings) { s.Metadata = func(m map[string]any) { m[name] = bad } })
			if err := provider(t, x).Check(t.Context()); err == nil || !strings.Contains(err.Error(), name) {
				t.Error(name, bad, err)
			}
		}
	}
	x.Set(func(s *oidctest.Settings) { s.Metadata = nil })

	// What it said before still counts if it does not answer.
	p = provider(t, x)
	f, address, err := p.Begin(t.Context(), back)
	if err != nil {
		t.Fatal(err)
	}
	p.metaAt = time.Now().Add(-2 * metadataAge)
	x.Set(func(s *oidctest.Settings) {
		s.Broken = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "", 500) }
	})
	if _, _, err := p.Begin(t.Context(), back); err != nil {
		t.Error(err)
	}
	u, err := x.Visit(address)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Finish(t.Context(), f, u.Query()); err == nil {
		t.Error("signed in without the provider")
	}
}

func TestSettings(t *testing.T) {
	secret := func() (string, error) { return "", nil }
	for _, bad := range []string{"", "login.example.org", "http://login.example.org", "http://10.0.0.1/x", "https://x.example/?a=b", "https://u:p@x.example", "ftp://x.example"} {
		if _, err := New(bad, "x", secret); err == nil {
			t.Error(bad)
		}
	}
	for _, good := range []string{"https://login.example.org/a/v2.0", "http://localhost:8080/realms/lab", "http://[::1]:8080", "http://127.0.0.1:1/"} {
		if _, err := New(good, "x", secret); err != nil {
			t.Error(good, err)
		}
	}
	if _, err := New("https://x.example", "", secret); err == nil {
		t.Error("no client ID")
	}
}
