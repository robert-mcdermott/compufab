package server

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"compufab/internal/api"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

func TestAddressOf(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:8443":    "",
		"[::1]:8443":        "",
		"192.0.2.7:8443":    "192.0.2.7:8443",
		"[2001:db8::7]:443": "[2001:db8::7]:443",
	} {
		a, err := net.ResolveTCPAddr("tcp", in)
		if err != nil {
			t.Fatal(err)
		}
		if got := addressOf(a); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
	// One that listens everywhere names an address of this machine, unless it has no network.
	for _, ip := range []net.IP{nil, net.IPv4zero, net.IPv6unspecified} {
		if got := addressOf(&net.TCPAddr{IP: ip, Port: 8443}); got != "" && (!strings.HasSuffix(got, ":8443") || strings.Contains(got, "0.0.0.0") || strings.HasPrefix(got, "[::]")) {
			t.Errorf("%v: %q", ip, got)
		}
	}
}

// A Mac whose agent lacks what apps need can still run jobs. Whoever asks for an app hears why not.
func TestMachineThatCannotRunApps(t *testing.T) {
	w := newWorld(t, withPorts(1))
	w.join()
	cert, err := pki.LoadPair(filepath.Join(w.agentDir(), "node.pem"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/watch", func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, `{"node":{"cpus":4,"memory":8589934592,"os":"linux","host_os":"darwin","level":1,"no_apps":"it has no helper","offer":{"cpus":4,"memory":8589934592,"disk":0}}}`)
		rw.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	c, err := tls.Dial("tcp", w.addr, &tls.Config{ServerName: pki.ServerName, InsecureSkipVerify: true, Certificates: []tls.Certificate{cert}, NextProtos: []string{tunnel.Proto}})
	if err != nil {
		t.Fatal(err)
	}
	go tunnel.Serve(t.Context(), c, mux)
	w.ready("node-1")
	if n := w.nodeNamed("node-1").Info; n.HostOS != "darwin" || n.NoApps != "it has no helper" {
		t.Fatalf("%+v", n)
	}
	w.must("PUT", "/templates/web", webApp(api.Template{}), 200, nil)
	const want = "no machine that is large enough can run apps. node-1: it has no helper"
	if status, body := w.call("POST", "/projects/default/apps", api.Launch{Template: "web"}); status != 400 || !strings.Contains(string(body), want) {
		t.Fatal(status, string(body))
	}
}
