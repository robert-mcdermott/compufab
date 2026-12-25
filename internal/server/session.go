package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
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

	// Used only by the loop.
	known      map[string]api.RunStatus // The latest report.
	sent       map[string]bool          // Assigned since that report.
	collecting map[string]bool
	warned     map[string]bool

	copies   sync.WaitGroup
	copyDone chan string
}

func newSession(s *Server, id string, p *tunnel.Peer, expires time.Time) *session {
	return &session{s: s, nodeID: id, peer: p, expires: expires, log: s.log.With("node", id),
		ended: make(chan struct{}), wake: make(chan struct{}, 1),
		collecting: map[string]bool{}, warned: map[string]bool{}, copyDone: make(chan string)}
}

func (x *session) info() *api.NodeInfo { return x.latest.Load() }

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
		select {
		case snap := <-reports:
			quiet.Reset(silence)
			x.known, x.sent = map[string]api.RunStatus{}, map[string]bool{}
			for _, r := range snap.Runs {
				x.known[r.ID] = r
			}
			first := x.latest.Swap(&snap.Node) == nil
			if err := x.s.store.nodeSeen(x.nodeID, snap.Node); err != nil {
				x.log.Error("saving the node", "error", err)
			}
			if first {
				go x.s.place()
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
		if err := x.reconcile(ctx); err != nil && ctx.Err() == nil {
			x.log.Warn("will try again", "error", err)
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
	dec := json.NewDecoder(resp.Body)
	for {
		var snap api.Snapshot
		if err := dec.Decode(&snap); err != nil {
			return err
		}
		select {
		case out <- snap:
		case <-ctx.Done():
			return ctx.Err()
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

// reconcile acts on every difference between x.known and the database.
func (x *session) reconcile(ctx context.Context) error {
	var errs []error
	freed := false
	for id, st := range x.known {
		r, err := x.s.store.run(id)
		if errors.Is(err, errNotFound) || err == nil && r.nodeID != x.nodeID {
			// Leave it alone: deleting work we do not recognize is worse
			// than keeping it, for example after restoring an old backup.
			if !x.warned[id] {
				x.warned[id] = true
				x.log.Warn("the node has a run this server does not know", "run", id)
			}
			continue
		} else if err != nil {
			return err
		}
		if !r.State.Final() && (st.State != r.State || st.Reason != r.Reason) {
			if err := x.s.store.report(x.nodeID, st); err != nil {
				return err
			}
			x.log.Info("run changed", "run", id, "state", st.State, "reason", st.Reason)
			freed = freed || st.State.Final()
		}
		if !st.State.Final() && (r.State.Final() || r.stopRequested) {
			_, err := x.call(ctx, "POST", "/v1/runs/"+id+"/stop", nil)
			errs = append(errs, err)
		}
		switch {
		case r.logsDone && st.State.Final() && r.State.Final():
			if _, err := x.call(ctx, "DELETE", "/v1/runs/"+id, nil); err != nil {
				errs = append(errs, err)
			} else {
				delete(x.known, id)
			}
		case !r.logsDone && !x.collecting[id] && (st.State == api.Running || st.State.Final()):
			x.collecting[id] = true
			x.copies.Go(func() { x.collect(ctx, id) })
		}
	}

	mine, err := x.s.store.runs(`WHERE r.node_id = ? AND r.`+active, x.nodeID)
	if err != nil {
		return err
	}
	for _, r := range mine {
		if _, ok := x.known[r.ID]; ok || x.sent[r.ID] {
			continue
		}
		st := api.RunStatus{ID: r.ID}
		now := time.Now()
		switch {
		case r.State != api.Assigned:
			st.State, st.Reason, st.StartedAt, st.FinishedAt = api.Failed, "the node lost track of this run", r.StartedAt, &now
		case r.stopRequested:
			st.State, st.FinishedAt = api.Cancelled, &now
		default:
			spec, err := json.Marshal(r.Spec)
			if err != nil {
				return err
			}
			_, err = x.call(ctx, "PUT", "/v1/runs/"+r.ID, spec)
			if refused(err, http.StatusBadRequest) {
				st.State, st.Reason, st.FinishedAt = api.Failed, err.Error(), &now
				break
			}
			// The run stays "assigned" until the agent itself reports it. A
			// report already on its way may not mention it, and would look
			// like a lost run if we assumed anything here.
			x.sent[r.ID] = err == nil
			errs = append(errs, err)
			continue
		}
		if err := errors.Join(x.s.store.report(x.nodeID, st), x.s.store.logsDone(r.ID)); err != nil {
			return err
		}
		x.log.Warn("closed a run the node does not have", "run", r.ID, "state", st.State, "reason", st.Reason)
		freed = true
	}
	if freed {
		go x.s.place()
	}
	return errors.Join(errs...)
}

func (s *Server) logPath(id string) string { return filepath.Join(s.dir, "logs", id+".log") }

// collect copies a run's log until it is complete. It continues where the
// last copy stopped, so a lost connection costs nothing.
func (x *session) collect(ctx context.Context, id string) {
	err := x.copyLog(ctx, id)
	if err == nil {
		err = x.s.store.logsDone(id)
	}
	if err != nil && ctx.Err() == nil {
		if !refused(err, http.StatusConflict) { // Only "not finished yet".
			x.log.Warn("copying logs, will try again", "run", id, "error", err)
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
	}
	select {
	case x.copyDone <- id:
	case <-ctx.Done():
	}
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
