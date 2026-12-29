package server

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"compufab/internal/container"
	"compufab/internal/tunnel"
)

// fakeRuntime stands in for Docker. A container's command is a script:
// "say:TEXT" writes a line, "wait:KEY" blocks until the test calls
// release(KEY), and "exit:N" ends with that code. It outlives any one agent,
// as a real runtime does.
type fakeRuntime struct {
	mu      sync.Mutex
	changed *sync.Cond
	cs      map[string]*fakeContainer
	gates   map[string]chan struct{}
	starts  map[string]int
	images  map[string]bool
	private map[string]container.Login // Images that can be downloaded, and with what.
	alias   map[string]string          // Other names by which an image is found, such as its ID.
	pulls   []pull                     // Every download that was tried.
	pulling chan struct{}              // If set, pulls block until it closes.
	cpus    int

	volumes map[string]map[string]string // The files in each, by path.
	labels  map[string]map[string]string // Those of each volume.
	sizes   map[string]int64             // What a volume holds, if not just those files.
	slow    chan struct{}                // If set, measuring volumes blocks until it closes.
	disk    map[string]int64             // What each container has written.
	cpu     map[string]time.Duration
	mem     map[string]int64
	devices []string // What it can give to containers.
	root    string   // What the runtime says about where it keeps things.
	mapped  bool     // It changes user IDs.
	full    bool     // Its disk has no room.
	unpack  func()   // If set, this happens before files arrive in a container.
	unpacks int      // How often all of them did.
	empty   int      // How many more copies come out empty.
	silent  int      // The same for logs of containers that have ended.

	info  *container.Info                                                // If set, what the machine is.
	scene func(container.Config) (script []string, begin, end time.Time) // If set, what a container does instead of its command, and when.
}

type pull struct {
	image string
	login *container.Login
}

type fakeContainer struct {
	cfg              container.Config
	started, running bool
	code             int
	out              []byte
	files            [][2]string // Name and content, relative to the outputs directory.
	made             []container.File
	begin, end       time.Time
	kill             chan struct{}
	listener         net.Listener // Of its app, if it serves one.
	port             int
}

func newFake() *fakeRuntime {
	f := &fakeRuntime{cs: map[string]*fakeContainer{}, gates: map[string]chan struct{}{}, starts: map[string]int{},
		images: map[string]bool{"img": true, "linked": true, "linked-job": true, "has-job": true}, cpus: 4,
		volumes: map[string]map[string]string{}, labels: map[string]map[string]string{}, sizes: map[string]int64{}, disk: map[string]int64{}, cpu: map[string]time.Duration{}, mem: map[string]int64{}}
	f.changed = sync.NewCond(&f.mu)
	return f
}

func (f *fakeRuntime) gate(key string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gates[key] == nil {
		f.gates[key] = make(chan struct{})
	}
	return f.gates[key]
}

func (f *fakeRuntime) release(key string) { close(f.gate(key)) }

func (f *fakeRuntime) count(run string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts["cfab-"+run]
}

func (f *fakeRuntime) exists(run string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cs["cfab-"+run] != nil
}

func (f *fakeRuntime) running(run string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cs["cfab-"+run]
	return c != nil && c.running
}

// IsLink knows one image with a link in it.
func (f *fakeRuntime) IsLink(_ context.Context, name, path string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	image := f.cs[name].cfg.Image
	return image == "linked" && path == "/workspace" || image == "linked-job" && path == "/job", nil
}

func (f *fakeRuntime) Put(_ context.Context, name string, files ...container.File) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cs[name].made = append(f.cs[name].made, files...)
	return nil
}

// Unpack keeps files with their content. It can be told to refuse them.
func (f *fakeRuntime) Unpack(_ context.Context, name string, archive io.Reader) error {
	f.mu.Lock()
	first := f.unpack
	f.mu.Unlock()
	if first != nil {
		first()
	}
	var files []container.File
	for in := tar.NewReader(archive); ; {
		h, err := in.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		x := container.File{Path: "/" + strings.TrimSuffix(h.Name, "/"), Mode: h.Mode, UID: h.Uid, GID: h.Gid}
		if h.Typeflag == tar.TypeReg {
			if x.Data, err = io.ReadAll(in); err != nil {
				return err
			}
		}
		files = append(files, x)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cs[name]
	switch {
	case c == nil:
		return missing404
	case f.full:
		return &container.Error{Status: 500, Message: "no space left on device"}
	case c.started:
		return &container.Error{Status: 500, Message: "it has started already"}
	}
	c.made = append(c.made, files...)
	f.unpacks++
	return nil
}

// config returns what a run's container was made with.
func (f *fakeRuntime) config(run string) (container.Config, []container.File) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cs["cfab-"+run]
	return c.cfg, c.made
}

func (f *fakeRuntime) Exec(_ context.Context, name string, command ...string) (io.ReadWriteCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cs[name]
	if c == nil || !c.running {
		return nil, missing404
	}
	near, far := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	port := c.port
	go func() { <-c.kill; cancel() }()
	go func() {
		tunnel.Relay(ctx, far, port)
		far.Close()
	}()
	return near, nil
}

func (f *fakeRuntime) DiskUsed(_ context.Context, name string) (written int64, volumes []string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cs[name] == nil {
		return 0, nil, missing404
	}
	for _, m := range f.cs[name].cfg.Mounts {
		if m.Type == "volume" {
			volumes = append(volumes, m.Source)
		}
	}
	return f.disk[strings.TrimPrefix(name, "cfab-")], volumes, nil
}

func (f *fakeRuntime) Use(_ context.Context, name string) (time.Duration, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name = strings.TrimPrefix(name, "cfab-")
	return f.cpu[name], f.mem[name], nil
}

func (f *fakeRuntime) MakeVolume(_ context.Context, name string, labels map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.volumes[name] == nil {
		f.volumes[name], f.labels[name] = map[string]string{}, labels
	}
	return nil
}

func (f *fakeRuntime) RemoveVolume(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.cs {
		for _, m := range c.cfg.Mounts {
			if m.Source == name {
				return &container.Error{Status: 409, Message: "volume in use"}
			}
		}
	}
	delete(f.volumes, name)
	return nil
}

func (f *fakeRuntime) Volumes(_ context.Context, label string) (names []string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key, value, _ := strings.Cut(label, "=")
	for name := range f.volumes {
		if f.labels[name][key] == value {
			names = append(names, name)
		}
	}
	return names, nil
}

func (f *fakeRuntime) VolumeSizes(ctx context.Context) (map[string]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int64{}
	for name, files := range f.volumes {
		n := f.sizes[name]
		for _, data := range files {
			n += int64(len(data))
		}
		out[name] = n
	}
	if slow := f.slow; slow != nil { // The answer is from before.
		f.mu.Unlock()
		defer f.mu.Lock()
		select {
		case <-slow:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return out, nil
}

// grow sets what a volume holds.
func (f *fakeRuntime) grow(volume string, size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sizes[volume] = size
}

// slowly makes measuring volumes take until the function it returns is called.
func (f *fakeRuntime) slowly() (done func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	slow := make(chan struct{})
	f.slow = slow
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.slow = nil
		close(slow)
	}
}

func (f *fakeRuntime) volumeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.volumes)
}

func (f *fakeRuntime) CopyOut(_ context.Context, name, dir string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.empty > 0 {
		f.empty--
		return io.NopCloser(strings.NewReader("")), nil
	}
	c := f.cs[name]
	if c != nil && c.cfg.Image == "has-job" && dir == "/job" {
		return io.NopCloser(bytes.NewReader(tarOf("job", [2]string{}, [2]string{"theirs", "x"}))), nil
	}
	if c == nil || !slices.ContainsFunc(c.made, func(x container.File) bool { return x.Path == dir }) {
		return nil, missing404
	}
	base := path.Base(dir)
	files := append([][2]string{{"", ""}}, c.files...)
	if f.scene != nil {
		return io.NopCloser(bytes.NewReader(tarFrom(c.end, base, files...))), nil
	}
	return io.NopCloser(bytes.NewReader(tarOf(base, files...))), nil
}

// tarOf makes an archive. A name ending in "/" or an empty one is a directory.
func tarOf(base string, files ...[2]string) []byte { return tarFrom(time.Unix(1e9, 0), base, files...) }

func tarFrom(at time.Time, base string, files ...[2]string) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, x := range files {
		h := &tar.Header{Name: base + "/" + x[0], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(x[1])), ModTime: at}
		if strings.HasSuffix(h.Name, "/") {
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		}
		w.WriteHeader(h)
		io.WriteString(w, x[1])
	}
	w.Close()
	return b.Bytes()
}

// cutLog replaces what a container has written, as a runtime does that has
// begun a new file.
func (f *fakeRuntime) cutLog(run, now string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cs["cfab-"+run].out = []byte(now)
}

// lose deletes a container behind the agent's back.
func (f *fakeRuntime) lose(run string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cs["cfab-"+run].running = false
	delete(f.cs, "cfab-"+run)
	f.changed.Broadcast()
}

var missing404 = &container.Error{Status: 404, Message: "no such container"}

func (f *fakeRuntime) Info(context.Context) (container.Info, error) {
	info := container.Info{NCPU: f.cpus, MemTotal: 8 << 30, OSType: "linux", Architecture: "arm64", ServerVersion: "29.0 fake", DockerRootDir: f.root, CDISpecDirs: []string{"/etc/cdi"}}
	if f.info != nil {
		info = *f.info
	}
	for _, d := range f.devices {
		info.DiscoveredDevices = append(info.DiscoveredDevices, container.Device{ID: d})
	}
	if f.mapped {
		info.SecurityOptions = []string{"name=seccomp,profile=default", "name=rootless"}
	}
	return info, nil
}

func (f *fakeRuntime) FindImage(_ context.Context, ref string) ([]string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if at := f.alias[ref]; at != "" {
		return []string{at}, f.images[at], nil
	}
	return []string{ref}, f.images[ref], nil
}

func (f *fakeRuntime) Pull(ctx context.Context, ref string, login *container.Login) error {
	f.mu.Lock()
	f.pulls = append(f.pulls, pull{ref, login})
	want, private := f.private[ref]
	if private && login != nil && *login == want {
		f.images[ref] = true
		f.mu.Unlock()
		return nil
	}
	f.mu.Unlock()
	if private {
		return &container.Error{Status: 500, Message: "unauthorized"}
	}
	if f.pulling != nil {
		select {
		case <-f.pulling:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return &container.Error{Status: 404, Message: "no image " + ref}
}

func (f *fakeRuntime) Create(_ context.Context, cfg container.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cs[cfg.Name] != nil {
		return &container.Error{Status: 409, Message: "name in use"}
	}
	f.cs[cfg.Name] = &fakeContainer{cfg: cfg, kill: make(chan struct{})}
	return nil
}

func (f *fakeRuntime) Start(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cs[name]
	if c == nil {
		return missing404
	}
	f.starts[name]++
	c.started, c.running, c.begin = true, true, time.Now()
	if f.scene != nil {
		c.cfg.Command, c.begin, c.end = f.scene(c.cfg)
	}
	if slices.ContainsFunc(c.cfg.Command, func(step string) bool { return strings.HasPrefix(step, "serve") }) {
		// As with a real container, the port is known before anything listens.
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		c.listener, c.port = l, l.Addr().(*net.TCPAddr).Port
	}
	go f.play(c)
	return nil
}

func (f *fakeRuntime) play(c *fakeContainer) {
	code := 0
script:
	for _, step := range c.cfg.Command {
		verb, arg, _ := strings.Cut(step, ":")
		switch verb {
		case "say":
			f.mu.Lock()
			c.out = append(c.out, arg+"\n"...)
			f.changed.Broadcast()
			f.mu.Unlock()
		case "write":
			name, content, _ := strings.Cut(arg, "=")
			f.mu.Lock()
			c.files = append(c.files, [2]string{name, content})
			f.mu.Unlock()
		case "wait":
			select {
			case <-f.gate(arg):
			case <-c.kill:
				code = 137
				break script
			}
		case "serve": // An app, until the container is stopped. "serve:KEY" is ready once the test calls release(KEY).
			stop := f.serve(c, arg)
			<-c.kill
			stop()
			code = 143
			break script
		case "exit":
			code, _ = strconv.Atoi(arg)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.running, c.code = false, code; c.end.IsZero() {
		c.end = time.Now()
	}
	f.changed.Broadcast()
}

func (f *fakeRuntime) Stop(ctx context.Context, name string, _ time.Duration) error {
	f.mu.Lock()
	c := f.cs[name]
	if c == nil {
		f.mu.Unlock()
		return missing404
	}
	select {
	case <-c.kill:
	default:
		close(c.kill)
	}
	f.mu.Unlock()
	return f.Wait(ctx, name)
}

// until blocks while cond holds, or until ctx ends.
func (f *fakeRuntime) until(ctx context.Context, cond func() bool) error {
	defer context.AfterFunc(ctx, f.changed.Broadcast)()
	for cond() && ctx.Err() == nil {
		f.changed.Wait()
	}
	return ctx.Err()
}

func (f *fakeRuntime) Wait(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.until(ctx, func() bool { return f.cs[name] != nil && f.cs[name].running })
}

func (f *fakeRuntime) Inspect(_ context.Context, name string) (container.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cs[name]
	if c == nil {
		return container.Status{}, missing404
	}
	return container.Status{ID: "id-" + name, Running: c.running, Started: c.started, ExitCode: c.code, StartedAt: c.begin, FinishedAt: c.end}, nil
}

func (f *fakeRuntime) Remove(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.cs, name)
	return nil
}

func (f *fakeRuntime) List(_ context.Context, label string) ([]map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k, v, _ := strings.Cut(label, "=")
	var out []map[string]string
	for _, c := range f.cs {
		if c.cfg.Labels[k] == v {
			out = append(out, c.cfg.Labels)
		}
	}
	return out, nil
}

func (f *fakeRuntime) Logs(_ context.Context, name string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cs[name] == nil {
		return nil, missing404
	}
	if f.silent > 0 && !f.cs[name].running {
		f.silent--
		return io.NopCloser(strings.NewReader("")), nil
	}
	return io.NopCloser(bytes.NewReader(bytes.Clone(f.cs[name].out))), nil
}
