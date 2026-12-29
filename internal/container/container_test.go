package container

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
	if err := c.Pull(t.Context(), "alpine", nil); err != nil || query != "fromImage=alpine&tag=latest" {
		t.Fatal(err, query)
	}
	reply = `{"status":"Pulling"}` + "\n" + `{"errorDetail":{"message":"denied"},"error":"denied"}`
	if err := c.Pull(t.Context(), "alpine", nil); !Refused(err) || err.Error() != "denied" {
		t.Fatal("a failure inside the stream must be reported: ", err)
	}
}

func TestVolumes(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch q := r.URL.Query(); {
		case r.URL.Path == "/system/df" && q.Get("type") == "volume": // As Podman does it, without the labels.
			io.WriteString(w, `{"Volumes":[{"Name":"a","Labels":{},"UsageData":{"Size":5}},{"Name":"b","UsageData":{"Size":-1}},{"Name":"c"}]}`)
		case r.URL.Path == "/volumes" && q.Get("filters") == `{"label":["k=v"]}`:
			io.WriteString(w, `{"Volumes":[{"Name":"a","Labels":{"k":"v"}}],"Warnings":null}`)
		default:
			t.Error(r.URL)
		}
	})
	sizes, err := c.VolumeSizes(t.Context())
	if err != nil || !maps.Equal(sizes, map[string]int64{"a": 5, "b": 0}) {
		t.Errorf("%v %v", sizes, err)
	}
	if names, err := c.Volumes(t.Context(), "k=v"); err != nil || !slices.Equal(names, []string{"a"}) {
		t.Errorf("%v %v", names, err)
	}
}

func TestIsLink(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		stat := map[string]string{ // As Docker answers.
			"/link": `{"name":"link","size":11,"mode":134218239,"mtime":"2026-01-02T03:04:05Z","linkTarget":"/outputs/x"}`,
			"/dir":  `{"name":"dir","size":4096,"mode":2148532735,"mtime":"2026-01-02T03:04:05Z","linkTarget":""}`,
		}[r.URL.Query().Get("path")]
		if r.Method != "HEAD" || r.URL.Path != "/containers/x/archive" || stat == "" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString([]byte(stat)))
	})
	for path, want := range map[string]bool{"/link": true, "/dir": false, "/none": false} {
		if got, err := c.IsLink(t.Context(), "x", path); got != want || err != nil {
			t.Error(path, got, err)
		}
	}
}

func TestDevices(t *testing.T) {
	var body struct {
		HostConfig struct {
			DeviceRequests []struct {
				Driver    string
				DeviceIDs []string
			}
			ShmSize int64
			CapDrop []string
		}
	}
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
	})
	if err := c.Create(t.Context(), Config{Name: "x", Image: "i", Memory: 8 << 30, Devices: []string{"nvidia.com/gpu=0", "nvidia.com/gpu=1"}}); err != nil {
		t.Fatal(err)
	}
	if got := body.HostConfig; len(got.DeviceRequests) != 1 || got.DeviceRequests[0].Driver != "cdi" || len(got.DeviceRequests[0].DeviceIDs) != 2 || got.ShmSize != 4<<30 || len(got.CapDrop) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestUse(t *testing.T) {
	reply := ""
	c := fake(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, reply) })
	for _, x := range []struct {
		memory string
		want   int64
	}{
		{`{"usage":1000,"stats":{"inactive_file":300}}`, 700}, {`{"usage":1000,"stats":{"total_inactive_file":200}}`, 800}, {`{}`, 0},
	} {
		reply = `{"cpu_stats":{"cpu_usage":{"total_usage":5000}},"memory_stats":` + x.memory + `}`
		if cpu, mem, err := c.Use(t.Context(), "x"); err != nil || cpu != 5000 || mem != x.want {
			t.Error(x.memory, cpu, mem, err)
		}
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

func TestCopyOut(t *testing.T) {
	answer := ""
	c := fake(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, answer) })
	if _, err := c.CopyOut(t.Context(), "x", "/outputs"); err == nil || NotFound(err) || Refused(err) {
		t.Fatal("an empty archive is not an answer, and must be asked for again: ", err)
	}
	answer = "some archive"
	src, err := c.CopyOut(t.Context(), "x", "/outputs")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if b, err := io.ReadAll(src); err != nil || string(b) != answer {
		t.Fatalf("%q %v", b, err)
	}
}
