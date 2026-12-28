package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type wish struct {
	Say  string `json:"say" about:"What to say."`
	Wait bool   `json:"wait,omitempty" about:"Never answer."`
}

// talk is a connection to a server with one tool, which repeats what it hears.
func talk(t *testing.T) (ask func(string) map[string]any, tell func(string), stopped chan bool, end func() error) {
	stopped = make(chan bool, 1)
	s := &Server{Name: "test", Title: "Test", Version: "1", Instructions: "Be kind.", Tools: []Tool{{Name: "echo", Title: "Echo", Description: "Repeats.", Input: Schema(wish{}), ReadOnly: true,
		Call: func(ctx context.Context, who string, in json.RawMessage) ([]Content, error) {
			var w wish
			if err := json.Unmarshal(in, &w); err != nil {
				return nil, err
			}
			if w.Wait {
				<-ctx.Done()
				stopped <- true
			}
			if w.Say == "" {
				return nil, errors.New("nothing to say")
			}
			return []Content{Text(who + " says\n<" + w.Say + ">")}, nil
		}}}}
	inR, in := io.Pipe()
	out, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), inR, outW); outW.Close() }()
	r := bufio.NewReader(out)
	tell = func(line string) { io.WriteString(in, line+"\n") }
	ask = func(line string) map[string]any {
		t.Helper()
		tell(line)
		got, err := r.ReadString('\n')
		var m map[string]any
		if err != nil || json.Unmarshal([]byte(got), &m) != nil || m["jsonrpc"] != "2.0" {
			t.Fatalf("%s: %q %v", line, got, err)
		}
		return m
	}
	return ask, tell, stopped, func() error {
		in.Close()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			return errors.New("it did not end with its input")
		}
	}
}

// text is a JSON value on one line, to compare it.
func text(v any) string { b, _ := json.Marshal(v); return string(b) }

func has(t *testing.T, got any, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text(got), w) {
			t.Errorf("%s lacks %s", text(got), w)
		}
	}
}

func TestWithHandshake(t *testing.T) {
	ask, tell, stopped, end := talk(t)
	has(t, ask(`{"jsonrpc":"2.0","id":0,"method":"tools/list"}`), `"code":-32602`)
	has(t, ask(`{"jsonrpc":"2.0","id":0,"method":"server/discover","params":{}}`), `"code":-32602`)
	has(t, ask(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"someone","version":"1"}}}`),
		`"protocolVersion":"2025-06-18"`, `"serverInfo":{"name":"test","title":"Test","version":"1"}`, `"instructions":"Be kind."`, `"tools":{}`, `"id":1`)
	tell(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	has(t, ask(`{"jsonrpc":"2.0","id":"p","method":"ping"}`), `"id":"p"`, `"result":{}`)
	list := ask(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	has(t, list, `"name":"echo"`, `"required":["say"]`, `"additionalProperties":false`, `"say":{"description":"What to say.","type":"string"}`, `"readOnlyHint":true`)
	if strings.Contains(text(list), "resultType") {
		t.Error("an older client got something newer: ", text(list))
	}
	got := ask(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"say":"hi"},"_meta":{"progressToken":1}}}`)
	has(t, got, `"isError":false`)
	if c := got["result"].(map[string]any)["content"].([]any)[0].(map[string]any); c["text"] != "someone says\n<hi>" || c["type"] != "text" {
		t.Error(c)
	}
	has(t, ask(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo"}}`), `"isError":true`, "nothing to say")
	has(t, ask(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"other"}}`), `"code":-32602`, "unknown tool: other")
	has(t, ask(`{"jsonrpc":"2.0","id":6,"method":"prompts/list"}`), `"code":-32601`)

	// A call that is called off gets no answer, and others need not wait for it.
	tell(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo","arguments":{"say":"x","wait":true}}}`)
	has(t, ask(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"echo","arguments":{"say":"y"}}}`), `"id":8`)
	tell(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7,"reason":"changed my mind"}}`)
	<-stopped
	has(t, ask(`{"jsonrpc":"2.0","id":9,"method":"ping"}`), `"id":9`)

	for line, code := range map[string]string{`{oops`: "-32700", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`: "-32600", `{"jsonrpc":"2.0","id":null,"method":"ping"}`: "-32600",
		`{"jsonrpc":"2.0","id":{},"method":"ping"}`: "-32600", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":[1]}`: "-32602"} {
		has(t, ask(line), `"code":`+code)
	}
	tell(`{"jsonrpc":"2.0","id":5,"result":{}}`) // An answer to nothing.
	tell(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"echo","arguments":{"say":"x","wait":true}}}`)
	if err := end(); err != nil {
		t.Error(err)
	}
	<-stopped
}

func TestWithoutHandshake(t *testing.T) {
	ask, _, _, end := talk(t)
	const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"newer","version":"2"}}`
	has(t, ask(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{`+meta+`}}`), `"supportedVersions":["2026-07-28","2025-11-25"`, `"resultType":"complete"`, `"ttlMs":`,
		`"cacheScope":"private"`, `"io.modelcontextprotocol/serverInfo":{"name":"test"`, `"instructions":"Be kind."`)
	has(t, ask(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{`+meta+`}}`), `"name":"echo"`, `"resultType":"complete"`, `"ttlMs":`, `"cacheScope":`)
	has(t, ask(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"say":"hi"},`+meta+`}}`), "newer says", `"resultType":"complete"`)
	has(t, ask(`{"jsonrpc":"2.0","id":4,"method":"ping","params":{`+meta+`}}`), `"code":-32601`)
	has(t, ask(`{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`), `"code":-32602`)
	has(t, ask(`{"jsonrpc":"2.0","id":6,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"1900-01-01"}}}`), `"code":-32022`, `"requested":"1900-01-01"`, `"supported":["2026-07-28"`)
	if err := end(); err != nil {
		t.Error(err)
	}
}

func TestUnknownVersion(t *testing.T) {
	ask, _, _, end := talk(t)
	has(t, ask(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2031-01-01","clientInfo":{"name":"x"}}}`), `"protocolVersion":"2025-11-25"`)
	if err := end(); err != nil {
		t.Error(err)
	}
}
