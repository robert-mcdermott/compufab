// Package agent runs containers on a worker and reports on them. It decides
// nothing: the server says what should run, and the agent makes it so.
package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

const (
	runLabel  = "cfab.run"
	nodeLabel = "cfab.node"
	specLabel = "cfab.spec"
	stopGrace = 10 * time.Second
)

// Runtime is the part of a container runtime the agent uses.
type Runtime interface {
	Info(context.Context) (container.Info, error)
	FindImage(ctx context.Context, ref string) (names []string, found bool, err error)
	Pull(ctx context.Context, ref string, login *container.Login) error
	Create(context.Context, container.Config) error
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string, grace time.Duration) error
	Wait(ctx context.Context, name string) error
	Inspect(ctx context.Context, name string) (container.Status, error)
	Remove(ctx context.Context, name string) error
	List(ctx context.Context, label string) ([]map[string]string, error)
	Logs(ctx context.Context, name string) (io.ReadCloser, error)
	IsLink(ctx context.Context, name, path string) (bool, error)
	Put(ctx context.Context, name string, files ...container.File) error
	Unpack(ctx context.Context, name string, archive io.Reader) error
	CopyOut(ctx context.Context, name, dir string) (io.ReadCloser, error)
	Exec(ctx context.Context, name string, command ...string) (io.ReadWriteCloser, error)
	DiskUsed(ctx context.Context, name string) (written int64, volumes []string, err error)
	Use(ctx context.Context, name string) (cpu time.Duration, memory int64, err error)
	MakeVolume(ctx context.Context, name string, labels map[string]string) error
	RemoveVolume(ctx context.Context, name string) error
	Volumes(ctx context.Context, label string) ([]string, error)
	VolumeSizes(ctx context.Context) (map[string]int64, error)
}

var volumeName = regexp.MustCompile(`^cfab-[a-z0-9-]{1,60}$`)

// record is what the agent remembers about a run across restarts.
type record struct {
	api.RunStatus
	Spec api.Assignment `json:"spec"`
	// Launched is saved just before the container starts. From then on a
	// missing container means its work is lost, never that it should be
	// started again.
	Launched      bool   `json:"launched"`
	Boot          string `json:"boot,omitempty"` // Which start of the machine it ran under.
	StopRequested bool   `json:"stop_requested"`
	Evicted       bool   `json:"evicted,omitempty"`
	EvictedWhy    string `json:"evicted_why,omitempty"` // Older records lack it.
	TimedOut      bool   `json:"timed_out,omitempty"`

	Filled     bool   `json:"filled,omitempty"`      // The files that were sent with it are in its container.
	FillFailed string `json:"fill_failed,omitempty"` // Why they cannot get there.

	DiskUsed api.Bytes `json:"disk_used,omitempty"` // Set if it was too much.
	MemUsed  api.Bytes `json:"mem_used,omitempty"`  // The same, for memory that no container limit covers.

	GPUTime float64 `json:"gpu_time,omitempty"` // Seconds measured, and the sum over them of how busy its GPUs were.
	GPUBusy float64 `json:"gpu_busy,omitempty"`
}

type run struct {
	id   string
	rec  record        // Guarded by Manager.mu.
	stop chan struct{} // Closed when it has to end early.

	linking sync.Mutex
	peer    *tunnel.Peer // To the helper in an app's container. Guarded by linking.

	filling sync.Mutex // Held while its files arrive.

	login *api.Login // For downloading its image, until that begins. Never saved. Guarded by Manager.mu.
}

// Manager owns every run on this node.
type Manager struct {
	ctx    context.Context
	rt     Runtime
	dir    string
	nodeID string
	log    *slog.Logger
	gpus   *gpuWatch
	policy func() (api.NodeInfo, error) // The machine, and what its owner allows at this moment.
	shares func(name, user string) (path string, err error)
	boot   string

	volumes volumes

	wg       sync.WaitGroup
	mu       sync.Mutex
	runs     map[string]*run
	declined map[string]error // Assignments refused, so that a late copy is refused too.
	changed  chan struct{}    // Closed and replaced on every change.
}

// NewManager loads saved runs, finds their containers again and carries on
// with them. Work continues until ctx ends; containers outlive it.
func NewManager(ctx context.Context, rt Runtime, dir, nodeID string, gpus *gpuWatch, policy func() (api.NodeInfo, error),
	shares func(name, user string) (string, error), log *slog.Logger) (*Manager, error) {
	m := &Manager{ctx: ctx, rt: rt, dir: dir, nodeID: nodeID, log: log, gpus: gpus, policy: policy, shares: shares, boot: bootID(),
		runs: map[string]*run{}, declined: map[string]error{}, changed: make(chan struct{})}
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
		rec.WantsLogin = false // It asks again if it still does.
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
		_, known := m.runs[id]
		if _, _, ok := api.ParseAssignment(id); known || !ok {
			continue
		}
		log.Warn("adopting a container with no saved record", "run", id)
		rec := record{RunStatus: api.RunStatus{ID: id, State: api.Running}, Launched: true}
		json.Unmarshal([]byte(labels[specLabel]), &rec.Spec) // Without it, only limits and outputs are lost.
		m.add(rec)
	}
	m.loadKept()
	m.wg.Go(m.watchVolumes)
	for _, r := range m.runs {
		m.start(r)
	}
	return m, nil
}

// bootID identifies this start of the machine. It is empty where the system
// does not provide one.
var bootID = func() string {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b))
}

func (m *Manager) add(rec record) *run {
	r := &run{id: rec.ID, rec: rec, stop: make(chan struct{})}
	if rec.StopRequested || rec.Evicted {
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

// idle reports whether no run is unfinished.
func (m *Manager) idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runs {
		if !r.rec.State.Final() {
			return false
		}
	}
	return true
}

// Wait returns when all background work has stopped after ctx ended.
func (m *Manager) Wait() {
	m.mu.Lock() // A run that is being accepted right now counts too. See Ensure.
	m.mu.Unlock()
	m.wg.Wait()
}

// Snapshot returns the state of every run, what each workspace holds, and a
// channel that closes when that is out of date.
func (m *Manager) Snapshot() ([]api.RunStatus, map[string]api.Bytes, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]api.RunStatus, 0, len(m.runs))
	for _, r := range m.runs {
		st, spec := r.rec.RunStatus, r.rec.Spec
		if !st.State.Final() {
			st.Holds = &api.Holding{Amount: api.Amount{CPUs: spec.CPUs, Memory: spec.MemoryOn(spec.Devices), Disk: spec.Disk, GPUs: len(spec.Devices)}}
			for _, g := range spec.Devices {
				st.Holds.Devices = append(st.Holds.Devices, g.ID)
			}
		}
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b api.RunStatus) int { return strings.Compare(a.ID, b.ID) })
	return out, m.volumes.kept, m.changed // Nobody changes that map. It is replaced.
}

var (
	errUnknown   = errors.New("no such run on this node")
	errNoOutputs = errors.New("the run left no outputs")
	errBusy      = errors.New("the run has not finished")
	errNoApp     = errors.New("no app is running here")
)

// decline is the owner's "no" to an assignment.
type decline struct{ why string }

func (e *decline) Error() string { return e.why }

// allowed checks a new run against the owner's offer. The server has already
// done so, but the owner's word must not depend on the server.
func (m *Manager) allowed(spec *api.Assignment) error {
	node, err := m.policy()
	offer := node.Offer
	switch {
	case err != nil:
		return &decline{err.Error()}
	case offer.Paused && offer.Lending != nil && offer.Lending.From != nil:
		return &decline{"the machine's owner does not lend it at this hour"}
	case offer.Paused:
		return &decline{"the machine's owner has paused it"}
	case !offer.Allows(spec.Image):
		return &decline{"the machine's owner does not allow this image"}
	case spec.Share != "" && !slices.Contains(offer.Shares, spec.Share):
		return &decline{"the machine does not have the shared storage " + spec.Share}
	}
	if spec.App != nil {
		if _, err := Helper(); err != nil {
			return &decline{err.Error()}
		}
	}
	if err := gpuTrouble(*spec, node, m.runs); err != nil {
		return err
	}
	for i, d := range spec.Devices { // Whether they use the machine's memory is not for the server to say.
		own := node.GPUs[slices.IndexFunc(node.GPUs, func(g api.GPU) bool { return g.ID == d.ID })]
		spec.Devices[i].Memory, spec.Devices[i].SharesMemory = own.Memory, own.SharesMemory
	}
	cpus, mem := spec.MilliCPUs(), spec.MemoryOn(spec.Devices)
	for _, r := range m.runs {
		if !r.rec.State.Final() {
			cpus, mem = cpus+r.rec.Spec.MilliCPUs(), mem+r.rec.Spec.MemoryOn(r.rec.Spec.Devices)
		}
	}
	if cpus > offer.MilliCPUs() || mem > offer.Memory {
		return &decline{fmt.Sprintf("this would take more than the machine's owner offers (%g CPUs, %s)", offer.CPUs, offer.Memory.Human())}
	}
	if disk, more := m.diskWith(spec); offer.Disk > 0 && more > 0 && disk > offer.Disk {
		return &decline{fmt.Sprintf("this and the workspaces there would take more disk space than the machine's owner offers (%s)", offer.Disk.Human())}
	}
	return nil
}

// Ensure accepts a run. Asking again for the same one changes nothing.
func (m *Manager) Ensure(id string, spec api.Assignment) error {
	if _, _, ok := api.ParseAssignment(id); !ok {
		return errors.New("bad run id")
	}
	if err := spec.Normalize(); err != nil {
		return err
	}
	// Someone's files must never quietly go somewhere that is deleted later,
	// or be written under the wrong IDs.
	switch {
	case (spec.Workspace != "") != (spec.Volume != "" || spec.Share != ""), spec.Volume != "" && spec.Share != "":
		return &api.FieldError{Field: "workspace", Message: "the server did not say where it is"}
	case spec.Volume != "" && !volumeName.MatchString(spec.Volume):
		return &api.FieldError{Field: "workspace", Message: "bad volume name"}
	case spec.Share != "" && spec.Identity == nil:
		return &api.FieldError{Field: "workspace", Message: "shared storage needs a user ID"}
	}
	if spec.Share != "" { // Its owner's word again, whatever the server calls the workspace.
		if err := spec.CheckShared(); err != nil {
			return err
		}
	}
	if len(spec.Devices) != spec.GPUs {
		return &api.FieldError{Field: "gpus", Message: "the server did not say which ones"}
	}
	if spec.Identity != nil {
		if err := spec.Identity.Check(); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.runs[id]; ok {
		return nil
	}
	if err := m.ctx.Err(); err != nil { // The agent is about to end.
		return err
	}
	if err := m.declined[id]; err != nil {
		return err
	}
	if err := m.allowed(&spec); err != nil {
		m.declined[id] = err
		m.log.Info("declined", "run", id, "reason", err)
		return err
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
	return m.halt(r, func(rec *record) { rec.StopRequested = true })
}

// EvictAll ends every run because the owner wants the machine back.
func (m *Manager) EvictAll(why string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var errs []error
	for _, r := range m.runs {
		errs = append(errs, m.halt(r, func(rec *record) { rec.Evicted, rec.EvictedWhy = true, cmp.Or(rec.EvictedWhy, why) }))
	}
	return errors.Join(errs...)
}

// halt records why a run must end early and wakes its driver.
func (m *Manager) halt(r *run, why func(*record)) error {
	rec := r.rec
	why(&rec)
	if rec.State.Final() || rec.StopRequested == r.rec.StopRequested && rec.Evicted == r.rec.Evicted {
		return nil
	}
	if err := m.save(rec); err != nil {
		return err
	}
	if !r.rec.StopRequested && !r.rec.Evicted {
		close(r.stop)
	}
	r.rec = rec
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
	for again, cut := 0, 0; ; {
		// Check for the end before reading, or the last lines could be missed.
		rec, began := m.get(r), time.Now()
		final := rec.State.Final()
		if !rec.Launched {
			if final {
				return nil // It never started, so it wrote nothing.
			}
			return errBusy
		}
		had, n, err := m.copyLog(ctx, id, offset, w)
		short := had == 0 || had < offset
		if err == nil && !final && had > 0 && had < offset {
			// The runtime began anew, because the log had become too long. One
			// more look makes sure of that.
			if cut++; cut == 2 {
				offset, cut = 0, 0
				continue
			}
		} else {
			offset, cut = offset+n, 0
		}
		if err != nil && !(final && container.NotFound(err)) {
			return err
		}
		if final && (!short || err != nil || again == 2) {
			return nil
		} else if final { // Podman (5.6 at least) sometimes sends nothing, though there is something.
			again++
			select {
			case <-time.After(200 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		select {
		case <-time.After(max(500*time.Millisecond, 10*time.Since(began))):
		case <-ended:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// copyLog copies what comes after offset in a log. It returns how much there
// was in all, and how much of that was new.
func (m *Manager) copyLog(ctx context.Context, id string, offset int64, w io.Writer) (had, n int64, err error) {
	src, err := m.rt.Logs(ctx, containerName(id))
	if err != nil {
		return 0, 0, err
	}
	defer src.Close()
	if had, err = io.CopyN(io.Discard, src, offset); err == io.EOF {
		return had, 0, nil
	} else if err != nil {
		return had, 0, err
	}
	n, err = io.Copy(w, src)
	return had + n, n, err
}

// Outputs opens the files a finished run left behind, as a tar archive.
func (m *Manager) Outputs(ctx context.Context, id string) (io.ReadCloser, error) {
	m.mu.Lock()
	r, ok := m.runs[id]
	m.mu.Unlock()
	if !ok {
		return nil, errUnknown
	}
	rec := m.get(r)
	if !rec.State.Final() {
		return nil, errBusy
	}
	if !rec.Launched || rec.Spec.Outputs == "" {
		return nil, errNoOutputs
	}
	if rec.Spec.Share != "" && rec.Spec.CheckShared() != nil { // From before this was checked at the start.
		return nil, errNoOutputs
	}
	src, err := m.rt.CopyOut(ctx, containerName(id), rec.Spec.Outputs)
	if container.NotFound(err) {
		return nil, errNoOutputs
	}
	return src, err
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

// Announce makes the agent report again soon.
func (m *Manager) Announce() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.announce()
}

// update changes a record, saves it and tells the server.
func (m *Manager) update(r *run, change func(*record)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.rec.State.Final() {
		if _, ok := m.runs[r.id]; !ok {
			return nil // It was forgotten in the meantime, and must not come back.
		}
	}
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

// ending is how a run finished.
type ending struct {
	state          api.State
	reason         string
	cause          api.Cause // If it failed.
	lost           bool      // The node is to blame, so it may be worth running again.
	takenBack      bool      // And that is because its owner wanted it back.
	code           *int
	started, ended time.Time
}

func (m *Manager) finish(r *run, e ending) (bool, error) {
	if e.ended.Year() < 1971 {
		e.ended = time.Now()
	}
	err := m.update(r, func(rec *record) {
		rec.State, rec.Reason, rec.Lost, rec.TakenBack, rec.ExitCode, rec.Cause = e.state, e.reason, e.lost, e.takenBack, e.code, e.cause
		if e.lost {
			rec.Cause = api.CauseMachine
		}
		if e.started.Year() > 1970 {
			rec.StartedAt = &e.started
		}
		rec.FinishedAt, rec.WantsFiles, rec.WantsLogin = &e.ended, false, false
		if rec.GPU != nil { // What it used last says nothing now.
			rec.GPU = &api.GPUUse{Average: rec.GPU.Average, MostMemory: rec.GPU.MostMemory}
		}
		rec.Use = nil
		if rec.Launched && rec.Spec.Volume != "" {
			m.released(rec.Spec)
		}
	})
	m.log.Info("run finished", "run", r.id, "state", e.state, "reason", e.reason)
	return err == nil, err
}

// takenBack is how a run ends whose machine's owner wants that back.
func takenBack(rec record) ending {
	return ending{state: api.Failed, lost: true, takenBack: true, reason: cmp.Or(rec.EvictedWhy, evicted)}
}

// step moves the run forward. An error means "try again".
func (m *Manager) step(r *run) (done bool, err error) {
	rec := m.get(r)
	name := containerName(rec.ID)
	rebooted := rec.Boot != "" && rec.Boot != m.boot
	st, err := m.rt.Inspect(m.ctx, name)
	switch {
	case container.NotFound(err):
		switch {
		case rec.StopRequested && !rec.Launched:
			return m.finish(r, ending{state: api.Cancelled})
		case rec.Launched:
			return m.finish(r, ending{state: api.Failed, lost: true, reason: "its container disappeared from the node"})
		case rec.Evicted:
			return m.finish(r, takenBack(rec))
		}
		return m.create(r, rec)
	case err != nil:
		return false, err
	}

	if !st.Started {
		switch {
		case rec.StopRequested:
			return m.finish(r, ending{state: api.Cancelled})
		case rec.Evicted:
			return m.finish(r, takenBack(rec))
		case rec.Launched && rebooted: // It may have run before the restart.
			return m.finish(r, ending{state: api.Failed, lost: true, reason: "the machine restarted"})
		}
		if rec.Spec.Share != "" { // With a link there, the storage would be somewhere else. See CheckShared.
			if link, err := m.rt.IsLink(m.ctx, name, rec.Spec.WorkspacePath); err != nil && !container.Refused(err) {
				return false, err
			} else if err != nil {
				return m.finish(r, ending{state: api.Failed, cause: api.CauseStart, reason: "could not check the container: " + err.Error()})
			} else if link {
				return m.finish(r, ending{state: api.Failed, cause: api.CauseStart, reason: "its image has a link at " + rec.Spec.WorkspacePath + ", where the shared storage belongs"})
			}
		}
		if rec.Spec.Upload != "" && !rec.Filled {
			if rec.FillFailed != "" {
				return m.finish(r, ending{state: api.Failed, cause: api.CauseStart, reason: rec.FillFailed})
			}
			return false, m.awaitFiles(r, rec, name)
		}
		files, err := m.files(rec)
		if err != nil {
			return m.finish(r, ending{state: api.Failed, cause: api.CauseStart, reason: err.Error()})
		}
		if len(files) > 0 {
			err = m.rt.Put(m.ctx, name, files...)
		}
		if container.Refused(err) {
			return m.finish(r, ending{state: api.Failed, cause: api.CauseStart, reason: "could not prepare the container: " + err.Error()})
		} else if err != nil {
			return false, err
		}
		if err := m.update(r, func(rec *record) { rec.Launched, rec.Boot = true, m.boot }); err != nil {
			return false, err
		}
		if err := m.rt.Start(m.ctx, name); container.Refused(err) {
			return m.finish(r, ending{state: api.Failed, cause: api.CauseStart, reason: "could not start: " + err.Error()})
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
		return false, m.waitOrStop(r, name, st.StartedAt)
	}

	rec = m.get(r)
	killed := st.ExitCode == 137 && !rec.StopRequested && !rec.Evicted && !rec.TimedOut && rec.DiskUsed == 0 && rec.MemUsed == 0 && !rebooted
	for try := 0; killed && !st.OOMKilled && try < 5; try++ {
		time.Sleep(200 * time.Millisecond) // Docker may learn the cause after the fact.
		if again, err := m.rt.Inspect(m.ctx, name); err == nil {
			st = again
		}
	}
	e := ending{state: api.Failed, code: &st.ExitCode, started: st.StartedAt, ended: st.FinishedAt}
	limit := " (limit " + rec.Spec.Memory.Human() + ")"
	switch {
	case rec.StopRequested:
		e.state = api.Cancelled
	case rec.Evicted:
		e.lost, e.takenBack, e.reason = true, true, cmp.Or(rec.EvictedWhy, evicted)
	case rec.TimedOut:
		e.cause, e.reason = api.CauseTime, "reached its time limit ("+rec.Spec.TimeLimit.String()+")"
	case rec.DiskUsed > 0:
		e.cause, e.reason = api.CauseDisk, fmt.Sprintf("used %s of disk space (limit %s)", rec.DiskUsed.Human(), rec.Spec.Disk.Human())
	case rec.MemUsed > 0:
		e.cause, e.reason = api.CauseMemory, fmt.Sprintf("used %s of memory, with what it took on the GPU (limit %s)", rec.MemUsed.Human(), rec.Spec.MemoryOn(rec.Spec.Devices).Human())
	case st.OOMKilled:
		e.cause, e.reason = api.CauseMemory, "ran out of memory"+limit
	case rebooted && st.ExitCode != 0:
		e.lost, e.reason = true, "the machine restarted while it was running"
	case killed:
		e.cause, e.reason = api.CauseKilled, "was killed, possibly for running out of memory"+limit
	case st.ExitCode != 0:
		e.cause, e.reason = api.CauseExit, fmt.Sprintf("exited with code %d", st.ExitCode)
	default:
		e.state = api.Succeeded
	}
	return m.finish(r, e)
}

func (m *Manager) create(r *run, rec record) (bool, error) {
	cause := api.CauseImage
	fail := func(what string, err error) (bool, error) {
		switch rec := m.get(r); {
		case rec.StopRequested:
			return m.finish(r, ending{state: api.Cancelled})
		case rec.Evicted:
			return m.finish(r, takenBack(rec))
		}
		if !container.Refused(err) {
			return false, err
		}
		return m.finish(r, ending{state: api.Failed, cause: cause, reason: what + ": " + err.Error()})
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
	names, have, err := m.rt.FindImage(ctx, rec.Spec.Image)
	if err != nil {
		return fail("could not check the image", err)
	}
	if why := forbidden(rec.Spec.Logins, rec.Spec.Image, names, have); why != "" {
		return m.finish(r, ending{state: api.Failed, cause: cause, reason: why})
	}
	if !have {
		what, err := "could not download the image", error(nil)
		if rule := api.LoginFor(rec.Spec.Logins, rec.Spec.Image); rule == nil {
			err = m.rt.Pull(ctx, rec.Spec.Image, nil)
		} else {
			var l api.Login
			if l, err = m.awaitLogin(ctx, r); err == nil && l.Problem != "" {
				return m.finish(r, ending{state: api.Failed, cause: cause, reason: what + ": " + l.Problem})
			} else if err == nil { // By its full name, so that the login goes nowhere else.
				err = m.rt.Pull(ctx, api.FullImage(rec.Spec.Image), &container.Login{User: l.User, Password: l.Password})
			}
			what += " with the login for " + rule.Registry
		}
		if err != nil {
			return fail(what, err)
		}
	}
	cause = api.CauseStart
	if rec.Filled || rec.WantsFiles { // They were in a container that has disappeared.
		if err := m.update(r, func(rec *record) { rec.Filled, rec.WantsFiles = false, false }); err != nil {
			return false, err
		}
	}
	id, attempt, _ := api.ParseAssignment(rec.ID)
	vars := map[string]string{"CFAB_RUN_ID": id, "CFAB_ATTEMPT": fmt.Sprint(attempt), "CFAB_OUTPUTS": rec.Spec.Outputs}
	if rec.Spec.Workspace != "" {
		vars["CFAB_WORKSPACE"] = rec.Spec.WorkspacePath
	}
	if rec.Spec.Identity != nil {
		vars["HOME"] = api.HomePath
	}
	maps.Copy(vars, rec.Spec.Env)
	vars[api.GPUVariable] = "void" // Instead of what the image may say.
	var env []string
	for k, v := range vars {
		env = append(env, k+"="+v)
	}
	slices.Sort(env)
	cfg := container.Config{
		Name: containerName(rec.ID), Image: rec.Spec.Image, Command: rec.Spec.Command, Env: env,
		MilliCPUs: rec.Spec.MilliCPUs(), Memory: int64(rec.Spec.Memory),
	}
	if rec.Spec.Upload != "" {
		cfg.Dir = api.SentPath
	}
	for _, g := range rec.Spec.Devices {
		name := m.gpus.name(g.ID)
		if name == "" {
			return m.finish(r, ending{state: api.Failed, lost: true, reason: "its GPU is no longer there"})
		}
		cfg.Devices = append(cfg.Devices, name)
	}
	switch {
	case rec.Spec.Volume != "":
		if err := m.rt.MakeVolume(ctx, rec.Spec.Volume, map[string]string{nodeLabel: m.nodeID, "cfab.workspace": rec.Spec.User + "/" + rec.Spec.Workspace}); err != nil {
			return fail("could not create the workspace", err)
		}
		cfg.Mounts = append(cfg.Mounts, container.Mount{Type: "volume", Source: rec.Spec.Volume, Target: rec.Spec.WorkspacePath})
	case rec.Spec.Share != "":
		path, err := m.shares(rec.Spec.Share, rec.Spec.User)
		if err != nil {
			return m.finish(r, ending{state: api.Failed, cause: api.CauseStart, reason: err.Error()})
		}
		cfg.Mounts = append(cfg.Mounts, container.Mount{Type: "bind", Source: path, Target: rec.Spec.WorkspacePath})
	}
	if who := rec.Spec.Identity; who != nil {
		cfg.User = fmt.Sprintf("%d:%d", who.UID, who.GID)
		for _, g := range who.Groups {
			cfg.Groups = append(cfg.Groups, fmt.Sprint(g))
		}
	}
	public := rec.Spec
	public.Env, public.Logins = nil, nil // The first are often secret. Neither is needed to pick the run up again.
	spec, err := json.Marshal(public)
	if err != nil {
		return false, err
	}
	cfg.Labels = map[string]string{runLabel: rec.ID, nodeLabel: m.nodeID, specLabel: string(spec)}
	err = m.rt.Create(ctx, cfg)
	if err != nil && !container.Conflict(err) { // A conflict means it exists already.
		return fail("could not create the container", err)
	}
	return false, nil
}

// waitOrStop returns when the container has exited. It stops the container on
// request or when its time is up.
func (m *Manager) waitOrStop(r *run, name string, started time.Time) error {
	exited := make(chan error, 1)
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	go func() { exited <- m.rt.Wait(ctx, name) }()
	diskFull := make(chan api.Bytes, 1)
	if m.get(r).Spec.Disk > 0 {
		m.wg.Go(func() {
			if n, over := m.watchDisk(ctx, r); over {
				diskFull <- n
			}
		})
	}
	memFull := make(chan api.Bytes, 1)
	if m.get(r).Spec.GPUs > 0 {
		m.wg.Go(func() {
			if n, over := m.watchGPUs(ctx, r); over {
				memFull <- n
			}
		})
	}
	m.wg.Go(func() { m.watchUse(ctx, r) })
	if x := m.get(r); x.Spec.App != nil && x.ReadyAt == nil {
		m.wg.Go(func() { m.awaitReady(ctx, r) })
	}
	grace := stopGrace
	var timeUp <-chan time.Time
	if limit := time.Duration(m.get(r).Spec.TimeLimit); limit > 0 {
		t := time.NewTimer(time.Until(started.Add(limit)))
		defer t.Stop()
		timeUp = t.C
	}
	select {
	case err := <-exited:
		return err
	case <-timeUp:
		if err := m.update(r, func(rec *record) { rec.TimedOut = true }); err != nil {
			return err
		}
	case n := <-diskFull:
		if err := m.update(r, func(rec *record) { rec.DiskUsed = n }); err != nil {
			return err
		}
	case n := <-memFull:
		if err := m.update(r, func(rec *record) { rec.MemUsed = n }); err != nil {
			return err
		}
		grace = time.Second // The rest of the machine may need it.
	case <-r.stop:
	}
	if err := m.rt.Stop(ctx, name, grace); err != nil && !container.NotFound(err) {
		return err
	}
	return <-exited
}
