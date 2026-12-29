package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"compufab/internal/api"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

const (
	silence     = 25 * time.Second // An agent reports every five seconds.
	callTimeout = 20 * time.Second
	maxLogBytes = 64 << 20
	maxReport   = 16 << 20 // For ten thousand runs and more.
)

// session is one node's connection. Its loop compares what the node reports
// with what is stored, and sends whatever closes the gap. Everything it sends
// is safe to repeat, so a lost message is fixed by the next report.
type session struct {
	s       *Server
	nodeID  string
	peer    *tunnel.Peer
	expires time.Time // Of the node's certificate.
	log     *slog.Logger
	ended   chan struct{}
	wake    chan struct{}
	latest  atomic.Pointer[api.NodeInfo]
	runs    atomic.Pointer[map[string]api.RunStatus] // By assignment ID, as last reported.
	kept    atomic.Pointer[wsSizes]                  // What workspaces hold, as last reported.
	strange atomic.Pointer[[]run]                    // Those of them that hold something here, but that this server does not know.

	// Used only by the loop. Runs go by assignment ID here.
	reported   bool
	known      map[string]api.RunStatus // The latest report.
	sent       map[string]bool          // Assigned since that report.
	collecting map[string]bool
	warned     map[string]bool

	given map[string]bool // Those whose files were sent since that report.

	copies   sync.WaitGroup
	copyDone chan string
	quit     chan struct{} // Closed when the loop has ended.
}

func newSession(s *Server, id string, p *tunnel.Peer, expires time.Time) *session {
	return &session{s: s, nodeID: id, peer: p, expires: expires, log: s.log.With("node", id),
		ended: make(chan struct{}), wake: make(chan struct{}, 1),
		collecting: map[string]bool{}, warned: map[string]bool{}, copyDone: make(chan string), quit: make(chan struct{})}
}

func (x *session) info() *api.NodeInfo { return x.latest.Load() }

// status is what the node last said about a run, or nothing if it did not.
func (x *session) status(assignment string) api.RunStatus {
	if m := x.runs.Load(); m != nil {
		return (*m)[assignment]
	}
	return api.RunStatus{}
}

// wsSizes is what the workspaces on a node hold, by their IDs.
type wsSizes struct {
	by    map[string]api.Bytes
	total api.Bytes
}

func sizesOf(volumes map[string]api.Bytes) *wsSizes {
	k := &wsSizes{by: map[string]api.Bytes{}}
	for name, n := range volumes {
		if id, ok := strings.CutPrefix(name, volumeOf("")); ok {
			n = min(max(n, 0), 1<<50)
			k.by[id], k.total = n, min(k.total+n, 1<<50)
		}
	}
	return k
}

// keeps is what a workspace holds on a node, or 0 if that is not known.
func (s *Server) keeps(nodeID, workspace string) api.Bytes {
	if x := s.session(nodeID); x != nil {
		if k := x.kept.Load(); k != nil {
			return k.by[workspace]
		}
	}
	return 0
}

// nudge makes the loop look at the stored state again soon.
func (x *session) nudge() {
	select {
	case x.wake <- struct{}{}:
	default:
	}
}

func (x *session) serve() {
	ctx, cancel := context.WithCancel(x.s.ctx)
	defer func() {
		close(x.quit)
		cancel()
		x.peer.Close()
		x.copies.Wait()
		x.latest.Store(nil)
		x.log.Info("node disconnected")
	}()
	x.log.Info("node connected")

	reports, failed := make(chan api.Snapshot), make(chan error, 1)
	go func() { failed <- x.watch(ctx, reports) }()
	quiet := time.NewTimer(silence)
	defer quiet.Stop()
	for {
		replace := false
		select {
		case snap := <-reports:
			quiet.Reset(silence)
			plausible(&snap)
			x.known, x.sent, x.given = map[string]api.RunStatus{}, map[string]bool{}, map[string]bool{}
			runs := map[string]api.RunStatus{} // Not the same map, since known changes below.
			for _, r := range snap.Runs {
				x.known[r.ID], runs[r.ID] = r, r
			}
			x.runs.Store(&runs)
			maps.DeleteFunc(x.warned, func(id string, _ bool) bool { _, ok := runs[id]; return !ok })
			x.reported = true
			old, now := x.kept.Load(), sizesOf(snap.Volumes)
			x.kept.Store(now)
			replace = !sameInfo(x.latest.Swap(&snap.Node), &snap.Node) || old == nil || !maps.Equal(old.by, now.by)
			if err := x.s.store.nodeSeen(x.nodeID, snap.Node); err != nil {
				x.log.Error("saving the node", "error", err)
			}
		case id := <-x.copyDone:
			delete(x.collecting, id)
		case <-x.wake:
			if x.known == nil {
				continue // Nothing to compare with yet.
			}
		case err := <-failed:
			x.log.Warn("lost contact", "error", err)
			return
		case <-quiet.C:
			x.log.Warn("lost contact", "error", "the agent went silent")
			return
		case <-x.peer.Done():
			return
		case <-ctx.Done():
			return
		}
		freed, err := x.reconcile(ctx)
		if err != nil && ctx.Err() == nil {
			x.log.Warn("will try again", "error", err)
		}
		if freed || replace {
			go x.s.place()
		}
		x.renew(ctx)
	}
}

func (x *session) watch(ctx context.Context, out chan<- api.Snapshot) error {
	resp, err := x.send(ctx, "GET", "/v1/watch", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body := &io.LimitedReader{R: resp.Body}
	dec := json.NewDecoder(body)
	for {
		var snap api.Snapshot
		body.N = maxReport
		if err := dec.Decode(&snap); err != nil && body.N <= 0 {
			return errors.New("its report is too long")
		} else if err != nil {
			return err
		}
		select {
		case out <- snap:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// plausible limits what a machine says about itself to what can be true, so
// that a broken or malicious one cannot spoil the lists and sums of others.
func plausible(snap *api.Snapshot) {
	count := func(v *int) { *v = min(max(*v, 0), 100_000) }
	size := func(v *api.Bytes) { *v = min(max(*v, 0), 1<<50) }
	text := func(v *string) {
		if len(*v) > 2000 {
			*v = strings.ToValidUTF8((*v)[:2000], "") + "…"
		}
	}
	amount := func(a *api.Amount) {
		a.CPUs = min(max(a.CPUs, 0), 100_000)
		size(&a.Memory)
		size(&a.Disk)
		count(&a.GPUs)
	}
	n := &snap.Node
	count(&n.CPUs)
	size(&n.Memory)
	amount(&n.Offer.Amount)
	for _, v := range []*string{&n.OS, &n.HostOS, &n.Arch, &n.Runtime, &n.Agent, &n.Problem, &n.NoGPUs, &n.NoApps} {
		text(v)
	}
	for i := range n.GPUs {
		size(&n.GPUs[i].Memory)
		text(&n.GPUs[i].Model)
		text(&n.GPUs[i].Problem)
	}
	for i := range snap.Runs {
		r := &snap.Runs[i]
		text(&r.Reason)
		if r.Use != nil {
			r.Use.CPUs = min(max(r.Use.CPUs, 0), 100_000)
			size(&r.Use.Memory)
		}
		if r.GPU != nil {
			count(&r.GPU.Percent)
			count(&r.GPU.Average)
			size(&r.GPU.Memory)
			size(&r.GPU.MostMemory)
		}
		if r.Holds != nil {
			amount(&r.Holds.Amount)
		}
		for _, at := range []*time.Time{r.StartedAt, r.ReadyAt, r.FinishedAt} {
			if now := time.Now(); at != nil && (at.After(now) || at.Year() < 2000) { // Its clock is wrong.
				*at = now
			}
		}
	}
}

// refusal is an answer from the agent that says no.
type refusal struct {
	status  int
	message string
}

func (e *refusal) Error() string { return "agent: " + e.message }

func refused(err error, status int) bool {
	var r *refusal
	return errors.As(err, &r) && r.status == status
}

func (x *session) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return x.do(req)
}

func (x *session) do(req *http.Request) (*http.Response, error) {
	resp, err := x.peer.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return nil, &refusal{resp.StatusCode, strings.TrimSpace(string(msg))}
}

func (x *session) call(ctx context.Context, method, path string, body []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := x.send(ctx, method, path, body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(b), err
}

// reconcile acts on every difference between x.known and the database. It
// reports whether the queue should be looked at again.
func (x *session) reconcile(ctx context.Context) (freed bool, err error) {
	var errs []error
	try := func(method, path string) bool {
		_, err := x.call(ctx, method, path, nil)
		errs = append(errs, err)
		return err == nil
	}
	var strange []run
	for id, st := range x.known {
		name, attempt, ok := api.ParseAssignment(id)
		r, err := x.s.store.run(name)
		if err != nil && !errors.Is(err, errNotFound) {
			return freed, err
		}
		if st.State != api.Preparing && st.State != api.Running && !st.State.Final() {
			if !x.warned[id] {
				x.warned[id] = true
				x.log.Warn("the node reports a state that no run there can have", "run", id, "state", st.State)
			}
			continue
		}
		if !ok || err != nil || attempt > r.Attempt || attempt == r.Attempt && r.nodeID != x.nodeID {
			// Leave it alone: deleting work we do not recognize is worse
			// than keeping it, for example after restoring an old backup.
			if !x.warned[id] {
				x.warned[id] = true
				x.log.Warn("the node has a run this server does not know", "run", id)
			}
			if ok && st.Holds != nil {
				strange = append(strange, x.stranger(name, attempt, st))
			}
			continue
		}
		final := st.State.Final()
		if final && r.team != "" && !st.TakenBack && r.State != api.Queued && !r.State.Final() && !r.stopRequested && attempt == r.Attempt {
			if !r.logsDone { // Keep what it had to say first.
				x.gather(id, func() error { return x.collectLog(ctx, id, r) })
				continue
			}
			if err := x.startAgain(r, st); err != nil {
				return freed, err
			}
			r.State, r.Attempt = api.Assigned, r.Attempt+1
		}
		if final && st.Lost && r.State != api.Queued && !r.State.Final() && attempt == r.Attempt && (r.mayRerun() || st.TakenBack && r.mayMove()) {
			if !r.logsDone { // Keep what it had to say first.
				x.gather(id, func() error { return x.collectLog(ctx, id, r) })
				continue
			}
			var n int64
			var err error
			if st.TakenBack {
				n, err = x.s.store.requeueTakenBack(name, attempt)
			} else {
				n, err = x.s.store.requeueRun(name, attempt, st.Reason)
			}
			if err != nil {
				return freed, err
			}
			x.s.tally.again(n)
			x.log.Warn("starting a run again", "run", name, "reason", st.Reason)
			r.State, freed = api.Queued, true
		}
		if attempt < r.Attempt || r.State == api.Queued && final && st.Lost {
			// An old copy. The run has moved on without it.
			if !final {
				try("POST", "/v1/runs/"+id+"/stop")
			} else if try("DELETE", "/v1/runs/"+id) {
				delete(x.known, id)
			}
			continue
		}
		if r.State == api.Queued { // The node came back before a new copy was started.
			if err := x.s.store.takeBack(r); err != nil {
				return freed, err
			}
			if r, err = x.s.store.run(name); err != nil {
				return freed, err
			}
			if r.State == api.Queued || r.Attempt != attempt {
				continue
			}
			x.log.Info("the node still had a run that was queued again", "run", name)
			freed = true
		}
		if !r.State.Final() && (st.State != r.State || st.Reason != r.Reason || st.ReadyAt != nil && r.readyAt == nil) {
			if err := x.s.store.report(x.nodeID, name, attempt, st); err != nil {
				return freed, err
			}
			x.s.tally.changed(r, st, time.Now())
			x.log.Info("run changed", "run", id, "state", st.State, "reason", st.Reason)
			freed = freed || final || st.State == api.Running // Now its end can be foreseen.
			r.State = st.State
		}
		if st.Busy {
			x.s.used.touch(name)
		}
		if !final && (r.State.Final() || r.stopRequested) {
			try("POST", "/v1/runs/"+id+"/stop")
		}
		if st.WantsLogin && !final && !r.State.Final() && !r.stopRequested && !x.given[id] {
			x.given[id] = true
			x.gather(id, func() error { return x.sendLogin(ctx, id, r) })
		}
		if st.WantsFiles && !final && !r.State.Final() && !r.stopRequested && r.Spec.Upload != "" && !x.given[id] {
			x.given[id] = true
			x.gather(id, func() error { return x.sendFiles(ctx, id, r) })
		}
		switch {
		case !r.logsDone && (final || st.State == api.Running):
			x.gather(id, func() error { return x.collectLog(ctx, id, r) })
		case r.logsDone && final && !r.outputsDone:
			x.gather(id, func() error { return x.collectOutputs(ctx, id, r) })
		case r.logsDone && r.outputsDone && final:
			if try("DELETE", "/v1/runs/"+id) {
				delete(x.known, id)
			}
		}
	}
	slices.SortFunc(strange, func(a, b run) int { return strings.Compare(a.ID, b.ID) })
	if old := x.strange.Swap(&strange); len(strange) > 0 || old != nil && len(*old) > 0 {
		freed = freed || old == nil || !slices.EqualFunc(*old, strange, func(a, b run) bool { return a.ID == b.ID && a.Attempt == b.Attempt })
	}

	mine, err := x.s.store.runs(`WHERE r.node_id = ? AND r.`+placed, x.nodeID)
	if err != nil {
		return freed, err
	}
	for _, r := range mine {
		id := api.AssignmentID(r.ID, r.Attempt)
		if _, ok := x.known[id]; ok || x.sent[id] {
			continue
		}
		var st api.RunStatus
		now := time.Now()
		if r.State == api.Assigned && !r.stopRequested && r.startAfter != nil && now.Before(*r.startAfter) {
			continue // It has just ended. See watchTeamApps.
		}
		switch {
		case r.State != api.Assigned:
			st.State, st.Cause, st.Reason, st.StartedAt, st.FinishedAt = api.Failed, api.CauseMachine, "the node lost track of this run", r.StartedAt, &now
			if r.mayRerun() {
				n, err := x.s.store.requeueRun(r.ID, r.Attempt, st.Reason)
				if err != nil {
					return freed, err
				}
				x.s.tally.again(n)
				freed = true
				continue
			}
		case r.stopRequested:
			st.State, st.FinishedAt = api.Cancelled, &now
		case x.s.lacksFiles(r):
			st.State, st.Cause, st.Reason, st.FinishedAt = api.Failed, api.CauseStart, "the files that were sent with it are no longer on the server", &now
		default:
			a := r.assignment()
			a.Logins = rulesFor(*x.s.logins.Load(), r.Project)
			if r.team != "" {
				secrets, err := x.s.store.secretsOf(r.team)
				if err != nil {
					return freed, err
				}
				a.Env = maps.Clone(a.Env)
				if a.Env == nil {
					a.Env = map[string]string{}
				}
				maps.Copy(a.Env, secrets)
			}
			spec, err := json.Marshal(a)
			if err != nil {
				return freed, err
			}
			// Nothing has come from this copy yet. A log with its name is from
			// one that a server knew before it was restored from a backup.
			if err := x.s.removeLog(id); err != nil {
				return freed, err
			}
			_, err = x.call(ctx, "PUT", "/v1/runs/"+id, spec)
			if refused(err, http.StatusForbidden) {
				// The owner's offer changed a moment ago. Send nothing more
				// until the node has reported again.
				x.log.Info("the node declined a run", "run", id, "reason", err)
				if err := x.s.store.decline(r.ID, r.Attempt); err != nil {
					return freed, err
				}
				if info := x.latest.Load(); info != nil {
					wait := *info
					wait.Problem = "its offer has just changed"
					x.latest.Store(&wait)
				}
				freed = true
				continue
			}
			if refused(err, http.StatusBadRequest) {
				st.State, st.Cause, st.Reason, st.FinishedAt = api.Failed, api.CauseStart, err.Error(), &now
				if r.team != "" {
					if err := x.startAgain(r, st); err != nil {
						return freed, err
					}
					continue
				}
				break
			}
			// The run stays "assigned" until the agent itself reports it. A
			// report already on its way may not mention it, and would look
			// like a lost run if we assumed anything here.
			x.sent[id] = err == nil
			errs = append(errs, err)
			continue
		}
		if err := errors.Join(x.s.store.report(x.nodeID, r.ID, r.Attempt, st), x.s.store.logsDone(r.ID, r.Attempt), x.s.store.outputsDone(r.ID, nil)); err != nil {
			return freed, err
		}
		x.s.tally.changed(r, st, now)
		x.log.Warn("closed a run the node does not have", "run", id, "state", st.State, "reason", st.Reason)
		freed = true
	}

	gone, err := x.s.store.doomed(x.nodeID)
	if err != nil {
		return freed, err
	}
	for _, id := range gone {
		_, err := x.call(ctx, "DELETE", "/v1/volumes/"+volumeOf(id), nil)
		if refused(err, http.StatusConflict) {
			continue // What is left of its last run is still being collected.
		}
		if err == nil {
			err = x.s.store.purged(id)
		}
		errs = append(errs, err)
	}
	return freed, errors.Join(errs...)
}

// stranger describes a run that is not in the database, as far as its node
// tells. It holds capacity like any other.
func (x *session) stranger(id string, attempt int, st api.RunStatus) run {
	h := st.Holds
	r := run{nodeID: x.nodeID, stranger: true, Run: api.Run{ID: id, Attempt: attempt, State: st.State, StartedAt: st.StartedAt,
		Spec: api.RunSpec{Name: "Unknown run " + id, CPUs: h.CPUs, Memory: h.Memory, Disk: h.Disk, GPUs: h.GPUs}}}
	for _, g := range x.info().GPUs {
		if slices.Contains(h.Devices, g.ID) {
			r.GPUs = append(r.GPUs, g)
		}
	}
	return r
}

// sendFiles gives the node what was sent with a run. It is safe to repeat.
func (x *session) sendFiles(ctx context.Context, id string, r run) error {
	f, err := os.Open(x.s.uploadPath(r.Spec.Upload))
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "PUT", "http://agent/v1/runs/"+id+"/files", io.NopCloser(f)) // The transport may still read when it returns.
	if err != nil {
		return err
	}
	req.ContentLength = st.Size()
	resp, err := x.do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// gather copies something from the node, or to it, in the background, one thing
// per run at a time. The loop looks again when it is done.
func (x *session) gather(id string, copy func() error) {
	if x.collecting[id] {
		return
	}
	x.collecting[id] = true
	x.copies.Go(func() {
		pause := time.Duration(0)
		if err := copy(); err != nil {
			pause = time.Second
			if errors.Is(err, errFull) {
				pause = time.Minute
			}
			if !refused(err, http.StatusConflict) && x.s.ctx.Err() == nil { // A conflict is only "not finished yet".
				x.log.Warn("copying files or output of a run, will try again", "run", id, "error", err)
			}
		}
		select {
		case <-time.After(pause):
		case <-x.peer.Done():
			return
		case <-x.s.ctx.Done():
			return
		}
		select {
		case x.copyDone <- id:
		case <-x.quit:
		}
	})
}

// collectLog copies a run's log until it is complete. It continues where the
// last copy stopped, so a lost connection costs nothing.
func (x *session) collectLog(ctx context.Context, id string, r run) error {
	copy := x.copyLog
	if r.team != "" {
		copy = x.copyNewest
	}
	if err := copy(ctx, id); err != nil {
		return err
	}
	return x.s.store.logsDone(r.ID, r.Attempt)
}

func (x *session) copyLog(ctx context.Context, id string) (err error) {
	f, err := os.OpenFile(x.s.logPath(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() >= maxLogBytes {
		return nil
	}
	resp, err := x.send(ctx, "GET", fmt.Sprintf("/v1/runs/%s/logs?offset=%d", id, st.Size()), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxLogBytes-st.Size()))
	if err == nil && st.Size()+n >= maxLogBytes {
		_, err = f.WriteString("\n[CompuFab: the log reached its size limit; later output was not kept]\n")
	}
	return errors.Join(err, f.Sync())
}

// renew replaces the node's certificate when it has a month left.
func (x *session) renew(ctx context.Context) {
	if time.Until(x.expires) > x.s.renewBelow {
		return
	}
	csr, err := x.call(ctx, "POST", "/v1/csr", nil)
	var cert string
	if err == nil {
		cert, err = x.s.ca.SignNode(csr, x.nodeID)
	}
	if err == nil {
		_, err = x.call(ctx, "PUT", "/v1/cert", []byte(cert))
	}
	if err != nil {
		if ctx.Err() == nil {
			x.log.Warn("renewing the node certificate", "error", err)
		}
		return
	}
	x.expires = time.Now().Add(pki.NodeLifetime)
	x.log.Info("renewed the node certificate")
}
