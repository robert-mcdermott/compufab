package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"compufab/internal/api"
)

// This file compares openapi.json with what the server really does. Every
// request that any test makes is checked, and its answer too.

// schema is the part of JSON Schema that the document uses.
type schema struct {
	Ref        string `json:"$ref"`
	AllOf      []schema
	Type       string
	Format     string
	Enum       []string
	Required   []string
	Properties map[string]schema
	Items      *schema
	Additional json.RawMessage `json:"additionalProperties"`
}

type content map[string]struct {
	Schema  schema
	Example any
}

type operation struct {
	OperationID string
	Security    *[]any
	Parameters  []struct {
		Name, In string
		Schema   schema
	}
	RequestBody struct{ Content content }
	Responses   map[string]struct {
		Ref     string `json:"$ref"`
		Content content
	}
}

var document struct {
	Paths      map[string]map[string]operation
	Components struct {
		Schemas   map[string]schema
		Responses map[string]struct{ Content content }
	}
}

// documented finds the operation that a request belongs to.
var documented = func() *http.ServeMux {
	if err := json.Unmarshal(openAPI, &document); err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	for path, methods := range document.Paths {
		for method := range methods {
			mux.Handle(strings.ToUpper(method)+" /api/v1"+withSlashes.Replace(path), http.NotFoundHandler())
		}
	}
	return mux
}()

// withSlashes marks the parts of a path that can have slashes, as the server does.
var withSlashes = strings.NewReplacer("{path}", "{path...}", "{registry}", "{registry...}")

func operationFor(pattern string) operation {
	method, path, _ := strings.Cut(pattern, " /api/v1")
	return document.Paths[strings.Replace(path, "...", "", 1)][strings.ToLower(method)]
}

// check compares a value with a schema. It is stricter than JSON Schema: what
// the document does not mention must not be there. In one way it is not: the
// server takes 0 for a missing limit, but the document wants all of them, so
// that nobody removes one without noticing.
func (s schema) check(at string, v any) error {
	if s.Ref != "" {
		name := strings.TrimPrefix(s.Ref, "#/components/schemas/")
		x, ok := document.Components.Schemas[name]
		if !ok {
			return fmt.Errorf("%s: there is no schema %s", at, name)
		}
		return x.check(at, v)
	}
	for _, x := range s.AllOf {
		if err := x.check(at, v); err != nil {
			return err
		}
	}
	if s.AllOf != nil {
		return nil
	}
	wrong := fmt.Errorf("%s: %#v is not of type %s %s", at, v, s.Type, s.Format)
	switch x := v.(type) {
	case string:
		if s.Type != "string" || s.Enum != nil && !slices.Contains(s.Enum, x) {
			return wrong
		}
		var err error
		switch s.Format {
		case "size":
			_, err = api.ParseBytes(x)
		case "span":
			_, err = time.ParseDuration(x)
		case "date-time":
			_, err = time.Parse(time.RFC3339, x)
		}
		if err != nil {
			return wrong
		}
	case bool:
		if s.Type != "boolean" {
			return wrong
		}
	case float64:
		if s.Type != "number" && (s.Type != "integer" || x != float64(int64(x))) {
			return wrong
		}
	case []any:
		if s.Type != "array" {
			return wrong
		}
		for i, y := range x {
			if err := s.Items.check(fmt.Sprintf("%s[%d]", at, i), y); err != nil {
				return err
			}
		}
	case map[string]any:
		if s.Type != "object" {
			return wrong
		}
		lenient := strings.HasPrefix(at, "the request") && string(s.Additional) != "false"
		for _, name := range s.Required {
			if _, ok := x[name]; !ok && !lenient {
				return fmt.Errorf("%s: %s is missing", at, name)
			}
		}
		for name, y := range x {
			p, ok := s.Properties[name]
			if !ok && (s.Properties != nil || json.Unmarshal(s.Additional, &p) != nil) {
				return fmt.Errorf("%s: %s is not in the document", at, name)
			}
			if err := p.check(at+"."+name, y); err != nil {
				return err
			}
		}
	default:
		return wrong
	}
	return nil
}

// withoutNulls drops what Go writes for empty fields of a request. The server
// takes it for nothing.
func withoutNulls(v any) any {
	if m, ok := v.(map[string]any); ok {
		maps.DeleteFunc(m, func(_ string, x any) bool { return x == nil || x == "" })
	}
	return v
}

// compare says how a request and its answer differ from the document.
func compare(req *http.Request, sent []byte, status int, kind string, got []byte) error {
	_, pattern := documented.Handler(req)
	if pattern == "" {
		return nil // TestDocumentIsComplete knows which routes are left out.
	}
	op := operationFor(pattern)
	if status == 500 || status == 403 && req.Header.Get("Cookie")+req.Header.Get("Sec-Fetch-Site") != "" { // Only browsers get that from others than administrators.
		return nil
	}
	answer, ok := op.Responses[fmt.Sprint(status)]
	if !ok {
		return fmt.Errorf("the status %d is not in the document. The answer was %s", status, got)
	}
	if name, ok := strings.CutPrefix(answer.Ref, "#/components/responses/"); ok {
		answer.Content = document.Components.Responses[name].Content
	}
	want, ok := answer.Content[strings.TrimSuffix(kind, "; charset=utf-8")]
	if !ok && (len(answer.Content) > 0 || len(got) > 0) {
		return fmt.Errorf("an answer %d of the type %q is not in the document", status, kind)
	}
	if kind == "application/json" && !strings.HasSuffix(pattern, "/openapi.json") {
		var v any
		if err := json.Unmarshal(got, &v); err != nil {
			return err
		} else if err := want.Schema.check("the answer", v); err != nil {
			return err
		}
	}
	if status >= 400 {
		return nil
	}
	for name := range req.URL.Query() {
		if !slices.ContainsFunc(op.Parameters, func(p struct {
			Name, In string
			Schema   schema
		}) bool {
			return p.In == "query" && p.Name == name
		}) {
			return fmt.Errorf("the parameter %s is not in the document", name)
		}
	}
	if body, ok := op.RequestBody.Content["application/json"]; ok {
		var v any
		if err := json.Unmarshal(sent, &v); err != nil {
			return err
		}
		return body.Schema.check("the request", withoutNulls(v))
	}
	return nil
}

// checked is how all tests reach the server.
type checked struct {
	*http.Transport
	t *testing.T
}

func (c checked) RoundTrip(req *http.Request) (*http.Response, error) {
	var sent []byte
	if req.GetBody != nil {
		if b, err := req.GetBody(); err == nil {
			sent, _ = io.ReadAll(b)
		}
	}
	resp, err := c.Transport.RoundTrip(req)
	if err != nil || !strings.HasPrefix(req.URL.Path, "/api/v1/") {
		return resp, err
	}
	var got []byte
	kind := resp.Header.Get("Content-Type")
	if kind == "application/json" {
		if got, err = io.ReadAll(resp.Body); err != nil {
			return resp, err
		}
		resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(got))
	}
	if _, pattern := documented.Handler(req); pattern != "" {
		seen.Store(fmt.Sprint(pattern, " ", resp.StatusCode), true)
	}
	if err := compare(req, sent, resp.StatusCode, kind, got); err != nil {
		c.t.Errorf("%s %s does not match openapi.json: %v", req.Method, req.URL.Path, err)
	}
	return resp, nil
}

// seen has every operation and status that some test got.
var seen sync.Map

// unseen lists what the document has and no test got.
func unseen() (out []string) {
	for path, methods := range document.Paths {
		for method, op := range methods {
			for status := range op.Responses {
				x := strings.ToUpper(method) + " /api/v1" + withSlashes.Replace(path) + " " + status
				if _, ok := seen.Load(x); !ok {
					out = append(out, x)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// left are the routes that the document leaves out, because other programs
// have no use for them.
var left = map[string]string{
	"POST /api/v1/enroll":            "only for agents",
	"POST /api/v1/sign-in/elsewhere": "only for the portal",
	"POST /api/v1/sign-out":          "only for the portal",
	"POST /api/v1/me/connection":     "only for the portal",
	"PUT /api/v1/me/connection":      "only for the portal",
	"DELETE /api/v1/me/connection":   "only for the portal",
}

func TestDocumentIsComplete(t *testing.T) {
	source, err := os.ReadFile("api.go")
	if err != nil {
		t.Fatal(err)
	}
	here := map[string]bool{}
	for _, m := range regexp.MustCompile(`\b(open|handle|admin)\("(\w+ /api/v1/[^"]+)"`).FindAllStringSubmatch(string(source), -1) {
		who, route := m[1], m[2]
		here[route] = true
		op := operationFor(route)
		if why := left[route]; (why == "") != (op.OperationID != "") {
			t.Errorf("%s is in openapi.json: %v, but it should be left out: %q", route, op.OperationID != "", why)
			continue
		} else if why != "" {
			continue
		}
		if free := op.Security != nil && len(*op.Security) == 0; free != (who == "open") {
			t.Errorf("%s: the document says that it needs no sign-in: %v, but it is made with %s", route, free, who)
		}
		if admin := strings.HasSuffix(op.Responses["403"].Ref, "/AdministratorsOnly"); admin != (who == "admin") {
			t.Errorf("%s: the document says that it is for administrators: %v, but it is made with %s", route, admin, who)
		}
	}
	for path, methods := range document.Paths {
		for method := range methods {
			if route := strings.ToUpper(method) + " /api/v1" + withSlashes.Replace(path); !here[route] {
				t.Errorf("openapi.json has %s, but the server does not", route)
			}
		}
	}
	if len(here) < 50 {
		t.Errorf("found only %d routes in api.go", len(here))
	}
}

// TestDocumentedAnswers gets the answers that no other test does. TestMain
// makes sure that none is left.
func TestDocumentedAnswers(t *testing.T) {
	w := newWorld(t, withPorts(1)).up()
	status, b := w.call("GET", "/openapi.json", nil, "Authorization", "")
	if status != 200 || !bytes.Equal(b, openAPI) {
		t.Fatal(status, len(b))
	}
	w.must("POST", "/users", api.NewUser{Name: "ann", Role: api.Member}, 201, nil)

	// Nobody gets in without a token.
	for path, methods := range document.Paths {
		for method, op := range methods {
			if op.Security == nil {
				w.must(strings.ToUpper(method), regexp.MustCompile(`\{\w+\}`).ReplaceAllString(path, "x"), nil, 401, nil, "Authorization", "Bearer x")
			}
		}
	}

	// Things that do not exist.
	gone := []struct {
		method, path string
		body         any
	}{
		{"DELETE", "/me/tokens/x", nil}, {"DELETE", "/nodes/x", nil}, {"POST", "/nodes/x/resume", nil},
		{"PUT", "/projects/default/members/x", nil}, {"DELETE", "/projects/x/members/admin", nil}, {"PUT", "/projects/x/quota", api.Quota{}},
		{"GET", "/runs/x/outputs.tar", nil}, {"GET", "/templates/x", nil}, {"POST", "/projects/x/apps", api.Launch{Template: "jupyterlab"}},
		{"PATCH", "/users/x", api.UserChange{Disabled: new(bool)}}, {"POST", "/users/x/code", nil},
		{"POST", "/runs/x/extend", nil}, {"POST", "/runs/x/lock", nil}, {"POST", "/runs/x/unlock", nil},
	}
	for _, x := range gone {
		w.must(x.method, x.path, x.body, 404, nil)
	}

	// Things that make no sense.
	w.must("GET", "/audit?before=x", nil, 400, nil)
	w.must("GET", "/runs?state=x", nil, 400, nil)
	w.must("POST", "/me/tokens", api.NewToken{}, 400, nil)
	w.must("POST", "/sign-in", `{"name":"ann"}`, 400, nil)
	w.must("POST", "/users", api.NewUser{Name: "Ann"}, 400, nil)
	w.must("POST", "/users", api.NewUser{Name: "ann", Role: api.Member}, 409, nil)

	// What a program does with tokens and projects.
	var made, mine api.Token
	w.must("POST", "/me/tokens", api.NewToken{Name: "script"}, 201, &made)
	var tokens []api.Token
	w.must("GET", "/me/tokens", nil, 200, &tokens, "Authorization", "Bearer "+made.Token)
	for _, x := range tokens {
		if x.Name == "script" {
			mine = x
		}
	}
	if mine.ID != made.ID || mine.Token != "" || mine.LastUsed == nil {
		t.Fatalf("%+v", tokens)
	}
	w.must("DELETE", "/me/tokens/"+made.ID, nil, 204, nil)
	w.must("GET", "/whoami", nil, 401, nil, "Authorization", "Bearer "+made.Token)
	w.must("PUT", "/projects/default/members/ann", nil, 204, nil)
	var info api.ServerInfo
	if w.must("GET", "/server", nil, 200, &info); info.Fingerprint != w.srv.ca.Fingerprint() {
		t.Fatalf("%+v", info)
	}

	// Files, before and after they are there.
	r := w.submit(script("write:sub/a b.txt=hello", "wait:files"))
	w.until(r.ID, api.Running)
	w.must("GET", "/runs/"+r.ID+"/outputs", nil, 409, nil)
	w.must("GET", "/runs/"+r.ID+"/outputs.tar", nil, 409, nil)
	w.must("GET", "/runs/"+r.ID+"/outputs/sub/a%20b.txt", nil, 409, nil)
	w.rt.release("files")
	w.until(r.ID, api.Succeeded)
	w.eventually("the outputs", func() bool { r = w.get(r.ID); return r.Outputs != nil && r.Outputs.State == "ready" })
	for _, path := range []string{"sub/a%20b.txt", "sub%2Fa%20b.txt"} {
		if status, b := w.call("GET", "/runs/"+r.ID+"/outputs/"+path, nil); status != 200 || string(b) != "hello" {
			t.Fatal(path, status, string(b))
		}
	}
	w.must("GET", "/runs/"+r.ID+"/outputs.tar", nil, 206, nil, "Range", "bytes=0-9")
	w.must("POST", "/runs/"+r.ID+"/unlock", nil, 409, nil)

	// The same app twice, but only once.
	w.must("PUT", "/templates/web", webApp(api.Template{}), 200, nil)
	var first, second api.Run
	w.must("POST", "/projects/default/apps", api.Launch{Template: "web"}, 201, &first, "Idempotency-Key", "k")
	if w.must("POST", "/projects/default/apps", api.Launch{Template: "web"}, 200, &second, "Idempotency-Key", "k"); first.ID != second.ID {
		t.Fatal(first.ID, second.ID)
	}

	// Too much of something. The machine must not take any of it.
	w.must("POST", "/nodes/node-1/drain", nil, 204, nil)
	if _, err := w.srv.store.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO runs(id, project_id, user_id, spec, state, created_at) SELECT 'many' || i, project_id, user_id, spec, 'queued', created_at
		FROM n, runs WHERE runs.id = ?`, maxQueued, r.ID); err != nil {
		t.Fatal(err)
	}
	w.must("POST", "/projects/default/runs", api.RunSpec{Image: "img"}, 429, nil)
	w.must("POST", "/projects/default/apps", api.Launch{Template: "web"}, 429, nil)
	b2 := w.signIn("ann")
	set := func(current string) int {
		status, _ := b2.api("POST", "/me/password", fmt.Sprintf(`{"current":%q,"new":"correct horse battery"}`, current), "Sec-Fetch-Site", "same-origin")
		return status
	}
	if status := set(""); status != 204 {
		t.Fatal(status)
	}
	for range maxFails {
		w.srv.signIns.failed("ann", "127.0.0.1")
	}
	if status := set("guess"); status != 429 {
		t.Fatal(status)
	}
}
