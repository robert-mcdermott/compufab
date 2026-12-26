// Package oidc signs people in through an OpenID Connect provider, such as
// Microsoft Entra ID or Keycloak.
//
// It knows only what a server with web pages needs: the authorization code
// flow, with a client secret, PKCE and a nonce. The ID token comes straight
// from the provider over TLS, and its signature is checked as well.
package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	wellKnown   = "/.well-known/openid-configuration"
	metadataAge = time.Hour   // After which it is read again.
	skew        = time.Minute // By which clocks may differ.
	maxAnswer   = 1 << 20
)

// Provider is one place where people sign in.
type Provider struct {
	Issuer string
	Client string
	// Secret is asked for each time, so that a new one needs no restart.
	Secret func() (string, error)
	HTTP   *http.Client

	mu     sync.Mutex
	meta   *metadata
	metaAt time.Time
	keys   []key
}

type metadata struct {
	Issuer        string   `json:"issuer"`
	Authorization string   `json:"authorization_endpoint"`
	Token         string   `json:"token_endpoint"`
	Keys          string   `json:"jwks_uri"`
	TokenAuth     []string `json:"token_endpoint_auth_methods_supported"`
}

// Flow is one attempt to sign in. The browser that began it has to bring it
// back, and nobody else may see it.
type Flow struct {
	State, Nonce, Verifier, Redirect string
}

// Person is who signed in. Only the subject identifies them. The label is for
// showing, because names and email addresses can change hands.
type Person struct{ Subject, Label string }

// Refused is what the provider says when it does not let someone in.
type Refused struct{ Code, Description string }

func (e *Refused) Error() string { return strings.TrimSuffix(e.Code+": "+e.Description, ": ") }

// ErrOtherFlow means that an answer does not belong to the flow, as when
// someone began twice, or somebody else made the link.
var ErrOtherFlow = errors.New("this answer belongs to another attempt to sign in")

// New checks the settings, without asking the provider.
func New(issuer, client string, secret func() (string, error)) (*Provider, error) {
	u, err := url.Parse(issuer)
	switch {
	case err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil:
		return nil, fmt.Errorf("%q is not the address of a sign-in provider; it looks like https://login.example.org/pool", issuer)
	case !encrypted(u):
		return nil, fmt.Errorf("the address of the sign-in provider has to begin with https://, not as in %q", issuer)
	case client == "":
		return nil, errors.New("the client ID is missing")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	return &Provider{Issuer: issuer, Client: client, Secret: secret, HTTP: &http.Client{Transport: tr, Timeout: 10 * time.Second}}, nil
}

// encrypted allows plain HTTP only on this machine, for trying things out.
func encrypted(u *url.URL) bool {
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback())
}

// Check asks the provider for its settings and keys, to find mistakes early.
func (p *Provider) Check(ctx context.Context) error {
	m, err := p.metadata(ctx)
	if err != nil {
		return err
	}
	_, err = p.fetchKeys(ctx, m)
	return err
}

// Begin starts to sign someone in. The browser goes to the returned address,
// and comes back to redirect.
func (p *Provider) Begin(ctx context.Context, redirect string) (Flow, string, error) {
	m, err := p.metadata(ctx)
	if err != nil {
		return Flow{}, "", err
	}
	f := Flow{State: rand.Text(), Nonce: rand.Text(), Verifier: rand.Text() + rand.Text(), Redirect: redirect}
	sum := sha256.Sum256([]byte(f.Verifier))
	u, err := url.Parse(m.Authorization)
	if err != nil {
		return Flow{}, "", err
	}
	q := u.Query() // Some have a query already.
	for name, v := range map[string]string{
		"client_id": p.Client, "response_type": "code", "scope": "openid profile email", "redirect_uri": redirect,
		"state": f.State, "nonce": f.Nonce, "code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "code_challenge_method": "S256",
	} {
		q.Set(name, v)
	}
	u.RawQuery = q.Encode()
	return f, u.String(), nil
}

// Finish finds out who signed in, from what the browser brought back.
func (p *Provider) Finish(ctx context.Context, f Flow, answer url.Values) (Person, error) {
	if f.State == "" || answer.Get("state") != f.State {
		return Person{}, ErrOtherFlow
	}
	if iss := answer.Get("iss"); iss != "" && iss != p.Issuer {
		return Person{}, ErrOtherFlow
	}
	if code := answer.Get("error"); code != "" {
		return Person{}, &Refused{clean(code, 100), clean(answer.Get("error_description"), 500)}
	}
	m, err := p.metadata(ctx)
	if err != nil {
		return Person{}, err
	}
	token, err := p.exchange(ctx, m, f, answer.Get("code"))
	if err != nil {
		return Person{}, fmt.Errorf("trading the code for a token: %w", err)
	}
	who, err := p.verify(ctx, m, token, f.Nonce, time.Now())
	if err != nil {
		return Person{}, fmt.Errorf("the token cannot be trusted: %w", err)
	}
	return who, nil
}

func (p *Provider) exchange(ctx context.Context, m *metadata, f Flow, code string) (string, error) {
	secret, err := p.Secret()
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {f.Redirect}, "code_verifier": {f.Verifier}, "client_id": {p.Client}}
	post := slices.Contains(m.TokenAuth, "client_secret_post") // Without a list, the standard asks for the other way.
	if post {
		form.Set("client_secret", secret)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", m.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if !post {
		req.SetBasicAuth(url.QueryEscape(p.Client), url.QueryEscape(secret))
	}
	var got struct {
		IDToken     string `json:"id_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	status, err := p.ask(req, &got)
	switch {
	case got.Error != "":
		return "", fmt.Errorf("the provider answers %s: %s", clean(got.Error, 100), clean(got.Description, 500))
	case err != nil:
		return "", err
	case status != 200:
		return "", fmt.Errorf("the provider answers with status %d", status)
	case got.IDToken == "":
		return "", errors.New("the provider sent no ID token")
	}
	return got.IDToken, nil
}

// ask sends a request and reads the JSON that comes back.
func (p *Provider) ask(req *http.Request, into any) (status int, err error) {
	hc := *p.HTTP
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse } // It could lead anywhere.
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return resp.StatusCode, err
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err := json.Unmarshal(body, into); err != nil {
		return resp.StatusCode, fmt.Errorf("%s answers with status %d and %q instead of JSON", req.URL.Host, resp.StatusCode, clean(kind, 100))
	}
	return resp.StatusCode, nil
}

func (p *Provider) get(ctx context.Context, address string, into any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return err
	}
	status, err := p.ask(req, into)
	if err == nil && status != 200 {
		err = fmt.Errorf("%s answers with status %d", address, status)
	}
	return err
}

// metadata returns what the provider says about itself. If it does not answer,
// what it said before still counts.
func (p *Provider) metadata(ctx context.Context) (*metadata, error) {
	p.mu.Lock()
	old, at := p.meta, p.metaAt
	p.mu.Unlock()
	if old != nil && time.Since(at) < metadataAge {
		return old, nil
	}
	m, err := p.fetchMetadata(ctx)
	if err != nil {
		if old != nil {
			return old, nil
		}
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.meta, p.metaAt = m, time.Now()
	return m, nil
}

func (p *Provider) fetchMetadata(ctx context.Context) (*metadata, error) {
	m := new(metadata)
	if err := p.get(ctx, strings.TrimSuffix(p.Issuer, "/")+wellKnown, m); err != nil {
		return nil, err
	}
	switch {
	case strings.Contains(m.Issuer, "{"): // Entra ID, at the address for everybody.
		return nil, fmt.Errorf("%s is for the people of all organizations; use the address with the ID of your own", p.Issuer)
	case m.Issuer != p.Issuer:
		return nil, fmt.Errorf("the provider calls itself %q, not %q; use its own spelling", clean(m.Issuer, 300), p.Issuer)
	}
	for name, address := range map[string]string{"authorization_endpoint": m.Authorization, "token_endpoint": m.Token, "jwks_uri": m.Keys} {
		if u, err := url.Parse(address); err != nil || u.Host == "" || !encrypted(u) || u.Scheme == "http" && strings.HasPrefix(p.Issuer, "https:") {
			return nil, fmt.Errorf("the provider names no safe address as its %s: %q", name, clean(address, 300))
		}
	}
	return m, nil
}

// key is one that the provider signs with.
type key struct {
	id, alg string
	public  crypto.PublicKey
}

func (p *Provider) fetchKeys(ctx context.Context, m *metadata) ([]key, error) {
	var set struct {
		Keys []struct{ Kty, Use, Alg, Kid, Crv, N, E, X, Y string }
	}
	if err := p.get(ctx, m.Keys, &set); err != nil {
		return nil, fmt.Errorf("reading the provider's keys: %w", err)
	}
	var out []key
	for _, k := range set.Keys {
		if k.Use == "enc" {
			continue
		}
		b := func(s string) []byte { v, _ := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "=")); return v }
		switch {
		case k.Kty == "RSA":
			n, e := new(big.Int).SetBytes(b(k.N)), new(big.Int).SetBytes(b(k.E))
			if n.BitLen() >= 2048 && e.IsInt64() && e.Int64() > 2 && e.Int64() < 1<<31 {
				out = append(out, key{k.Kid, k.Alg, &rsa.PublicKey{N: n, E: int(e.Int64())}})
			}
		case k.Kty == "EC" && k.Crv == "P-256":
			if pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), slices.Concat([]byte{4}, b(k.X), b(k.Y))); err == nil {
				out = append(out, key{k.Kid, k.Alg, pub})
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the provider has no key that CompuFab can use; it needs one for RS256 or ES256")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = out
	return out, nil
}

// audience is one name or a list of them.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = audience{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(a))
}

// verify checks an ID token as section 3.1.3.7 of OpenID Connect Core says.
func (p *Provider) verify(ctx context.Context, m *metadata, token, nonce string, now time.Time) (Person, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Person{}, errors.New("it does not have three parts")
	}
	var head struct {
		Alg, Kid string
		Crit     json.RawMessage
	}
	var claims struct {
		Issuer   string   `json:"iss"`
		Audience audience `json:"aud"`
		Party    string   `json:"azp"`
		Expires  float64  `json:"exp"`
		From     float64  `json:"nbf"`
		Nonce    string   `json:"nonce"`
		Subject  string   `json:"sub"`
		UserName string   `json:"preferred_username"`
		Email    string   `json:"email"`
		Name     string   `json:"name"`
	}
	if err := errors.Join(decode(parts[0], &head), decode(parts[1], &claims)); err != nil {
		return Person{}, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Person{}, err
	}
	if head.Crit != nil {
		return Person{}, errors.New("it has rules that CompuFab does not know")
	}
	if err := p.checkSignature(ctx, m, head.Alg, head.Kid, parts[0]+"."+parts[1], signature); err != nil {
		return Person{}, err
	}
	at := func(seconds float64) time.Time { return time.UnixMilli(int64(min(seconds, 1e12) * 1000)) }
	switch {
	case claims.Issuer != p.Issuer:
		return Person{}, fmt.Errorf("it is from %q", clean(claims.Issuer, 300))
	case !slices.Contains(claims.Audience, p.Client) || len(claims.Audience) > 1 && claims.Party == "" || claims.Party != "" && claims.Party != p.Client:
		return Person{}, errors.New("it is meant for another application")
	case !at(claims.Expires).After(now.Add(-skew)):
		return Person{}, fmt.Errorf("it expired at %s; is the clock of this server right?", at(claims.Expires).UTC().Format(time.DateTime))
	case at(claims.From).After(now.Add(skew)):
		return Person{}, fmt.Errorf("it counts only from %s; is the clock of this server right?", at(claims.From).UTC().Format(time.DateTime))
	case nonce == "" || claims.Nonce != nonce:
		return Person{}, errors.New("it was made for another attempt to sign in")
	case claims.Subject == "" || len(claims.Subject) > 255:
		return Person{}, errors.New("it does not say who signed in")
	}
	for _, label := range []string{claims.UserName, claims.Email, claims.Name, claims.Subject} {
		if label = clean(label, 200); label != "" {
			return Person{claims.Subject, label}, nil
		}
	}
	return Person{claims.Subject, "?"}, nil
}

func decode(part string, into any) error {
	b, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

func (p *Provider) checkSignature(ctx context.Context, m *metadata, alg, kid, signed string, signature []byte) error {
	if alg != "RS256" && alg != "ES256" { // Above all not "none".
		return fmt.Errorf("it is signed with %q, but CompuFab knows only RS256 and ES256", clean(alg, 20))
	}
	sum := sha256.Sum256([]byte(signed))
	try := func(keys []key) (found, ok bool) {
		for _, k := range keys {
			if kid != "" && k.id != kid || k.alg != "" && k.alg != alg {
				continue
			}
			switch pub := k.public.(type) { // The key decides how, not the token.
			case *rsa.PublicKey:
				if alg == "RS256" {
					found, ok = true, ok || rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], signature) == nil
				}
			case *ecdsa.PublicKey:
				if alg == "ES256" && len(signature) == 64 {
					r, s := new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])
					found, ok = true, ok || ecdsa.Verify(pub, sum[:], r, s)
				}
			}
		}
		return found, ok
	}
	p.mu.Lock()
	keys := p.keys
	p.mu.Unlock()
	if _, ok := try(keys); ok {
		return nil
	}
	keys, err := p.fetchKeys(ctx, m) // Providers change them now and then.
	if err != nil {
		return err
	}
	switch found, ok := try(keys); {
	case ok:
		return nil
	case !found:
		return errors.New("it is signed with a key that the provider does not name")
	}
	return errors.New("its signature is wrong")
}

// clean makes text from elsewhere fit to show and to log.
func clean(s string, most int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?")))
	if r := []rune(s); len(r) > most {
		s = string(r[:most]) + "…"
	}
	return s
}
