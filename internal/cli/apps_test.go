package cli

import (
	"log/slog"
	"net"
	"strconv"
	"strings"
	"testing"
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
