package server

import (
	"cmp"
	"errors"
	"net/http"
	"sync"
	"time"

	"compufab/internal/api"
)

// This file launches apps and stops those that nobody uses.

func (s *Server) launch(w http.ResponseWriter, r *http.Request, u user) error {
	var req api.Launch
	if err := read(w, r, &req); err != nil {
		return err
	}
	t, retired, err := s.store.template(req.Template, 0)
	if errors.Is(err, errNotFound) || retired {
		return &api.FieldError{Field: "template", Message: "there is no app by this name in the catalog"}
	} else if err != nil {
		return err
	}
	if !s.gate.open() {
		return &api.Error{Status: 503, Message: "this server has no address to open apps at; an administrator has to start it with other --app-ports"}
	}
	spec := t.Spec()
	spec.Name, spec.CPUs = cmp.Or(req.Name, spec.Name), cmp.Or(req.CPUs, spec.CPUs)
	spec.Memory, spec.Disk, spec.TimeLimit = cmp.Or(req.Memory, spec.Memory), cmp.Or(req.Disk, spec.Disk), req.TimeLimit
	if req.GPUs != nil {
		if spec.GPUs = *req.GPUs; spec.GPUs == 0 { // What the template says about them no longer matters.
			spec.GPUModel, spec.GPUMemory = "", 0
		}
	}
	if req.GPUModel != nil {
		spec.GPUModel = *req.GPUModel
	}
	if req.GPUMemory != nil {
		spec.GPUMemory = *req.GPUMemory
	}
	if req.IdleAfter != nil {
		spec.App.IdleAfter = *req.IdleAfter
	}
	switch {
	case t.Workspace == "" && req.Workspace != "" && req.Workspace != api.NoWorkspace:
		return &api.FieldError{Field: "workspace", Message: "this app does not use one"}
	case t.Workspace != "" && req.Workspace != api.NoWorkspace:
		spec.Workspace, spec.WorkspacePath = cmp.Or(req.Workspace, api.MainWorkspace), t.Workspace
	}
	return s.enqueue(w, r, u, spec)
}

// activity remembers when each app was last used. It is not stored: after a
// restart every app gets its full time again.
type activity struct {
	mu   sync.Mutex
	last map[string]time.Time // By run ID.
}

func (a *activity) touch(run string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.last[run] = time.Now()
}

// since returns when a run was last used. The first question counts as use.
func (a *activity) since(run string) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.last[run]; !ok {
		a.last[run] = time.Now()
	}
	return a.last[run]
}

func (a *activity) keep(runs map[string]bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id := range a.last {
		if !runs[id] {
			delete(a.last, id)
		}
	}
}

// warning is how long before an unused app stops its user is told.
func warning(idle time.Duration) time.Duration { return min(10*time.Minute, idle/4) }

// stopsAt returns when an app will stop unless someone uses it, or nil if it
// will not.
func (s *Server) stopsAt(x run) *time.Time {
	if x.Spec.App == nil || x.Spec.App.IdleAfter == 0 || x.State != api.Running || x.stopRequested || x.LockedBy != "" {
		return nil
	}
	at := s.used.since(x.ID).Add(time.Duration(x.Spec.App.IdleAfter)).UTC()
	return &at
}

// watchIdle stops apps that nobody uses. While a node is away it cannot be
// known whether its apps are busy, so that time does not count.
func (s *Server) watchIdle() {
	for {
		select {
		case <-time.After(time.Second):
		case <-s.ctx.Done():
			return
		}
		rs, err := s.store.runs(`WHERE r.state = 'running' AND json_extract(r.spec, '$.app') IS NOT NULL`)
		if err != nil {
			s.log.Error("looking for idle apps", "error", err)
			continue
		}
		going := map[string]bool{}
		for _, x := range rs {
			going[x.ID] = true
			at := s.stopsAt(x)
			if at == nil || !s.online(x.nodeID) {
				s.used.touch(x.ID)
				continue
			}
			if time.Now().Before(*at) {
				continue
			}
			s.log.Info("stopping an app that nobody uses", "run", x.ID)
			err := s.store.requestStop(actor{}, x.ID, "nobody used it for "+x.Spec.App.IdleAfter.String())
			if err != nil && !errors.Is(err, errLocked) {
				s.log.Error("stopping an idle app", "run", x.ID, "error", err)
			} else if n := s.session(x.nodeID); n != nil {
				n.nudge()
			}
		}
		s.used.keep(going)
	}
}

// extend gives an app its full idle time again.
func (s *Server) extend(w http.ResponseWriter, r *http.Request, u user) error {
	x, err := s.runFor(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	if x.Spec.App == nil || x.State.Final() || x.stopRequested {
		return &api.Error{Status: 409, Message: "this is not an app that is running"}
	}
	s.used.touch(x.ID)
	return send(w, 200, s.view(x))
}

func (s *Server) lockRun(on bool) handler {
	return func(w http.ResponseWriter, r *http.Request, u user) error {
		x, err := s.runFor(u, r.PathValue("id"))
		if err != nil {
			return err
		}
		if x.State.Final() || x.stopRequested {
			return &api.Error{Status: 409, Message: "this run has ended or is stopping"}
		}
		if err := s.store.lock(u.actor(), x.ID, on); err != nil {
			return err
		}
		s.used.touch(x.ID)
		if x, err = s.store.run(x.ID); err != nil {
			return err
		}
		return send(w, 200, s.view(x))
	}
}
