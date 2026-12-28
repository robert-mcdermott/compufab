package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode"
)

// This file writes the page for people.

const pageIntro = `# API reference

Everything that a program can ask a CompuFab server for. [The API](api.md) shows how to begin, with examples to try. The same
in a form for programs is the [OpenAPI document](https://robert-mcdermott.github.io/compufab/openapi.json), which every server
also has at ` + "`/api/v1/openapi.json`" + `. This page is written by a program, from the same source.

Almost all requests need a token, in the header ` + "`Authorization: Bearer TOKEN`" + `. What goes wrong is always told
[in the same way](#error).
`

const typesIntro = `
## Types

What is sent, and what comes back. In what is sent, a field that is not listed is refused. Answers leave out optional fields
that have nothing to say, and can get new ones with an update.

| Type | |
|---|---|
| ` + "`size`" + ` | Text such as ` + "`512MiB` or `1.5GiB`" + `, in powers of 1024 |
| ` + "`span`" + ` | A length of time, as text such as ` + "`90m` or `1h30m`" + ` |
| ` + "`time`" + ` | A moment in UTC, as text such as ` + "`2026-03-02T09:15:02Z`" + ` |
`

// slug names a heading as GitHub does.
func slug(heading string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == ' ':
			return '-'
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			return unicode.ToLower(r)
		}
		return -1
	}, heading)
}

// words are what a line may end after. A link is one.
var words = regexp.MustCompile(`(?:\[[^\]]*\]\([^)]*\)|\S)+`)

type page struct {
	strings.Builder
	used map[string]bool
	err  error
}

func (p *page) heading(level int, text string) {
	if s := slug(text); p.used[s] {
		p.err = fmt.Errorf("two headings are called %q", text)
	} else {
		p.used[s] = true
	}
	fmt.Fprintf(p, "\n%s %s\n", strings.Repeat("#", level), text)
}

// text writes a paragraph in lines of at most 128 characters.
func (p *page) text(s string) {
	p.WriteByte('\n')
	n := 0
	for i, w := range words.FindAllString(s, -1) {
		if i > 0 && n+1+len(w) > 128 {
			p.WriteByte('\n')
			n = 0
		} else if i > 0 {
			p.WriteByte(' ')
			n++
		}
		p.WriteString(w)
		n += len(w)
	}
	p.WriteByte('\n')
}

func (p *page) table(head string, rows [][]string) {
	fmt.Fprintf(p, "\n%s\n|%s\n", head, strings.Repeat("---|", strings.Count(head, "|")-1))
	for _, r := range rows {
		fmt.Fprintf(p, "| %s |\n", strings.Join(r, " | "))
	}
}

func (p *page) example(v any) {
	var b, out bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		p.err = err
	}
	json.Indent(&out, b.Bytes(), "", "  ")
	fmt.Fprintf(p, "\n```json\n%s\n```\n", short(strings.TrimSpace(out.String())))
}

// short puts small lists and objects on one line.
func short(s string) string {
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`\{[^{}\[\]]*\}`), regexp.MustCompile(`\[[^\[\]]*\]`), regexp.MustCompile(`\{[^{}]*\}`)} {
		s = re.ReplaceAllStringFunc(s, func(x string) string {
			one := regexp.MustCompile(`\n\s*`).ReplaceAllString(x, " ")
			one = strings.NewReplacer("{ ", "{", " }", "}", "[ ", "[", " ]", "]").Replace(one)
			if len(one) > 96 {
				return x
			}
			return one
		})
	}
	return s
}

// typed writes a type as people read it, with a link if it is described.
func (t *types) typed(of reflect.Type, sent bool) string {
	switch of {
	case size:
		return "`size`"
	case duration:
		return "`span`"
	case moment:
		return "`time`"
	}
	if n, err := t.nameOf(of, sent); err == nil {
		return "[" + n + "](#" + slug(n) + ")"
	}
	switch of.Kind() {
	case reflect.Slice:
		return "list of " + t.typed(of.Elem(), sent)
	case reflect.Map:
		return "object of " + t.typed(of.Elem(), sent)
	case reflect.Bool:
		return "`boolean`"
	case reflect.Int, reflect.Int64:
		return "`integer`"
	case reflect.Float64:
		return "`number`"
	}
	return "`string`"
}

func (t *types) page() ([]byte, error) {
	p := &page{used: map[string]bool{}}
	p.WriteString(pageIntro)
	for _, g := range groups {
		var links []string
		for _, r := range g.routes {
			links = append(links, fmt.Sprintf("[%s](#%s)", r.title, slug(r.title)))
		}
		p.text("**" + g.name + ":** " + strings.Join(links, ", "))
	}
	for _, g := range groups {
		p.heading(2, g.name)
		if g.about != "" {
			p.text(g.about)
		}
		for _, r := range g.routes {
			t.routeOnPage(p, &r)
		}
	}
	p.WriteString(typesIntro)
	for _, d := range t.kinds {
		p.heading(3, d.name)
		p.text(d.about)
		var rows [][]string
		for _, f := range d.fields {
			about, what := f.about, t.typed(f.of, d.sent)
			if f.values != nil {
				about += " One of `" + strings.Join(f.values, "`, `") + "`."
			}
			if !f.must {
				what += ", optional"
			}
			rows = append(rows, []string{"`" + f.name + "`", what, about})
		}
		p.table("| Field | Type | |", rows)
		p.example(t.example(d.of))
	}
	for _, l := range lists {
		p.heading(3, l.name)
		p.text(l.about)
		var rows [][]string
		for _, v := range l.values {
			rows = append(rows, []string{"`" + v[0] + "`", v[1]})
		}
		p.table("| Value | |", rows)
	}
	return []byte(p.String()), p.err
}

func (t *types) routeOnPage(p *page, r *route) {
	p.heading(3, r.title)
	method, path, _ := strings.Cut(r.at, " ")
	fmt.Fprintf(p, "\n```http\n%s /api/v1%s\n```\n", method, path)
	about := r.about
	switch r.who {
	case admin:
		about = strings.TrimSpace("**Only for administrators.** " + about)
	case anyone:
		about += " This needs no token."
	}
	if about != "" {
		p.text(about)
	}
	ps, err := r.parameters()
	if err != nil {
		p.err = err
	}
	if len(ps) > 0 {
		var rows [][]string
		for _, x := range ps {
			get := func(name string) any {
				for _, m := range x {
					if m.name == name {
						return m.value
					}
				}
				return nil
			}
			name, about := get("name").(string), get("description").(string)
			switch get("in") {
			case "path":
				name = "{" + name + "}"
			case "query":
				name = "?" + name + "="
				for _, m := range get("schema").(object) {
					if m.name == "enum" && len(m.value.([]string)) == 1 {
						name += m.value.([]string)[0]
					}
				}
			case "header":
				about = "A header, if you like. " + about
			}
			rows = append(rows, []string{"`" + name + "`", about})
		}
		p.table("| Parameter | |", rows)
	}
	if r.in != nil {
		p.text("Send " + article(t.typed(reflect.TypeOf(r.in), true)) + ", such as:")
		p.example(t.example(r.in))
	}
	if r.tar != "" {
		p.text("Send a tar archive with " + r.tar + ", as `application/x-tar`.")
	}
	var says string
	switch {
	case r.raw == "application/json":
		says = "with the document"
	case r.raw == "text/plain":
		says = "with plain text"
	case r.raw != "":
		says = "with the content"
	case r.out != nil:
		says = "with " + article(t.typed(reflect.TypeOf(r.out), false))
	default:
		says = "and nothing else"
	}
	p.text(fmt.Sprintf("The answer is `%d`, %s.", r.status(), says))
	if r.and != nil {
		with := ""
		if reflect.TypeOf(r.and.out) != reflect.TypeOf(r.out) {
			with = ", with " + article(t.typed(reflect.TypeOf(r.and.out), false))
		}
		p.text(fmt.Sprintf("Or it is `%d`%s: %s.", r.and.status, with, strings.ToLower(r.and.when[:1])+r.and.when[1:]))
	}
	if fails := r.allFailures(); len(fails) > 0 {
		var rows [][]string
		for _, f := range fails {
			rows = append(rows, []string{fmt.Sprintf("`%d`", f.status), f.when})
		}
		p.table("| Failure | |", rows)
	}
}

func article(what string) string {
	name := strings.TrimLeft(what, "[")
	switch {
	case strings.HasPrefix(what, "list"):
		return "a " + what
	case strings.HasPrefix(name, "Outputs"):
		return what
	case strings.ContainsRune("AEIO", rune(name[0])), name == "Upload":
		return "an " + what
	}
	return "a " + what
}
