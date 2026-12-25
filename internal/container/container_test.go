package container

import (
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fake(t *testing.T, h http.HandlerFunc) *Client {
	dir, err := os.MkdirTemp("", "cf") // t.TempDir is too long for a socket path.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return New("unix://" + sock)
}

func TestTags(t *testing.T) {
	for ref, want := range map[string][2]string{
		"alpine":                   {"alpine", "latest"},
		"alpine:3.20":              {"alpine", "3.20"},
		"host:5000/team/app":       {"host:5000/team/app", "latest"},
		"host:5000/app:1":          {"host:5000/app", "1"},
		"ghcr.io/a/b@sha256:abcd":  {"ghcr.io/a/b", "sha256:abcd"},
		"ghcr.io/a/b:1@sha256:abc": {"ghcr.io/a/b:1", "sha256:abc"},
	} {
		if n, tag := splitTag(withTag(ref)); n != want[0] || tag != want[1] {
			t.Errorf("%s: got %q %q", ref, n, tag)
		}
	}
}

func TestPull(t *testing.T) {
	var query string
	reply := `{"status":"Pulling"}` + "\n" + `{"status":"Done"}`
	c := fake(t, func(w http.ResponseWriter, r *http.Request) { query = r.URL.RawQuery; io.WriteString(w, reply) })
	if err := c.Pull(t.Context(), "alpine"); err != nil || query != "fromImage=alpine&tag=latest" {
		t.Fatal(err, query)
	}
	reply = `{"status":"Pulling"}` + "\n" + `{"errorDetail":{"message":"denied"},"error":"denied"}`
	if err := c.Pull(t.Context(), "alpine"); !Refused(err) || err.Error() != "denied" {
		t.Fatal("a failure inside the stream must be reported: ", err)
	}
}

func TestErrors(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		io.WriteString(w, `{"message":"no such container"}`)
	})
	_, err := c.Inspect(t.Context(), "x")
	if !NotFound(err) || err.Error() != "no such container" {
		t.Fatal(err)
	}
	if err := c.Remove(t.Context(), "x"); err != nil {
		t.Fatal("removing a missing container is not an error: ", err)
	}
	_, err = New("/nonexistent/socket").Inspect(t.Context(), "x")
	if err == nil || Refused(err) {
		t.Fatal("an unreachable runtime must be retryable: ", err)
	}
}

func frame(stream byte, s string) string {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	return string(h) + s
}

func TestLogs(t *testing.T) {
	body := frame(1, "out\n") + frame(2, "err\n") + frame(1, "") + frame(1, strings.Repeat("x", 100000))
	c := fake(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
	read := func() (string, error) {
		rc, err := c.Logs(t.Context(), "x")
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		return string(b), err
	}
	if got, err := read(); err != nil || got != "out\nerr\n"+strings.Repeat("x", 100000) {
		t.Fatal(len(got), err)
	}
	body = body[:len(body)-10]
	if _, err := read(); err != io.ErrUnexpectedEOF {
		t.Fatal("a cut-off stream must not look finished: ", err)
	}
}

func TestInspectNeverStarted(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"State":{"Status":"created","Running":false,"StartedAt":"0001-01-01T00:00:00Z","FinishedAt":"0001-01-01T00:00:00Z"}}`)
	})
	if s, err := c.Inspect(t.Context(), "x"); err != nil || s.Started || s.Running {
		t.Fatal(s, err)
	}
}
