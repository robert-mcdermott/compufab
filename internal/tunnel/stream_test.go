package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// relayTo returns a tunnel to a relay for the app at url.
func relayTo(t *testing.T, url string) *Peer {
	var port int
	fmt.Sscanf(url[strings.LastIndex(url, ":"):], ":%d", &port)
	near, far := net.Pipe()
	go Relay(t.Context(), far, port)
	p := NewPeer(near)
	t.Cleanup(p.Close)
	return p
}

func TestRelay(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			io.Copy(w, r.Body)
		case "/large":
			io.CopyN(w, zeros{}, 64<<20)
		}
	}))
	defer app.Close()
	p := relayTo(t, app.URL)
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return p.Dial(ctx, "/connect") }}}

	stalled, err := hc.Get("http://app/large") // Nobody reads this, and the rest must not care.
	if err != nil {
		t.Fatal(err)
	}
	defer stalled.Body.Close()
	sent := make([]byte, 3<<20)
	rand.Read(sent)
	for range 3 {
		resp, err := hc.Post("http://app/echo", "", bytes.NewReader(sent))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || !bytes.Equal(got, sent) {
			t.Fatal(len(got), err)
		}
	}
	if n, err := io.Copy(io.Discard, stalled.Body); n != 64<<20 || err != nil {
		t.Fatal(n, err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestStalledUpload(t *testing.T) {
	stuck := make(chan struct{})
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			<-stuck
		}
	}))
	defer app.Close()
	defer close(stuck)
	p := relayTo(t, app.URL)
	for range 5 {
		c, err := p.Dial(t.Context(), "/connect")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		go func() {
			io.WriteString(c, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 1000000000\r\n\r\n")
			io.Copy(c, zeros{})
		}()
	}
	time.Sleep(300 * time.Millisecond) // Long enough for them to fill every buffer.
	c, err := p.Dial(t.Context(), "/connect")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "GET / HTTP/1.0\r\n\r\n")
	b := make([]byte, 12)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "HTTP/1.0 200" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestDialFails(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close() // So nothing listens there.
	p := relayTo(t, "http://"+l.Addr().String())
	_, err = p.Dial(t.Context(), "/connect")
	var no *Refused
	if !errors.As(err, &no) || no.Status != http.StatusBadGateway || !strings.Contains(no.Message, "refused") {
		t.Fatal(err)
	}
}

func TestStreamClose(t *testing.T) {
	got, gone := make(chan string, 1), make(chan struct{})
	near, far := net.Pipe()
	go Serve(t.Context(), far, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, b := net.Pipe()
		go func() { x, _ := io.ReadAll(b); got <- string(x); close(gone) }()
		Join(w, r, a)
	}))
	p := NewPeer(near)
	defer p.Close()
	c, err := p.Dial(t.Context(), "/")
	if err != nil {
		t.Fatal(err)
	}
	reading := make(chan error, 1)
	go func() { _, err := c.Read(make([]byte, 1)); reading <- err }()
	io.WriteString(c, "last words")
	c.Close()
	select {
	case x := <-got: // Closing right after writing loses nothing.
		if x != "last words" {
			t.Fatalf("%q", x)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the other side was not told")
	}
	if err := <-reading; !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}
