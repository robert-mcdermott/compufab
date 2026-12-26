package cli

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestListenForApps(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for _, bad := range []string{"", "x", "5-", "9-8", "0-3", "65530-65536", "1000-9000"} {
		if _, err := listenForApps(bad, "127.0.0.1:0", log); err == nil || !strings.Contains(err.Error(), "--app-ports") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if ls, err := listenForApps("none", "127.0.0.1:0", log); ls != nil || err != nil {
		t.Error(ls, err)
	}
	// A port that another program has is left out.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	p := taken.Addr().(*net.TCPAddr).Port
	ls, err := listenForApps(strconv.Itoa(p)+"-"+strconv.Itoa(min(p+3, 65535)), "127.0.0.1:0", log)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range ls {
		if l.Addr().(*net.TCPAddr).Port == p {
			t.Error("two listeners on one port")
		}
		l.Close()
	}
}

// What others wrote must not control the terminal of whoever reads it.
func TestPlain(t *testing.T) {
	var out strings.Builder
	a := &app{out: &out}
	a.table("NAME\tSTATE", func(row func(...any)) { row("a\x1b]0;x\ab\u009bc", "one\ntwo\u202e") })
	if got := out.String(); got != "NAME        STATE\na\ufffd]0;x\ufffdb\ufffdc  one two\ufffd\n" {
		t.Errorf("%q", got)
	}
	if got := plain("Zoë, 東京\nü"); got != "Zoë, 東京\nü" {
		t.Errorf("%q", got)
	}
}

func TestUnreachableServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0") // It accepts, and then says nothing.
	if err != nil {
		t.Fatal(err)
	}
	c, err := newClient(login{Server: "https://" + l.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := c.call(ctx, "GET", "/whoami", nil, nil); err == nil || !strings.HasPrefix(err.Error(), c.Server+" does not answer.") {
		t.Error(err)
	}
	l.Close()
	if err := c.call(t.Context(), "GET", "/whoami", nil, nil); err == nil || !strings.HasPrefix(err.Error(), "cannot reach "+c.Server+": ") {
		t.Error(err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	if err := c.call(ctx, "GET", "/whoami", nil, nil); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

func TestAddressForOthers(t *testing.T) {
	for server, here := range map[string]bool{"https://localhost:8443": true, "https://127.0.0.1": true, "https://[::1]:8443": true, "https://fab.example.org": false, "https://192.0.2.7:8443": false} {
		if c := (&client{login: login{Server: server}}); (c.onlyHere() != "") != here {
			t.Errorf("%s: %q", server, c.onlyHere())
		}
	}
	if !leadsHere("localhost") || leadsHere("192.0.2.7") {
		t.Error("it does not know its own addresses")
	}
}
