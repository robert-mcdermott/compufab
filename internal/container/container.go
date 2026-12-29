// Package container is a small client for the Docker Engine API, which Podman
// also offers. It covers only the calls the agent makes.
package container

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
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
	return c.callWith(ctx, method, path, q, http.Header{}, body)
}

func (c *Client) callWith(ctx context.Context, method, path string, q url.Values, h http.Header, body any) (*http.Response, error) {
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
	req.Header = h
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
	DockerRootDir   string // Where images and containers are kept, also with Podman.
	SecurityOptions []string
	CDISpecDirs     []string

	DiscoveredDevices []Device // Since Docker 28.2.
	BuildahVersion    string   // Only Podman has one.
}

// Device is something that containers can be given.
type Device struct{ ID string }

func (i Info) Podman() bool { return i.BuildahVersion != "" }

// AtLeast compares the version of the runtime.
func (i Info) AtLeast(major, minor int) bool {
	var a, b int
	fmt.Sscanf(i.ServerVersion, "%d.%d", &a, &b)
	return a > major || a == major && b >= minor
}

// OwnIDs reports whether user IDs mean the same in containers as outside. They
// do not when the runtime runs without root or shifts them on purpose.
func (i Info) OwnIDs() bool {
	return !slices.ContainsFunc(i.SecurityOptions, func(s string) bool {
		return strings.Contains(s, "name=rootless") || strings.Contains(s, "name=userns")
	})
}

func (c *Client) Info(ctx context.Context) (Info, error) {
	var i Info
	return i, c.do(ctx, "GET", "/info", nil, nil, &i)
}

// FindImage looks for an image on this machine. It also returns all names that
// the image has here, because the runtime finds it by others than its own too:
// by its ID, and Podman by the last part of its name.
func (c *Client) FindImage(ctx context.Context, ref string) (names []string, found bool, err error) {
	var x struct{ RepoTags, RepoDigests []string }
	err = c.do(ctx, "GET", "/images/"+withTag(ref)+"/json", nil, nil, &x)
	if NotFound(err) {
		return nil, false, nil
	}
	return append(x.RepoTags, x.RepoDigests...), err == nil, err
}

// Login is a name and a password for a registry.
type Login struct{ User, Password string }

// Pull downloads an image and waits for it to finish. Login may be nil.
func (c *Client) Pull(ctx context.Context, ref string, login *Login) error {
	name, tag := splitTag(withTag(ref))
	h := http.Header{}
	if login != nil {
		at, _, _ := strings.Cut(name, "/")
		b, err := json.Marshal(map[string]string{"username": login.User, "password": login.Password, "serveraddress": at})
		if err != nil {
			return err
		}
		h.Set("X-Registry-Auth", base64.URLEncoding.EncodeToString(b))
	}
	resp, err := c.callWith(ctx, "POST", "/images/create", url.Values{"fromImage": {name}, "tag": {tag}}, h, nil)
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
	User      string // "UID:GID", or empty for the image's own.
	Groups    []string
	Dir       string // Where the command starts, or empty for the image's own.
	Mounts    []Mount
	Devices   []string // By their names for the Container Device Interface.
}

// Mount puts a volume, or a directory of the machine, into a container.
type Mount struct {
	Type   string // "volume" or "bind".
	Source string // A volume's name, or a path that must exist.
	Target string
}

func (c *Client) Create(ctx context.Context, cfg Config) error {
	host := map[string]any{
		"NanoCpus": cfg.MilliCPUs * 1e6,
		"Memory":   cfg.Memory, "MemorySwap": cfg.Memory, // No extra swap.
		"ShmSize":     max(64<<20, cfg.Memory/2), // It counts as memory. PyTorch, for one, needs more than the usual 64 MiB.
		"SecurityOpt": []string{"no-new-privileges"},
		// Root in a container could otherwise pretend to be other containers on
		// the network. Podman leaves these two out by itself.
		"CapDrop":   []string{"MKNOD", "NET_RAW"},
		"PidsLimit": 4096,
		// Keep complete logs in one file until the server has them. The
		// server stops reading long before this limit, which only keeps
		// a talkative run from filling the disk.
		"LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "256m"}},
		"GroupAdd":  cfg.Groups, "Mounts": cfg.Mounts,
	}
	if len(cfg.Devices) > 0 {
		host["DeviceRequests"] = []any{map[string]any{"Driver": "cdi", "DeviceIDs": cfg.Devices}}
	}
	body := map[string]any{"Image": withTag(cfg.Image), "Env": cfg.Env, "Labels": cfg.Labels, "HostConfig": host}
	if cfg.User != "" {
		body["User"] = cfg.User
	}
	if cfg.Dir != "" {
		body["WorkingDir"] = cfg.Dir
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
	ID         string `json:"-"` // The runtime's own.
	Running    bool
	Started    bool // It has run at some point.
	ExitCode   int
	OOMKilled  bool
	Error      string
	StartedAt  time.Time
	FinishedAt time.Time
}

func (c *Client) Inspect(ctx context.Context, name string) (Status, error) {
	var r struct {
		ID    string `json:"Id"`
		State Status
	}
	err := c.do(ctx, "GET", "/containers/"+name+"/json", nil, nil, &r)
	r.State.ID = r.ID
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

// File is something to put into a container: a directory if Data is nil.
type File struct {
	Path     string
	Mode     int64
	UID, GID int
	Data     []byte
}

// IsLink reports whether there is a symbolic link at path. Podman shows where
// it leads instead, and so says no.
func (c *Client) IsLink(ctx context.Context, name, path string) (bool, error) {
	resp, err := c.call(ctx, "HEAD", "/containers/"+name+"/archive", url.Values{"path": {path}}, nil)
	if NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	resp.Body.Close()
	var st struct{ Mode os.FileMode }
	b, err := base64.StdEncoding.DecodeString(resp.Header.Get("X-Docker-Container-Path-Stat"))
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	return st.Mode&os.ModeSymlink != 0, err
}

// Put creates files in a container that has not started. It works for images
// without a shell. A directory that exists takes on the given mode and owner.
func (c *Client) Put(ctx context.Context, name string, files ...File) error {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range files {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: strings.TrimPrefix(f.Path, "/"), Mode: f.Mode, Uid: f.UID, Gid: f.GID,
			Size: int64(len(f.Data)), ModTime: time.Now()}
		if f.Data == nil {
			h.Typeflag, h.Name = tar.TypeDir, h.Name+"/"
		}
		if err := w.WriteHeader(h); err != nil {
			return err
		}
		if _, err := w.Write(f.Data); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Unpack(ctx, name, &b)
}

// Unpack puts what is in a tar archive into a container that has not started.
// The paths in it begin at the top of the container.
func (c *Client) Unpack(ctx context.Context, name string, archive io.Reader) error {
	return c.do(ctx, "PUT", "/containers/"+name+"/archive", url.Values{"path": {"/"}}, archive, nil)
}

// Exec starts another program in a running container and connects to its input
// and output. What it writes as errors is lost. Closing the connection closes
// its input.
func (c *Client) Exec(ctx context.Context, name string, command ...string) (io.ReadWriteCloser, error) {
	var x struct{ ID string }
	if err := c.do(ctx, "POST", "/containers/"+name+"/exec", nil, map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Cmd": command}, &x); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://runtime/exec/"+x.ID+"/start", strings.NewReader(`{"Detach":false,"Tty":false}`))
	if err != nil {
		return nil, err
	}
	req.Header = http.Header{"Content-Type": {"application/json"}, "Connection": {"Upgrade"}, "Upgrade": {"tcp"}}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("container runtime at %s: %w", c.socket, err)
	}
	conn, ok := resp.Body.(io.ReadWriteCloser)
	if resp.StatusCode != http.StatusSwitchingProtocols || !ok {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, &Error{resp.StatusCode, "could not start a program in the container: " + strings.TrimSpace(string(msg))}
	}
	return &attached{demux{src: bufio.NewReader(conn), only: 1, close: conn.Close}, conn}, nil
}

type attached struct {
	demux
	io.Writer
}

// DiskUsed is how many bytes a container has written, outside its volumes. It
// also returns their names, which include those that its image asks for.
func (c *Client) DiskUsed(ctx context.Context, name string) (written int64, volumes []string, err error) {
	var r struct {
		SizeRw int64
		Mounts []struct{ Type, Name string }
	}
	err = c.do(ctx, "GET", "/containers/"+name+"/json", url.Values{"size": {"1"}}, nil, &r)
	for _, m := range r.Mounts {
		if m.Type == "volume" {
			volumes = append(volumes, m.Name)
		}
	}
	return r.SizeRw, volumes, err
}

// Use is how much processor time a container has used since it started, and how
// much memory it takes now. Files that are merely kept in memory do not count.
func (c *Client) Use(ctx context.Context, name string) (cpu time.Duration, memory int64, err error) {
	var r struct {
		CPU struct {
			Usage struct {
				Total uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
		} `json:"cpu_stats"`
		Memory struct {
			Usage int64 `json:"usage"`
			Stats struct {
				Files    int64 `json:"inactive_file"`
				AllFiles int64 `json:"total_inactive_file"` // Where control groups are version 1.
			} `json:"stats"`
		} `json:"memory_stats"`
	}
	err = c.do(ctx, "GET", "/containers/"+name+"/stats", url.Values{"stream": {"false"}, "one-shot": {"true"}}, nil, &r)
	return time.Duration(r.CPU.Usage.Total), max(0, r.Memory.Usage-max(r.Memory.Stats.Files, r.Memory.Stats.AllFiles)), err
}

// MakeVolume creates a volume. It does nothing if there is one by that name.
func (c *Client) MakeVolume(ctx context.Context, name string, labels map[string]string) error {
	return c.do(ctx, "POST", "/volumes/create", nil, map[string]any{"Name": name, "Labels": labels}, nil)
}

// RemoveVolume deletes a volume and everything in it.
func (c *Client) RemoveVolume(ctx context.Context, name string) error {
	err := c.do(ctx, "DELETE", "/volumes/"+name, nil, nil, nil)
	if NotFound(err) {
		return nil
	}
	return err
}

// Volumes returns the names of all volumes that have label.
func (c *Client) Volumes(ctx context.Context, label string) (names []string, err error) {
	var r struct{ Volumes []struct{ Name string } }
	f, _ := json.Marshal(map[string][]string{"label": {label}})
	err = c.do(ctx, "GET", "/volumes", url.Values{"filters": {string(f)}}, nil, &r)
	for _, v := range r.Volumes {
		names = append(names, v.Name)
	}
	return names, err
}

// VolumeSizes is how many bytes each volume holds. It measures all there are,
// which can take long. Podman does not say here which labels they have.
func (c *Client) VolumeSizes(ctx context.Context) (map[string]int64, error) {
	var r struct {
		Volumes []struct {
			Name      string
			UsageData *struct{ Size int64 }
		}
	}
	err := c.do(ctx, "GET", "/system/df", url.Values{"type": {"volume"}}, nil, &r)
	out := map[string]int64{}
	for _, v := range r.Volumes {
		if v.UsageData != nil {
			out[v.Name] = max(0, v.UsageData.Size) // Below 0 if it could not be measured.
		}
	}
	return out, err
}

// CopyOut returns a directory of the container as a tar archive.
func (c *Client) CopyOut(ctx context.Context, name, dir string) (io.ReadCloser, error) {
	resp, err := c.call(ctx, "GET", "/containers/"+name+"/archive", url.Values{"path": {dir}}, nil)
	if err != nil {
		return nil, err
	}
	body := bufio.NewReader(resp.Body)
	if _, err := body.Peek(1); err != nil {
		resp.Body.Close()
		if err == io.EOF {
			// Podman (5.6 at least) sometimes does that when the container has
			// just ended. An archive has at least the directory itself.
			err = errors.New("the runtime sent an empty archive")
		}
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{body, resp.Body}, nil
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
	only  byte // Keep only this kind of output: 1 is normal, 2 is errors, 0 means both.
	close func() error
}

func (d *demux) Read(p []byte) (int, error) {
	for d.left == 0 {
		var h [8]byte
		if _, err := io.ReadFull(d.src, h[:]); err != nil {
			return 0, err // A clean end is io.EOF; a torn header is not.
		}
		d.left = binary.BigEndian.Uint32(h[4:])
		if d.only != 0 && h[0] != d.only {
			if _, err := io.CopyN(io.Discard, d.src, int64(d.left)); err != nil {
				return 0, err
			}
			d.left = 0
		}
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
