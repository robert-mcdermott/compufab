package agent

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
	"compufab/internal/tunnel"
)

// This file looks after runs while they go: it connects to apps, notices when
// they are ready or busy, and measures the disk space that runs use.

// Helper returns the program that is copied into an app's container to
// connect to the app from inside. It is cfab itself, started as "cfab relay".
var Helper = func() ([]byte, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("apps need the agent to run on Linux")
	}
	data, err := os.ReadFile("/proc/self/exe") // Works even while cfab is being replaced.
	if err != nil {
		return nil, err
	}
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP { // It would need this machine's libraries, which images do not have.
			return nil, errors.New("its cfab was built with cgo; build it with CGO_ENABLED=0 to run apps")
		}
	}
	return data, nil
}

const (
	helperPath = "/.cfab-relay"
	homePath   = "/home/cfab" // For runs under a user's own IDs, which own nothing in the image.
)

// link returns the connection to the helper in a run's container, and starts
// one if there is none.
func (m *Manager) link(ctx context.Context, r *run) (*tunnel.Peer, error) {
	r.linking.Lock()
	defer r.linking.Unlock()
	if r.peer != nil {
		select {
		case <-r.peer.Done():
		default:
			return r.peer, nil
		}
	}
	rw, err := m.rt.Exec(ctx, containerName(r.id), helperPath, "relay", strconv.Itoa(m.get(r).Spec.App.Port))
	if err != nil {
		return nil, err
	}
	r.peer = tunnel.NewPeer(tunnel.Conn(rw))
	return r.peer, nil
}

// Dial connects to a running app.
func (m *Manager) Dial(ctx context.Context, id string) (net.Conn, error) {
	m.mu.Lock()
	r, ok := m.runs[id]
	m.mu.Unlock()
	if !ok {
		return nil, errUnknown
	}
	if rec := m.get(r); rec.Spec.App == nil || rec.State != api.Running {
		return nil, errNoApp
	}
	return m.dial(ctx, r)
}

func (m *Manager) dial(ctx context.Context, r *run) (net.Conn, error) {
	p, err := m.link(ctx, r)
	if err != nil {
		return nil, err
	}
	return p.Dial(ctx, "/connect")
}

// awaitReady asks an app whether it can be used until it says yes.
func (m *Manager) awaitReady(ctx context.Context, r *run) {
	app := m.get(r).Spec.App
	hc := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return m.dial(ctx, r) }},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	began, told := time.Now(), false
	for wait := 200 * time.Millisecond; ; wait = min(wait*3/2, 2*time.Second) {
		req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://localhost:%d%s", app.Port, app.Ready), nil)
		if err == nil {
			var resp *http.Response
			if resp, err = hc.Do(req); err == nil {
				resp.Body.Close()
				if resp.StatusCode < 400 {
					break
				}
				err = fmt.Errorf("%s answers with status %d", app.Ready, resp.StatusCode)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if !told && time.Since(began) > time.Minute {
			told = true
			m.log.Warn("an app is not ready yet", "run", r.id, "error", err)
			m.update(r, func(rec *record) {
				rec.Reason = fmt.Sprintf("it does not answer on port %d yet; its output may say why", app.Port)
			})
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
	now := time.Now()
	for m.update(r, func(rec *record) { rec.ReadyAt, rec.Reason = &now, "" }) != nil {
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
	}
	m.log.Info("app ready", "run", r.id, "took", time.Since(began).Round(time.Millisecond))
}

// An app counts as busy while it uses more than this much of one CPU, or of
// its GPUs. An idle one uses around a hundredth.
const busyShare = 0.05

const measureEvery = 10 * time.Second

// watchUse measures what a run takes of the machine. It also notes whether an
// app is computing something, so that it is not taken for unused while it works
// on its own.
func (m *Manager) watchUse(ctx context.Context, r *run) {
	app, every := m.get(r).Spec.App, measureEvery
	if app != nil && app.IdleAfter > 0 {
		every = min(every, max(time.Second, time.Duration(app.IdleAfter)/4))
	}
	var last time.Duration
	var at time.Time
	for pause := time.Second; ; pause = min(every, 2*pause) { // The first numbers are wanted soon.
		if used, memory, err := m.rt.Use(ctx, containerName(r.id)); err == nil {
			now := time.Now()
			if !at.IsZero() { // It takes two looks to tell how fast it goes.
				cpus := max(0, float64(used-last)/float64(now.Sub(at)))
				m.mu.Lock()
				if !r.rec.State.Final() { // Not worth saving. It goes out with the next report.
					r.rec.Use = &api.Use{CPUs: math.Round(cpus*100) / 100, Memory: api.Bytes(memory)}
					r.rec.Busy = app != nil && (cpus > busyShare || r.rec.GPU != nil && r.rec.GPU.Percent >= 100*busyShare)
				}
				m.mu.Unlock()
			}
			last, at = used, now
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return
		}
	}
}

// watchDisk returns how much a run has written once that is too much. Most
// filesystems cannot enforce a limit for one container, so this measures. How
// long it waits depends on how long measuring takes.
func (m *Manager) watchDisk(ctx context.Context, r *run) (used api.Bytes, over bool) {
	spec := m.get(r).Spec
	limit := int64(spec.Disk)
	if spec.App != nil {
		limit += 32 << 20 // The helper is not theirs to pay for.
	}
	for {
		began := time.Now()
		n, volumes, err := m.rt.DiskUsed(ctx, containerName(r.id))
		if err == nil && len(volumes) > 0 {
			var sizes map[string]int64
			sizes, err = m.volumes.sizes(ctx, m.rt)
			for _, v := range volumes {
				n += sizes[v]
			}
		}
		if err == nil && n > limit {
			return api.Bytes(n), true
		}
		select {
		case <-time.After(max(measureEvery/4, 20*time.Since(began))):
		case <-ctx.Done():
			return 0, false
		}
	}
}

// volumeSizes shares one measurement of all volumes between runs, because the
// runtime can only measure all of them at once.
type volumeSizes struct {
	busy  chan struct{} // Holds one token.
	last  map[string]int64
	until time.Time
}

func (v *volumeSizes) sizes(ctx context.Context, rt Runtime) (map[string]int64, error) {
	select {
	case v.busy <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-v.busy }()
	if time.Now().Before(v.until) {
		return v.last, nil
	}
	began := time.Now()
	got, err := rt.VolumeSizes(ctx)
	if err != nil {
		return nil, err
	}
	v.last, v.until = got, time.Now().Add(max(measureEvery/2, 20*time.Since(began)))
	return got, nil
}

// files are what a run's container needs before it starts.
func (m *Manager) files(rec record) ([]container.File, error) {
	var out []container.File
	if rec.Spec.Outputs != "" { // Empty only in records from before outputs existed.
		out = append(out, container.File{Path: rec.Spec.Outputs, Mode: 0o1777})
	}
	if rec.Spec.Volume != "" {
		out = append(out, container.File{Path: rec.Spec.WorkspacePath, Mode: 0o777}) // Images differ in the user they run as.
	}
	if id := rec.Spec.Identity; id != nil {
		out = append(out, container.File{Path: homePath, Mode: 0o700, UID: id.UID, GID: id.GID})
	}
	if rec.Spec.App != nil {
		data, err := Helper()
		if err != nil {
			return nil, err
		}
		out = append(out, container.File{Path: helperPath, Mode: 0o755, Data: data})
	}
	return out, nil
}

// RemoveVolume deletes a workspace from this machine.
func (m *Manager) RemoveVolume(ctx context.Context, name string) error {
	if !volumeName.MatchString(name) {
		return errors.New("bad volume name")
	}
	err := m.rt.RemoveVolume(ctx, name)
	if container.Conflict(err) {
		return errBusy
	}
	return err
}
