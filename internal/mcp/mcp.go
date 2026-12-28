// Package mcp gives tools to an AI assistant by the Model Context Protocol. The
// assistant starts this program and talks with it over its standard input and
// output, one message on each line.
//
// It speaks two dialects. Since version 2026-07-28, each request says on its own
// which version it is in. Before that, a connection began with a handshake.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"sync"
)

const latest = "2026-07-28"

// withHandshake are the older versions, the newest first. What differs between
// them does not matter to a server that only has tools.
var withHandshake = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// Tool is something that the assistant can do.
type Tool struct {
	Name, Title, Description string
	Input                    any  // The JSON schema of what it takes.
	ReadOnly                 bool // It changes nothing.
	Adds                     bool // It changes something, but only by adding to it.
	// Call does it for the assistant with that name, if known. The assistant
	// gets to read the error.
	Call func(ctx context.Context, assistant string, input json.RawMessage) ([]Content, error)
}

// Content is a part of an answer: some text, or a picture.
type Content struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     []byte `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

func Text(s string) Content { return Content{Type: "text", Text: s} }
func Picture(data []byte, kind string) Content {
	return Content{Type: "image", Data: data, MimeType: kind}
}

// Server is what one assistant is connected to.
type Server struct {
	Name, Title, Version string
	Instructions         string // What the assistant should know about all the tools.
	Tools                []Tool
}

type object = map[string]any

// problem is why a request makes no sense. If a tool fails, that is an answer.
type problem struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

const (
	notJSON            = -32700
	badRequest         = -32600
	noMethod           = -32601
	badParams          = -32602
	unsupportedVersion = -32022
)

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type client struct {
	Name string `json:"name"`
}

type params struct {
	Meta struct {
		Version      *string         `json:"io.modelcontextprotocol/protocolVersion"`
		Capabilities json.RawMessage `json:"io.modelcontextprotocol/clientCapabilities"`
		Client       client          `json:"io.modelcontextprotocol/clientInfo"`
	} `json:"_meta"`

	Name      string          `json:"name"` // tools/call
	Arguments json.RawMessage `json:"arguments"`

	Version string `json:"protocolVersion"` // initialize
	Client  client `json:"clientInfo"`

	RequestID json.RawMessage `json:"requestId"` // notifications/cancelled
}

// conn is one connection.
type conn struct {
	*Server
	out     io.Writer
	writing sync.Mutex

	greeted   bool // There was a handshake.
	assistant string

	calls   sync.WaitGroup
	mu      sync.Mutex
	cancels map[string]context.CancelFunc // By request.
}

// Serve answers requests until in ends or ctx is done.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	c := &conn{Server: s, out: out, cancels: map[string]context.CancelFunc{}}
	defer c.calls.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines, end := make(chan []byte), make(chan error, 1)
	go func() {
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadBytes('\n')
			if line = bytes.TrimSpace(line); len(line) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				end <- err
				return
			}
		}
	}()
	for {
		select {
		case line := <-lines:
			c.handle(ctx, line)
		case err := <-end:
			if err == io.EOF {
				return nil
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *conn) handle(ctx context.Context, line []byte) {
	var m message
	if !json.Valid(line) {
		c.fail(nil, &problem{Code: notJSON, Message: "this is not JSON"})
		return
	}
	if err := json.Unmarshal(line, &m); err != nil {
		c.fail(nil, &problem{Code: badRequest, Message: "expected one request, as an object"})
		return
	}
	var p params
	err := error(nil)
	if len(m.Params) > 0 {
		err = json.Unmarshal(m.Params, &p)
	}
	switch {
	case m.Method == "" && len(m.ID) > 0 && !bytes.Contains(line, []byte(`"method"`)):
		return // An answer, though nothing was asked.
	case len(m.ID) == 0:
		if m.Method == "notifications/cancelled" && err == nil {
			c.cancel(p.RequestID)
		}
		return
	case m.ID[0] != '"' && m.ID[0] != '-' && (m.ID[0] < '0' || m.ID[0] > '9'):
		c.fail(nil, &problem{Code: badRequest, Message: "the id must be text or a number"})
		return
	case err != nil:
		c.fail(m.ID, &problem{Code: badParams, Message: "the params are not what " + m.Method + " takes"})
		return
	}
	modern := p.Meta.Version != nil
	if modern && *p.Meta.Version != latest {
		c.fail(m.ID, &problem{unsupportedVersion, "unsupported protocol version", object{"supported": append([]string{latest}, withHandshake...), "requested": *p.Meta.Version}})
		return
	}
	if modern && (len(p.Meta.Capabilities) == 0 || p.Meta.Capabilities[0] != '{') {
		c.fail(m.ID, &problem{Code: badParams, Message: "_meta lacks io.modelcontextprotocol/clientCapabilities"})
		return
	}
	about := object{"name": c.Name, "title": c.Title, "version": c.Version}
	answer := func(result object) {
		if modern {
			result["resultType"] = "complete"
			result["_meta"] = object{"io.modelcontextprotocol/serverInfo": about}
		}
		c.send(object{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}
	// lasts says that an answer stays true for a while, and for whom.
	lasts := func(result object) object {
		if modern {
			result["ttlMs"], result["cacheScope"] = 60_000, "private"
		}
		return result
	}
	abilities := object{"tools": object{}}
	switch {
	case m.Method == "initialize" && !modern:
		c.greeted, c.assistant = true, p.Client.Name
		version := p.Version
		if !slices.Contains(withHandshake, version) {
			version = withHandshake[0]
		}
		answer(object{"protocolVersion": version, "capabilities": abilities, "serverInfo": about, "instructions": c.Instructions})
	case m.Method == "ping" && !modern:
		answer(object{})
	case !modern && !c.greeted:
		c.fail(m.ID, &problem{Code: badParams, Message: "send initialize first, or io.modelcontextprotocol/protocolVersion in _meta"})
	case m.Method == "server/discover" && modern:
		answer(lasts(object{"supportedVersions": append([]string{latest}, withHandshake...), "capabilities": abilities, "instructions": c.Instructions}))
	case m.Method == "tools/list":
		answer(lasts(object{"tools": c.list()}))
	case m.Method == "tools/call":
		i := slices.IndexFunc(c.Tools, func(t Tool) bool { return t.Name == p.Name })
		if i < 0 {
			c.fail(m.ID, &problem{Code: badParams, Message: "unknown tool: " + p.Name})
			return
		}
		assistant := c.assistant
		if modern {
			assistant = p.Meta.Client.Name
		}
		ctx, done := c.begin(ctx, m.ID)
		c.calls.Go(func() {
			defer done()
			if len(p.Arguments) == 0 {
				p.Arguments = json.RawMessage("{}")
			}
			content, err := c.Tools[i].Call(ctx, assistant, p.Arguments)
			switch {
			case ctx.Err() != nil: // Nobody waits for it any more.
			case err != nil:
				answer(object{"content": []Content{Text(err.Error())}, "isError": true})
			default:
				answer(object{"content": content, "isError": false})
			}
		})
	default:
		c.fail(m.ID, &problem{Code: noMethod, Message: "unknown method: " + m.Method})
	}
}

func (c *conn) list() []object {
	out := []object{}
	for _, t := range c.Tools {
		hints := object{"readOnlyHint": t.ReadOnly}
		if !t.ReadOnly {
			hints["destructiveHint"] = !t.Adds
		}
		out = append(out, object{"name": t.Name, "title": t.Title, "description": t.Description, "inputSchema": t.Input, "annotations": hints})
	}
	return out
}

func (c *conn) begin(ctx context.Context, id json.RawMessage) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancels[string(id)] = cancel
	return ctx, func() {
		cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.cancels, string(id))
	}
}

func (c *conn) cancel(id json.RawMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cancel := c.cancels[string(id)]; cancel != nil {
		cancel()
	}
}

func (c *conn) fail(id json.RawMessage, p *problem) {
	c.send(object{"jsonrpc": "2.0", "id": id, "error": p})
}

func (c *conn) send(v any) {
	c.writing.Lock()
	defer c.writing.Unlock()
	e := json.NewEncoder(c.out) // It ends each message with the only line break in it.
	e.SetEscapeHTML(false)
	e.Encode(v)
}
