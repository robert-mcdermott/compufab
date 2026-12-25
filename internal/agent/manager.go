// Package agent runs containers on a worker and reports on them. It decides
// nothing: the server says what should run, and the agent makes it so.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
	"compufab/internal/pki"
)

const (
	runLabel  = "cfab.run"
	nodeLabel = "cfab.node"
	stopGrace = 10 * time.Second
)

// Runtime is the part of a container runtime the agent uses.
type Runtime interface {
	Info(context.Context) (container.Info, error)
	HasImage(ctx context.Context, ref string) (bool, error)
	Pull(ctx context.Context, ref string) error
	Create(context.Context, container.Config) error
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string, grace time.Duration) error
	Wait(ctx context.Context, name string) error
	Inspect(ctx context.Context, name string) (container.Status, error)
	Remove(ctx context.Context, name string) error
	List(ctx context.Context, label string) ([]map[string]string, error)
	Logs(ctx context.Context, name string) (io.ReadCloser, error)
}

// record is what the agent remembers about a run across restarts.
type record struct {
	api.RunStatus
	Spec api.RunSpec `json:"spec"`
	// Launched is saved just before the container starts. From then on a
	// missing container means its work is lost, never that it should be
	// started again.
	Launched      bool `json:"launched"`
	StopRequested bool `json:"stop_requested"`
}

type run struct {
	id   string
	rec  record        // Guarded by Manager.mu.
	stop chan struct{} // Closed when a stop is requested.
}

// Manager owns every run on this node.
type Manager struct {
	ctx    context.Context
	rt     Runtime
	dir    string
	nodeID string
	log    *slog.Logger

	wg      sync.WaitGroup
	mu      sync.Mutex
	runs    map[string]*run
	changed chan struct{} // Closed and replaced on every change.
}

// NewManager loads saved runs, finds their containers again and carries on
// with them. Work continues until ctx ends; containers outlive it.
func NewManager(ctx context.Context, rt Runtime, dir, nodeID string, log *slog.Logger) (*Manager, error) {
	m := &Manager{ctx: ctx, rt: rt, dir: dir, nodeID: nodeID, log: log,
		runs: map[string]*run{}, changed: make(chan struct{})}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		var rec record
		data, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(data, &rec)
		}
		if err != nil || rec.ID+".json" != filepath.Base(f) {
			return nil, fmt.Errorf("cannot read saved run %s: %v", f, err)
		}
		m.add(rec)
	}
	// Containers without a saved record still belong to us. Adopt them, so
	// that losing the state directory does not lose their results.
	found, err := rt.List(ctx, nodeLabel+"="+nodeID)
	if err != nil {
		return nil, err
	}
	for _, labels := range found {
		id := labels[runLabel]
		if _, known := m.runs[id]; known || !ValidID(id) {
			continue
		}
		log.Warn("adopting a container with no saved record", "run", id)
		m.add(record{RunStatus: api.RunStatus{ID: id, State: api.Running}, Launched: true})
	}
	for _, r := range m.runs {
		m.start(r)
	}
	return m, nil
}

// ValidID guards file and container names.
func ValidID(id string) bool {
	return len(id) >= 4 && len(id) <= 40 && !strings.ContainsFunc(id, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
}

func (m *Manager) add(rec record) *run {
	r := &run{id: rec.ID, rec: rec, stop: make(chan struct{})}
	if rec.StopRequested {
		close(r.stop)
	}
	m.runs[rec.ID] = r
	return r
}

func (m *Manager) start(r *run) {
	if r.rec.State.Final() {
		return
	}
	m.wg.Go(func() { m.drive(r) })
}

// Wait returns when all background work has stopped after ctx ended.
func (m *Manager) Wait() { m.wg.Wait() }

// Snapshot returns the state of every run, and a channel that closes when it
// is out of date.
func (m *Manager) Snapshot() ([]api.RunStatus, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]api.RunStatus, 0, len(m.runs))
	for _, r := range m.runs {
		out = append(out, r.rec.RunStatus)
	}
	slices.SortFunc(out, func(a, b api.RunStatus) int { return strings.Compare(a.ID, b.ID) })
	return out, m.changed
}

var (
	errUnknown = errors.New("no such run on this node")
	errBusy    = errors.New("the run has not finished")
)

// Ensure accepts a run. Asking again for the same one changes nothing.
func (m *Manager) Ensure(id string, spec api.RunSpec) error {
	if !ValidID(id) {
		return errors.New("bad run id")
	}
	if err := spec.Normalize(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.runs[id]; ok {
		return nil
	}
	rec := record{RunStatus: api.RunStatus{ID: id, State: api.Preparing}, Spec: spec}
	if err := m.save(rec); err != nil {
		return err // Never accept a run we could forget.
	}
	r := m.add(rec)
	m.start(r)
	m.announce()
	return nil
}

// Stop asks a run to end. It returns at once.
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return errUnknown
	}
	if r.rec.StopRequested || r.rec.State.Final() {
		return nil
	}
	rec := r.rec
	rec.StopRequested = true
	if err := m.save(rec); err != nil {
		return err
	}
	r.rec = rec
	close(r.stop)
	return nil
}

// Forget removes a finished run and its container.
func (m *Manager) Forget(ctx context.Context, id string) error {
	m.mu.Lock()
	r, ok := m.runs[id]
	final := ok && r.rec.State.Final()
	m.mu.Unlock()
	if !ok {
		return nil
	}
	if !final {
		return errBusy
	}
	if err := m.rt.Remove(ctx, containerName(id)); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.Remove(m.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	delete(m.runs, id)
	m.announce()
	return nil
}

// Logs copies the run's output to w, starting at byte offset, and returns nil
// only once the run has finished and everything was copied.
//
// It rereads the log from the start each time instead of asking the runtime to
// follow it, because Podman (5.6 at least) drops lines when following a
// busy log. Waiting ten times as long as the last read took keeps the cost of
// this under a tenth of one core, however large the log is.
func (m *Manager) Logs(ctx context.Context, id string, offset int64, w io.Writer) error {
	m.mu.Lock()
	r, ok := m.runs[id]
	m.mu.Unlock()
	if !ok {
		return errUnknown
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make(chan struct{})
	go func() {
		if m.untilFinal(ctx, r) {
			close(ended)
		}
	}()
	for {
		// Check for the end before reading, or the last lines could be missed.
		rec, began := m.get(r), time.Now()
		final := rec.State.Final()
		if !rec.Launched {
			if final {
				return nil // It never started, so it wrote nothing.
			}
			return errBusy
		}
		n, err := m.copyLog(ctx, id, offset, w)
		offset += n
		if err != nil && !(final && container.NotFound(err)) {
			return err
		}
		if final {
			return nil
		}
		select {
		case <-time.After(max(500*time.Millisecond, 10*time.Since(began))):
		case <-ended:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (m *Manager) copyLog(ctx context.Context, id string, offset int64, w io.Writer) (int64, error) {
	src, err := m.rt.Logs(ctx, containerName(id))
	if err != nil {
		return 0, err
	}
	defer src.Close()
	if _, err := io.CopyN(io.Discard, src, offset); err == io.EOF {
		return 0, nil // Nothing new.
	} else if err != nil {
		return 0, err
	}
	return io.Copy(w, src)
}

// untilFinal waits for a run to end. It returns false if ctx ends first.
func (m *Manager) untilFinal(ctx context.Context, r *run) bool {
	for {
		m.mu.Lock()
		final, changed := r.rec.State.Final(), m.changed
		m.mu.Unlock()
		if final {
			return true
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}

func containerName(id string) string     { return "cfab-" + id }
func (m *Manager) path(id string) string { return filepath.Join(m.dir, id+".json") }

func (m *Manager) save(rec record) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return pki.WriteFile(m.path(rec.ID), data)
}

func (m *Manager) announce() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// update changes a record, saves it and tells the server.
func (m *Manager) update(r *run, change func(*record)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := r.rec
	change(&rec)
	if err := m.save(rec); err != nil {
		return err
	}
	r.rec = rec
	m.announce()
	return nil
}

func (m *Manager) get(r *run) record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return r.rec
}

// drive takes one run to its end. Each step looks at what is really there
// first, so it is safe to resume from any point.
func (m *Manager) drive(r *run) {
	for wait := 500 * time.Millisecond; ; wait = min(wait*2, 15*time.Second) {
		done, err := m.step(r)
		if done || m.ctx.Err() != nil {
			return
		}
		if err == nil {
			wait = 250 * time.Millisecond
			time.Sleep(20 * time.Millisecond) // A runtime may briefly report old state.
			continue
		}
		m.log.Warn("will try again", "run", r.id, "error", err)
		select {
		case <-time.After(wait):
		case <-m.ctx.Done():
			return
		}
	}
}

func (m *Manager) finish(r *run, state api.State, reason string, code *int, started, ended time.Time) (bool, error) {
	if ended.Year() < 1971 {
		ended = time.Now()
	}
	err := m.update(r, func(rec *record) {
		rec.State, rec.Reason, rec.ExitCode = state, reason, code
		if started.Year() > 1970 {
			rec.StartedAt = &started
		}
		rec.FinishedAt = &ended
	})
	m.log.Info("run finished", "run", r.id, "state", state, "reason", reason)
	return err == nil, err
}

// step moves the run forward. An error means "try again".
func (m *Manager) step(r *run) (done bool, err error) {
	rec := m.get(r)
	name := containerName(rec.ID)
	none := time.Time{}
	st, err := m.rt.Inspect(m.ctx, name)
	switch {
	case container.NotFound(err):
		if rec.Launched {
			return m.finish(r, api.Failed, "its container disappeared from the node", nil, none, none)
		}
		if rec.StopRequested {
			return m.finish(r, api.Cancelled, "", nil, none, none)
		}
		return m.create(r, rec)
	case err != nil:
		return false, err
	}

	if !st.Started {
		if rec.StopRequested {
			return m.finish(r, api.Cancelled, "", nil, none, none)
		}
		if err := m.update(r, func(rec *record) { rec.Launched = true }); err != nil {
			return false, err
		}
		if err := m.rt.Start(m.ctx, name); container.Refused(err) {
			return m.finish(r, api.Failed, "could not start: "+err.Error(), nil, none, none)
		} else if err != nil {
			return false, err
		}
		if st, err = m.rt.Inspect(m.ctx, name); err != nil {
			return false, err
		}
	}

	if st.Running {
		if rec.State != api.Running {
			if err := m.update(r, func(rec *record) { rec.State, rec.StartedAt = api.Running, &st.StartedAt }); err != nil {
				return false, err
			}
		}
		return false, m.waitOrStop(r, name)
	}

	code := st.ExitCode
	switch {
	case m.get(r).StopRequested:
		return m.finish(r, api.Cancelled, "", &code, st.StartedAt, st.FinishedAt)
	case st.OOMKilled:
		return m.finish(r, api.Failed, "ran out of memory (limit "+rec.Spec.Memory.Human()+")", &code, st.StartedAt, st.FinishedAt)
	case code != 0:
		return m.finish(r, api.Failed, fmt.Sprintf("exited with code %d", code), &code, st.StartedAt, st.FinishedAt)
	}
	return m.finish(r, api.Succeeded, "", &code, st.StartedAt, st.FinishedAt)
}

func (m *Manager) create(r *run, rec record) (bool, error) {
	fail := func(what string, err error) (bool, error) {
		if m.get(r).StopRequested {
			return m.finish(r, api.Cancelled, "", nil, time.Time{}, time.Time{})
		}
		if !container.Refused(err) {
			return false, err
		}
		return m.finish(r, api.Failed, what+": "+err.Error(), nil, time.Time{}, time.Time{})
	}
	// A stop request interrupts a long download.
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	go func() {
		select {
		case <-r.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	have, err := m.rt.HasImage(ctx, rec.Spec.Image)
	if err != nil {
		return fail("could not check the image", err)
	}
	if !have {
		if err := m.rt.Pull(ctx, rec.Spec.Image); err != nil {
			return fail("could not download the image", err)
		}
	}
	env := []string{"CFAB_RUN_ID=" + rec.ID}
	for k, v := range rec.Spec.Env {
		env = append(env, k+"="+v)
	}
	slices.Sort(env)
	err = m.rt.Create(ctx, container.Config{
		Name: containerName(rec.ID), Image: rec.Spec.Image, Command: rec.Spec.Command, Env: env,
		Labels:    map[string]string{runLabel: rec.ID, nodeLabel: m.nodeID},
		MilliCPUs: rec.Spec.MilliCPUs(), Memory: int64(rec.Spec.Memory),
	})
	if err != nil && !container.Conflict(err) { // A conflict means it exists already.
		return fail("could not create the container", err)
	}
	return false, nil
}

// waitOrStop returns when the container has exited, stopping it on request.
func (m *Manager) waitOrStop(r *run, name string) error {
	exited := make(chan error, 1)
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	go func() { exited <- m.rt.Wait(ctx, name) }()
	select {
	case err := <-exited:
		return err
	case <-r.stop:
		if err := m.rt.Stop(ctx, name, stopGrace); err != nil && !container.NotFound(err) {
			return err
		}
		return <-exited
	}
}
