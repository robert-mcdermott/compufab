// Package container is a small client for the Docker Engine API, which Podman
// also offers. It covers only the calls the agent makes.
package container

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	hc     *http.Client
	socket string
}

// Find returns the first runtime socket that exists on this machine.
func Find() (string, error) {
	candidates := []string{os.Getenv("DOCKER_HOST"), "/var/run/docker.sock", "/run/podman/podman.sock"}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		candidates = append(candidates, d+"/docker.sock", d+"/podman/podman.sock")
	}
	for _, c := range candidates {
		path := strings.TrimPrefix(c, "unix://")
		if st, err := os.Stat(path); c != "" && err == nil && st.Mode()&os.ModeSocket != 0 {
			return path, nil
		}
	}
	return "", errors.New("no Docker or Podman socket found; start one or name it with --runtime")
}

// New makes a client for a Unix socket path. It does not connect yet.
func New(socket string) *Client {
	socket = strings.TrimPrefix(socket, "unix://")
	return &Client{socket: socket, hc: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", socket)
		},
	}}}
}

// Error is an answer from the runtime that says no. Any other error means the
// runtime could not be reached, and the call may be worth repeating.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

// Refused reports whether the runtime itself rejected the call.
func Refused(err error) bool { return errors.As(err, new(*Error)) }

func hasStatus(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

func NotFound(err error) bool { return hasStatus(err, http.StatusNotFound) }
func Conflict(err error) bool { return hasStatus(err, http.StatusConflict) }

// call sends body as JSON, or as it is if it is a reader.
func (c *Client) call(ctx context.Context, method, path string, q url.Values, body any) (*http.Response, error) {
	rd, raw := body.(io.Reader)
	if body != nil && !raw {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://runtime"+path+"?"+q.Encode(), rd)
	if err != nil {
		return nil, err
	}
	if raw {
		req.Header.Set("Content-Type", "application/x-tar")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("container runtime at %s: %w", c.socket, err)
	}
	if resp.StatusCode < 400 {
		return resp, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var m struct{ Message string }
	if json.Unmarshal(b, &m) != nil || m.Message == "" {
		m.Message = strings.TrimSpace(string(b))
	}
	if m.Message == "" {
		m.Message = resp.Status
	}
	return nil, &Error{resp.StatusCode, m.Message}
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, in, out any) error {
	resp, err := c.call(ctx, method, path, q, in)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

type Info struct {
	Name            string
	NCPU            int
	MemTotal        int64
	OSType          string
	Architecture    string
	ServerVersion   string
	OperatingSystem string
}

func (c *Client) Info(ctx context.Context) (Info, error) {
	var i Info
	return i, c.do(ctx, "GET", "/info", nil, nil, &i)
}

func (c *Client) HasImage(ctx context.Context, ref string) (bool, error) {
	err := c.do(ctx, "GET", "/images/"+withTag(ref)+"/json", nil, nil, nil)
	if NotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// Pull downloads an image and waits for it to finish.
func (c *Client) Pull(ctx context.Context, ref string) error {
	name, tag := splitTag(withTag(ref))
	resp, err := c.call(ctx, "POST", "/images/create", url.Values{"fromImage": {name}, "tag": {tag}}, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// The status is sent before the download starts, so a failure arrives
	// as a message in the stream.
	dec := json.NewDecoder(resp.Body)
	for {
		var m struct{ Error string }
		if err := dec.Decode(&m); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("container runtime at %s: %w", c.socket, err)
		}
		if m.Error != "" {
			return &Error{http.StatusBadGateway, m.Error}
		}
	}
}

// withTag makes the default tag explicit. Without one, Docker would download
// every tag of the image.
func withTag(ref string) string {
	if strings.Contains(ref, "@") || strings.Contains(ref[strings.LastIndex(ref, "/")+1:], ":") {
		return ref
	}
	return ref + ":latest"
}

func splitTag(ref string) (name, tag string) {
	if n, digest, ok := strings.Cut(ref, "@"); ok {
		return n, digest
	}
	i := strings.LastIndex(ref, ":")
	return ref[:i], ref[i+1:]
}

type Config struct {
	Name      string
	Image     string
	Command   []string
	Env       []string
	Labels    map[string]string
	MilliCPUs int64
	Memory    int64
}

func (c *Client) Create(ctx context.Context, cfg Config) error {
	body := map[string]any{
		"Image": withTag(cfg.Image), "Env": cfg.Env, "Labels": cfg.Labels,
		"HostConfig": map[string]any{
			"NanoCpus": cfg.MilliCPUs * 1e6,
			"Memory":   cfg.Memory, "MemorySwap": cfg.Memory, // No extra swap.
			"SecurityOpt": []string{"no-new-privileges"},
			"PidsLimit":   4096,
			// Keep complete logs in one file until the server has them.
			"LogConfig": map[string]any{"Type": "json-file"},
		},
	}
	if len(cfg.Command) > 0 {
		body["Cmd"] = cfg.Command
	}
	return c.do(ctx, "POST", "/containers/create", url.Values{"name": {cfg.Name}}, body, nil)
}

func (c *Client) Start(ctx context.Context, name string) error {
	return c.do(ctx, "POST", "/containers/"+name+"/start", nil, nil, nil)
}

// Stop asks the container to exit and kills it after grace.
func (c *Client) Stop(ctx context.Context, name string, grace time.Duration) error {
	return c.do(ctx, "POST", "/containers/"+name+"/stop",
		url.Values{"t": {strconv.Itoa(int(grace.Seconds()))}}, nil, nil)
}

// Wait returns once the container is not running.
func (c *Client) Wait(ctx context.Context, name string) error {
	return c.do(ctx, "POST", "/containers/"+name+"/wait", nil, nil, nil)
}

func (c *Client) Remove(ctx context.Context, name string) error {
	err := c.do(ctx, "DELETE", "/containers/"+name, url.Values{"force": {"1"}, "v": {"1"}}, nil, nil)
	if NotFound(err) {
		return nil
	}
	return err
}

type Status struct {
	Running    bool
	Started    bool // It has run at some point.
	ExitCode   int
	OOMKilled  bool
	Error      string
	StartedAt  time.Time
	FinishedAt time.Time
}

func (c *Client) Inspect(ctx context.Context, name string) (Status, error) {
	var r struct{ State Status }
	err := c.do(ctx, "GET", "/containers/"+name+"/json", nil, nil, &r)
	r.State.Started = r.State.Running || r.State.StartedAt.Year() > 1970
	return r.State, err
}

// List returns the labels of every container, running or not, that has label.
func (c *Client) List(ctx context.Context, label string) ([]map[string]string, error) {
	var found []struct{ Labels map[string]string }
	f, _ := json.Marshal(map[string][]string{"label": {label}})
	err := c.do(ctx, "GET", "/containers/json", url.Values{"all": {"1"}, "filters": {string(f)}}, nil, &found)
	var out []map[string]string
	for _, x := range found {
		out = append(out, x.Labels)
	}
	return out, err
}

// MakeDir creates a directory that any user can write to, in a container that
// has not started. It works for images without a shell.
func (c *Client) MakeDir(ctx context.Context, name, dir string) error {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	h := &tar.Header{Typeflag: tar.TypeDir, Name: strings.TrimPrefix(dir, "/") + "/", Mode: 0o1777, ModTime: time.Now()}
	if err := errors.Join(w.WriteHeader(h), w.Close()); err != nil {
		return err
	}
	return c.do(ctx, "PUT", "/containers/"+name+"/archive", url.Values{"path": {"/"}}, &b, nil)
}

// CopyOut returns a directory of the container as a tar archive.
func (c *Client) CopyOut(ctx context.Context, name, dir string) (io.ReadCloser, error) {
	resp, err := c.call(ctx, "GET", "/containers/"+name+"/archive", url.Values{"path": {dir}}, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Logs returns everything the container has written so far, from its first
// byte. Output and errors are merged in order.
func (c *Client) Logs(ctx context.Context, name string) (io.ReadCloser, error) {
	resp, err := c.call(ctx, "GET", "/containers/"+name+"/logs", url.Values{"stdout": {"1"}, "stderr": {"1"}}, nil)
	if err != nil {
		return nil, err
	}
	return &demux{src: bufio.NewReader(resp.Body), close: resp.Body.Close}, nil
}

// demux removes the 8-byte header the runtime puts before each block of output.
type demux struct {
	src   *bufio.Reader
	left  uint32
	close func() error
}

func (d *demux) Read(p []byte) (int, error) {
	for d.left == 0 {
		var h [8]byte
		if _, err := io.ReadFull(d.src, h[:]); err != nil {
			return 0, err // A clean end is io.EOF; a torn header is not.
		}
		d.left = binary.BigEndian.Uint32(h[4:])
	}
	if uint32(len(p)) > d.left {
		p = p[:d.left]
	}
	n, err := d.src.Read(p)
	d.left -= uint32(n)
	if err == io.EOF && d.left > 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (d *demux) Close() error { return d.close() }
