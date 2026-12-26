// Package oidctest is a sign-in provider for tests. It insists on what the
// standard asks for, can imitate Microsoft Entra ID, and can misbehave.
package oidctest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	Client = "11111111-2222-3333-4444-555555555555"
	Secret = "a~secret.with+odd/characters%&="
	Tenant = "99999999-8888-7777-6666-000000000000"
)

// StandIn plays the provider. Change its fields only with Set.
type StandIn struct {
	URL, Issuer string
	HTTP        *http.Client // Trusts its certificate.

	mu sync.Mutex
	Settings
	keys  []*signer
	codes map[string]grant
	asked map[string]int
}

type Settings struct {
	// Who signs in: what the ID token says about them.
	Who map[string]any
	// Refuse makes it send people back with this error.
	Refuse string
	// Spoil changes an ID token before it is signed, and Forge afterwards.
	Spoil func(head, claims map[string]any)
	Forge func(token string) string
	// Metadata changes what it says about itself.
	Metadata func(map[string]any)
	// Broken makes it answer everything but the sign-in page like this.
	Broken http.HandlerFunc
	Secret string
	EC     bool // Sign with ES256.
	Hidden bool // Do not publish the newest key.
}

type signer struct {
	id  string
	rsa *rsa.PrivateKey
	ec  *ecdsa.PrivateKey
}

type grant struct{ redirect, nonce, challenge string }

// New starts one. With entra, it has the ways of Microsoft Entra ID.
func New(t testing.TB, entra bool) *StandIn {
	x := &StandIn{codes: map[string]grant{}, asked: map[string]int{}, Settings: Settings{Secret: Secret}}
	mux := http.NewServeMux()
	base := "/realms/lab"
	if entra {
		base = "/" + Tenant
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		x.asked[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]++
		broken := x.Broken
		x.mu.Unlock()
		if broken != nil && !strings.HasSuffix(r.URL.Path, "/authorize") {
			broken(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	x.URL, x.HTTP, x.Issuer = srv.URL, srv.Client(), srv.URL+base
	meta := func(address, issuer string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			m := map[string]any{
				"issuer": issuer, "authorization_endpoint": address + "/authorize", "token_endpoint": address + "/token", "jwks_uri": address + "/keys",
				"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"RS256", "ES256"},
				"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"}, "code_challenge_methods_supported": []string{"S256"},
			}
			if entra { // It does not mention PKCE.
				delete(m, "code_challenge_methods_supported")
				m["subject_types_supported"], m["id_token_signing_alg_values_supported"] = []string{"pairwise"}, []string{"RS256"}
			}
			x.mu.Lock()
			defer x.mu.Unlock()
			if x.Metadata != nil {
				x.Metadata(m)
			}
			answer(w, 200, m)
		}
	}
	if entra {
		x.Issuer += "/v2.0"
		mux.HandleFunc("GET "+base+"/v2.0/.well-known/openid-configuration", meta(srv.URL+base, x.Issuer))
		mux.HandleFunc("GET /common/v2.0/.well-known/openid-configuration", meta(srv.URL+"/common", srv.URL+"/{tenantid}/v2.0"))
	} else {
		mux.HandleFunc("GET "+base+"/.well-known/openid-configuration", meta(srv.URL+base, x.Issuer))
	}
	mux.HandleFunc("GET "+base+"/authorize", x.authorize(entra))
	mux.HandleFunc("POST "+base+"/token", x.token(entra))
	mux.HandleFunc("GET "+base+"/keys", x.publish(entra))
	x.Rotate()
	x.Set(func(s *Settings) {
		s.Who = map[string]any{"sub": "sub-ann", "preferred_username": "Ann@Example.org", "name": "Ann Lee"}
	})
	return x
}

func (x *StandIn) Set(change func(*Settings)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	change(&x.Settings)
}

// Asked is how often an address with this last part was used.
func (x *StandIn) Asked(last string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.asked[last]
}

// Rotate makes it sign with a new key. The old one stays published.
func (x *StandIn) Rotate() {
	r, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	e, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.keys = append(x.keys, &signer{rand.Text(), r, e})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// authorize is the sign-in page. Whoever comes is already signed in.
func (x *StandIn) authorize(entra bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		back, err := url.Parse(q.Get("redirect_uri"))
		switch { // Mistakes that a provider shows itself, instead of sending people back.
		case q.Get("client_id") != Client:
			http.Error(w, "unknown client", 400)
			return
		case err != nil || back.Scheme != "https" || back.Path != "/sign-in/callback":
			http.Error(w, "this redirect address is not registered", 400)
			return
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		out := url.Values{"state": {q.Get("state")}}
		switch {
		case x.Refuse != "":
			out.Set("error", x.Refuse)
			out.Set("error_description", "AADSTS65004: The person did not agree.\r\nTrace ID: 1")
		case q.Get("response_type") != "code" || !strings.Contains(" "+q.Get("scope")+" ", " openid ") || q.Get("code_challenge_method") != "S256" ||
			len(q.Get("code_challenge")) != 43 || q.Get("nonce") == "" || q.Get("state") == "":
			out.Set("error", "invalid_request")
		default:
			code := rand.Text()
			x.codes[code] = grant{q.Get("redirect_uri"), q.Get("nonce"), q.Get("code_challenge")}
			out.Set("code", code)
			out.Set("session_state", "whatever")
			if !entra {
				out.Set("iss", x.Issuer)
			}
		}
		back.RawQuery = out.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	}
}

func (x *StandIn) token(entra bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		no := func(status int, code, description string) {
			answer(w, status, map[string]any{"error": code, "error_description": description, "error_codes": []int{7000215}})
		}
		id, secret := r.PostFormValue("client_id"), r.PostFormValue("client_secret")
		if u, p, ok := r.BasicAuth(); ok {
			if secret != "" {
				no(400, "invalid_request", "the client proves itself in two ways")
				return
			}
			id, _ = url.QueryUnescape(u)
			secret, _ = url.QueryUnescape(p)
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		if id != Client || secret != x.Secret {
			no(401, "invalid_client", "AADSTS7000215: Invalid client secret provided.\r\nTrace ID: 1")
			return
		}
		g, ok := x.codes[r.PostFormValue("code")]
		delete(x.codes, r.PostFormValue("code")) // Each works once.
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if !ok || r.PostFormValue("grant_type") != "authorization_code" || r.PostFormValue("redirect_uri") != g.redirect ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			no(400, "invalid_grant", "the code, its verifier or the redirect address is wrong")
			return
		}
		now := time.Now().Unix()
		k := x.keys[len(x.keys)-1]
		head := map[string]any{"typ": "JWT", "alg": "RS256", "kid": k.id}
		if x.EC {
			head["alg"] = "ES256"
		}
		claims := map[string]any{"iss": x.Issuer, "aud": Client, "iat": now, "exp": now + 3600, "nonce": g.nonce}
		if entra {
			maps.Copy(claims, map[string]any{"nbf": now, "ver": "2.0", "tid": Tenant, "oid": "00000000-0000-0000-0000-00000000000a", "aio": "x", "rh": "x", "uti": "x"})
		} else {
			maps.Copy(claims, map[string]any{"azp": Client, "typ": "ID", "auth_time": now, "email_verified": false})
		}
		maps.Copy(claims, x.Who)
		if x.Spoil != nil {
			x.Spoil(head, claims)
		}
		token := k.sign(head, claims)
		if x.Forge != nil {
			token = x.Forge(token)
		}
		answer(w, 200, map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": "not for us", "scope": "openid", "id_token": token})
	}
}

func (k *signer) sign(head, claims map[string]any) string {
	part := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	text := part(head) + "." + part(claims)
	sum := sha256.Sum256([]byte(text))
	var signature []byte
	switch head["alg"] {
	case "ES256":
		r, s, err := ecdsa.Sign(rand.Reader, k.ec, sum[:])
		if err != nil {
			panic(err)
		}
		signature = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	case "RS256":
		var err error
		if signature, err = rsa.SignPKCS1v15(rand.Reader, k.rsa, crypto.SHA256, sum[:]); err != nil {
			panic(err)
		}
	}
	return text + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (x *StandIn) publish(entra bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		x.mu.Lock()
		defer x.mu.Unlock()
		keys := []map[string]any{{"kty": "OKP", "kid": "strange", "crv": "Ed25519", "x": "AAAA"}, {"kty": "RSA", "kid": "short", "use": "sig", "n": "AQAB", "e": "AQAB"}}
		for i, k := range x.keys {
			if x.Hidden && i == len(x.keys)-1 {
				continue
			}
			r := map[string]any{"kty": "RSA", "use": "sig", "kid": k.id, "n": b64(k.rsa.N.Bytes()), "e": b64(big.NewInt(int64(k.rsa.E)).Bytes())}
			if entra { // It does not say what a key is for, but whose.
				r["issuer"] = x.Issuer
				keys = append(keys, r)
				continue
			}
			r["alg"] = "RS256"
			p, err := k.ec.PublicKey.Bytes()
			if err != nil {
				panic(err)
			}
			keys = append(keys, r, map[string]any{"kty": "EC", "use": "sig", "alg": "ES256", "crv": "P-256", "kid": k.id, "x": b64(p[1:33]), "y": b64(p[33:])},
				map[string]any{"kty": "RSA", "use": "enc", "alg": "RSA-OAEP", "kid": "enc-" + k.id, "n": r["n"], "e": r["e"]})
		}
		answer(w, 200, map[string]any{"keys": keys})
	}
}

// Visit does what a browser does at the provider: it follows the address there
// and returns the one it is sent back to.
func (x *StandIn) Visit(address string) (*url.URL, error) {
	hc := *x.HTTP
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := hc.Get(address)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		return nil, fmt.Errorf("the provider answers %s", resp.Status)
	}
	return resp.Location()
}
