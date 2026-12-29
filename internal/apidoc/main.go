// Command apidoc writes down what the API can do: as an OpenAPI document, which
// the server hands out, and as a page among the guides. Run it from the top of
// the source, after changing anything here or in package api:
//
//	go run ./internal/apidoc
//
// The types come from package api. What this package adds are the words and the
// examples. Its tests, and those of the server, notice what does not match.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"compufab/internal/api"
)

// Where the results go.
const (
	documentPath = "internal/server/openapi.json"
	pagePath     = "docs/api-reference.md"
)

func main() {
	if err := write("."); err != nil {
		fmt.Fprintln(os.Stderr, "apidoc:", err)
		os.Exit(1)
	}
}

func write(root string) error {
	files, err := build(root)
	if err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), content, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// build makes both files. The version is that of the newest release notes.
func build(root string) (map[string][]byte, error) {
	changes, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		return nil, err
	}
	m := regexp.MustCompile(`(?m)^## (\d+\.\d+\.\d+)$`).FindSubmatch(changes)
	if m == nil {
		return nil, fmt.Errorf("CHANGELOG.md has no version")
	}
	types, err := describe()
	if err != nil {
		return nil, err
	}
	doc, err := types.document(string(m[1]))
	if err != nil {
		return nil, err
	}
	text, err := types.page()
	return map[string][]byte{documentPath: doc, pagePath: text}, err
}

// object is a JSON object that keeps its order.
type object []member

type member struct {
	name  string
	value any
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		for j, v := range []any{m.name, m.value} {
			if j > 0 {
				b.WriteByte(':')
			}
			e := json.NewEncoder(&b)
			e.SetEscapeHTML(false)
			if err := e.Encode(v); err != nil {
				return nil, err
			}
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (o *object) set(name string, value any) { *o = append(*o, member{name, value}) }

// field is one field of a kind.
type field struct {
	name, about string
	of          reflect.Type
	must        bool
	values      []string
}

type described struct {
	kind
	fields []field
}

// types is everything that the API sends and gets.
type types struct {
	kinds  []*described
	byName map[string]*described
	inGo   map[string]string // The name here for each type in Go: when it is sent, after a "+".
}

var (
	line = regexp.MustCompile(`^(\w+)(\*?)(?: \{(.+?)\})?: (.+)$`)

	size, duration, moment = reflect.TypeFor[api.Bytes](), reflect.TypeFor[api.Duration](), reflect.TypeFor[time.Time]()
)

// describe matches the words with the types, and complains about any field
// without words, and any words without a field.
func describe() (*types, error) {
	t := &types{byName: map[string]*described{}, inGo: map[string]string{}}
	for _, k := range kinds {
		of := reflect.TypeOf(k.of)
		if k.name == "" {
			k.name = of.Name()
		}
		d := &described{kind: k}
		words := map[string][]string{}
		for l := range strings.Lines(strings.TrimSpace(k.words)) {
			m := line.FindStringSubmatch(strings.TrimSpace(l))
			if m == nil {
				return nil, fmt.Errorf("%s: cannot read %q", k.name, l)
			}
			words[m[1]] = m
			d.fields = append(d.fields, field{name: m[1], about: m[4], must: m[2] != ""})
			if m[3] != "" {
				d.fields[len(d.fields)-1].values = strings.Split(m[3], "|")
			}
		}
		real := map[string]bool{}
		for _, f := range flat(of) {
			name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			real[name] = true
			i := slices.IndexFunc(d.fields, func(x field) bool { return x.name == name })
			if i < 0 {
				if name == k.without {
					continue
				}
				return nil, fmt.Errorf("%s has no words about %s", k.name, name)
			}
			x := &d.fields[i]
			if x.of = f.Type; x.of.Kind() == reflect.Pointer {
				x.of = x.of.Elem()
			}
			if !k.sent {
				x.must = options != "omitempty"
			}
		}
		for name := range words {
			if !real[name] {
				return nil, fmt.Errorf("%s has no field %s", k.name, name)
			}
		}
		if t.byName[k.name] != nil {
			return nil, fmt.Errorf("there are two of %s", k.name)
		}
		t.kinds, t.byName[k.name] = append(t.kinds, d), d
		goName := of.Name()
		if k.sent {
			goName += "+"
		}
		t.inGo[goName] = k.name
	}
	return t, nil
}

// flat lists the fields of a struct as JSON has them, with those of embedded ones.
func flat(t reflect.Type) (out []reflect.StructField) {
	for i := range t.NumField() {
		if f := t.Field(i); f.Anonymous {
			for _, x := range flat(f.Type) {
				x.Index = append(slices.Clone(f.Index), x.Index...)
				out = append(out, x)
			}
		} else {
			out = append(out, f)
		}
	}
	return out
}

// nameOf returns what a struct or a type with certain values is called here.
func (t *types) nameOf(of reflect.Type, sent bool) (string, error) {
	for _, l := range lists {
		if reflect.TypeOf(l.of) == of {
			return l.name, nil
		}
	}
	if name := t.inGo[of.Name()+"+"]; sent && name != "" {
		return name, nil
	}
	if name := t.inGo[of.Name()]; name != "" {
		return name, nil
	}
	return "", fmt.Errorf("nothing describes %s", of)
}

// schema describes a type in the document.
func (t *types) schema(of reflect.Type, sent bool) (object, error) {
	switch of {
	case size:
		return object{{"type", "string"}, {"format", "size"}, {"example", "16GiB"}}, nil
	case duration:
		return object{{"type", "string"}, {"format", "span"}, {"example", "1h30m"}}, nil
	case moment:
		return object{{"type", "string"}, {"format", "date-time"}}, nil
	}
	if n, err := t.nameOf(of, sent); err == nil {
		return object{{"$ref", "#/components/schemas/" + n}}, nil
	}
	switch of.Kind() {
	case reflect.String:
		return object{{"type", "string"}}, nil
	case reflect.Bool:
		return object{{"type", "boolean"}}, nil
	case reflect.Int:
		return object{{"type", "integer"}}, nil
	case reflect.Int64:
		return object{{"type", "integer"}, {"format", "int64"}}, nil
	case reflect.Float64:
		return object{{"type", "number"}, {"format", "double"}}, nil
	case reflect.Slice:
		items, err := t.schema(of.Elem(), sent)
		return object{{"type", "array"}, {"items", items}}, err
	case reflect.Map:
		values, err := t.schema(of.Elem(), sent)
		return object{{"type", "object"}, {"additionalProperties", values}}, err
	}
	return nil, fmt.Errorf("nothing describes %s", of)
}

func (t *types) kindSchema(d *described) (object, error) {
	o := object{{"type", "object"}, {"description", d.about}}
	var must []string
	var properties object
	for _, f := range d.fields {
		s, err := t.schema(f.of, d.sent)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.name, err)
		}
		if s[0].name == "$ref" { // Nothing may stand next to it.
			s = object{{"allOf", []any{s}}}
		}
		if f.values != nil {
			s.set("enum", f.values)
		}
		s.set("description", f.about)
		properties.set(f.name, s)
		if f.must {
			must = append(must, f.name)
		}
	}
	if must != nil {
		o.set("required", must)
	}
	o.set("properties", properties)
	if d.sent {
		o.set("additionalProperties", false)
	}
	return o, nil
}

var segment = regexp.MustCompile(`([^/]+/)?\{(\w+)\}`)

// parameters are those in the path, in the query and in the header.
func (r *route) parameters() (out []object, err error) {
	_, path, _ := strings.Cut(r.at, " ")
	for _, m := range segment.FindAllStringSubmatch(path, -1) {
		x, ok := segments[m[0]]
		if !ok {
			if x, ok = segments["{"+m[2]+"}"]; !ok {
				return nil, fmt.Errorf("%s: nothing says what %s is", r.at, m[0])
			}
		}
		out = append(out, object{{"name", m[2]}, {"in", "path"}, {"required", true}, {"description", x.about},
			{"schema", object{{"type", "string"}}}, {"example", x.example}})
	}
	for _, q := range r.query {
		s := object{{"type", "string"}}
		if q.values == nil && reflect.TypeOf(q.example).Kind() != reflect.String {
			s = object{{"type", "integer"}, {"format", "int64"}}
		} else if q.values != nil {
			s.set("enum", q.values)
		}
		out = append(out, object{{"name", q.name}, {"in", "query"}, {"description", q.about}, {"schema", s}})
	}
	if r.once {
		out = append(out, object{{"name", "Idempotency-Key"}, {"in", "header"}, {"description", onceAbout}, {"schema", object{{"type", "string"}, {"maxLength", 200}}}},
			object{{"name", api.AssistantHeader}, {"in", "header"}, {"description", assistantAbout}, {"schema", object{{"type", "string"}, {"maxLength", 100}}}})
	}
	return out, nil
}

const assistantAbout = "The name of the AI assistant, if the request comes from one. The run then shows it."

const onceAbout = "Any text that you never use for another request, such as a random one. If you send the same request again with the same key, it does not start a second run."

func (r *route) status() int {
	switch {
	case r.ok != 0:
		return r.ok
	case r.out == nil && r.raw == "":
		return 204
	}
	return 200
}

// allFailures adds those that come from the kind of route.
func (r *route) allFailures() (out []failure) {
	if r.in != nil {
		out = append(out, failure{400, "Something in the request is wrong. `field` says what"})
	}
	out = append(out, r.fails...)
	slices.SortStableFunc(out, func(a, b failure) int { return a.status - b.status })
	return out
}

func (t *types) body(of any, sent bool) (object, error) {
	s, err := t.schema(reflect.TypeOf(of), sent)
	return object{{"application/json", object{{"schema", s}, {"example", t.example(of)}}}}, err
}

// example leaves out what need not be sent, which Go would write as null or "".
func (t *types) example(of any) any {
	v := reflect.ValueOf(of)
	if t.inGo[v.Type().Name()+"+"] == "" {
		return of
	}
	var o object
	for _, f := range flat(v.Type()) {
		if x := v.FieldByIndex(f.Index); !x.IsZero() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			o.set(name, x.Interface())
		}
	}
	return o
}

func (t *types) operation(g group, r *route) (object, error) {
	o := object{{"operationId", r.id}, {"tags", []string{g.name}}, {"summary", r.title}}
	about := r.about
	if r.who == admin {
		about = strings.TrimSpace("Only for administrators. " + about)
	}
	if about != "" {
		o.set("description", about)
	}
	if r.who == anyone {
		o.set("security", []any{})
	}
	ps, err := r.parameters()
	if err != nil {
		return nil, err
	} else if ps != nil {
		o.set("parameters", ps)
	}
	if r.in != nil {
		b, err := t.body(r.in, true)
		if err != nil {
			return nil, err
		}
		o.set("requestBody", object{{"required", true}, {"content", b}})
	} else if r.tar != "" {
		o.set("requestBody", object{{"required", true}, {"description", "A tar archive with " + r.tar + "."},
			{"content", object{{"application/x-tar", object{{"schema", object{{"type", "string"}, {"format", "binary"}}}}}}}})
	}
	answer := object{{"description", "Done"}}
	switch {
	case r.raw != "":
		s := object{{"type", "string"}, {"format", "binary"}}
		if r.raw == "text/plain" {
			s = s[:1]
		} else if r.raw == "application/json" {
			s = object{{"type", "object"}}
		}
		c := object{{"schema", s}}
		if r.out != nil {
			c.set("example", r.out)
		}
		answer.set("content", object{{r.raw, c}})
	case r.out != nil:
		b, err := t.body(r.out, false)
		if err != nil {
			return nil, err
		}
		answer.set("content", b)
	}
	answers := object{}
	if r.and != nil && r.and.status < r.status() {
		b, err := t.body(r.and.out, false)
		if err != nil {
			return nil, err
		}
		answers.set(fmt.Sprint(r.and.status), object{{"description", r.and.when}, {"content", b}})
	}
	answers.set(fmt.Sprint(r.status()), answer)
	if strings.HasPrefix(r.raw, "application/octet") {
		answers.set("206", object{{"description", "The part that was asked for"}, {"content", object{{r.raw, object{{"schema", object{{"type", "string"}, {"format", "binary"}}}}}}}})
	}
	if r.who != anyone {
		answers.set("401", object{{"$ref", "#/components/responses/SignInFirst"}})
	}
	if r.who == admin {
		answers.set("403", object{{"$ref", "#/components/responses/AdministratorsOnly"}})
	}
	for _, f := range r.allFailures() {
		text := f.when
		if i := slices.IndexFunc(answers, func(m member) bool { return m.name == fmt.Sprint(f.status) }); i >= 0 {
			(answers[i].value.(object))[0].value = answers[i].value.(object)[0].value.(string) + ". Or: " + text
			continue
		}
		answers.set(fmt.Sprint(f.status), failed(text))
	}
	slices.SortFunc(answers, func(a, b member) int { return strings.Compare(a.name, b.name) })
	o.set("responses", answers)
	return o, nil
}

func failed(why string) object {
	return object{{"description", why}, {"content", object{{"application/json", object{{"schema", object{{"$ref", "#/components/schemas/Error"}}}}}}}}
}

const intro = `Everything that the portal and the command line do goes through this API, so other programs can do it too.

Send a token in the header "Authorization: Bearer TOKEN". People make one in the portal, under their name.

- Sizes are text such as "512MiB" or "1.5GiB", in powers of 1024. The format is called "size" here.
- Lengths of time are text such as "90m" or "1h30m". The format is called "span" here.
- Moments are in UTC, such as "2026-03-02T09:15:02Z".
- A request with a field that is not listed here is refused. Answers can get new fields at any time, so ignore those that you do not know.
- Every failure has a status of 400 or above, and says in "error" what is wrong.

The guide is at https://robert-mcdermott.github.io/compufab/api.html`

// document is the whole OpenAPI document. It has the form of OpenAPI 3.0,
// because more programs understand that than any later one.
func (t *types) document(version string) ([]byte, error) {
	var tags []object
	var paths object
	for _, g := range groups {
		tag := object{{"name", g.name}}
		if g.about != "" {
			tag.set("description", g.about)
		}
		tags = append(tags, tag)
		for _, r := range g.routes {
			method, path, _ := strings.Cut(r.at, " ")
			op, err := t.operation(g, &r)
			if err != nil {
				return nil, err
			}
			i := slices.IndexFunc(paths, func(m member) bool { return m.name == path })
			if i < 0 {
				i = len(paths)
				paths.set(path, object{})
			}
			paths[i].value = append(paths[i].value.(object), member{strings.ToLower(method), op})
		}
	}
	var schemas object
	for _, d := range t.kinds {
		s, err := t.kindSchema(d)
		if err != nil {
			return nil, err
		}
		schemas.set(d.name, s)
	}
	for _, l := range lists {
		var values, words []string
		for _, v := range l.values {
			values, words = append(values, v[0]), append(words, fmt.Sprintf("- %s: %s.", v[0], v[1]))
		}
		schemas.set(l.name, object{{"type", "string"}, {"description", l.about + "\n\n" + strings.Join(words, "\n")}, {"enum", values}})
	}
	compact, err := json.Marshal(object{
		{"openapi", "3.0.3"},
		{"info", object{{"title", "CompuFab"}, {"version", version}, {"description", intro},
			{"license", object{{"name", "Apache 2.0"}, {"url", "https://www.apache.org/licenses/LICENSE-2.0"}}}}},
		{"servers", []object{{{"url", "/api/v1"}, {"description", "The server that this document comes from"}},
			{{"url", "https://{server}/api/v1"}, {"description", "Any server"},
				{"variables", object{{"server", object{{"default", "fab.example.org:8443"}, {"description", "Its name and port"}}}}}}}},
		{"security", []object{{{"token", []string{}}}}},
		{"tags", tags},
		{"paths", paths},
		{"components", object{
			{"securitySchemes", object{{"token", object{{"type", "http"}, {"scheme", "bearer"}, {"description", "A token from the portal, or from POST /sign-in."}}}}},
			{"responses", object{
				{"SignInFirst", failed("The token is missing, wrong or expired")},
				{"AdministratorsOnly", failed("Only an administrator can do this")},
			}},
			{"schemas", schemas},
		}},
	})
	if err != nil {
		return nil, err
	}
	// Go writes < and > in a way that is safe within a web page, which this is not.
	for from, to := range map[string]string{`\u003c`: "<", `\u003e`: ">", `\u0026`: "&"} {
		compact = bytes.ReplaceAll(compact, []byte(from), []byte(to))
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}
