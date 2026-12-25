package server

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"compufab/internal/container"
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
	pulling chan struct{} // If set, pulls block until it closes.
	cpus    int
}

type fakeContainer struct {
	cfg              container.Config
	started, running bool
	code             int
	out              []byte
	files            [][2]string // Name and content, relative to the outputs directory.
	made             string      // The outputs directory.
	begin, end       time.Time
	kill             chan struct{}
}

func newFake() *fakeRuntime {
	f := &fakeRuntime{cs: map[string]*fakeContainer{}, gates: map[string]chan struct{}{}, starts: map[string]int{},
		images: map[string]bool{"img": true}, cpus: 4}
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

func (f *fakeRuntime) MakeDir(_ context.Context, name, dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cs[name].made = dir
	return nil
}

func (f *fakeRuntime) CopyOut(_ context.Context, name, dir string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cs[name]
	if c == nil || c.made != dir {
		return nil, missing404
	}
	base := path.Base(dir)
	files := append([][2]string{{"", ""}}, c.files...)
	return io.NopCloser(bytes.NewReader(tarOf(base, files...))), nil
}

// tarOf makes an archive. A name ending in "/" or an empty one is a directory.
func tarOf(base string, files ...[2]string) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, x := range files {
		h := &tar.Header{Name: base + "/" + x[0], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(x[1])), ModTime: time.Unix(1e9, 0)}
		if strings.HasSuffix(h.Name, "/") {
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		}
		w.WriteHeader(h)
		io.WriteString(w, x[1])
	}
	w.Close()
	return b.Bytes()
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
	return container.Info{NCPU: f.cpus, MemTotal: 8 << 30, OSType: "linux", Architecture: "arm64", ServerVersion: "fake"}, nil
}

func (f *fakeRuntime) HasImage(_ context.Context, ref string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.images[ref], nil
}

func (f *fakeRuntime) Pull(ctx context.Context, ref string) error {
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
		case "exit":
			code, _ = strconv.Atoi(arg)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	c.running, c.code, c.end = false, code, time.Now()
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
	return container.Status{Running: c.running, Started: c.started, ExitCode: c.code, StartedAt: c.begin, FinishedAt: c.end}, nil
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
	return io.NopCloser(bytes.NewReader(bytes.Clone(f.cs[name].out))), nil
}
