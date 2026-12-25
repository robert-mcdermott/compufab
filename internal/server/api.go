package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/pki"
)

const joinLifetime = time.Hour

type handler func(w http.ResponseWriter, r *http.Request, u user) error

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, h handler) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			u, err := s.store.userByToken(token)
			switch {
			case !ok || errors.Is(err, errNotFound):
				err = &api.Error{Status: 401, Message: "log in first: the API token is missing, wrong or expired"}
			case err == nil:
				err = h(w, r, u)
			}
			s.fail(w, r, err)
		})
	}
	admin := func(h handler) handler {
		return func(w http.ResponseWriter, r *http.Request, u user) error {
			if u.Role != "admin" {
				return &api.Error{Status: 403, Message: "only an administrator can do this"}
			}
			return h(w, r, u)
		}
	}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("POST /api/v1/enroll", func(w http.ResponseWriter, r *http.Request) { s.fail(w, r, s.enroll(w, r)) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, &api.Error{Status: 404, Message: "no such address"})
	})

	handle("GET /api/v1/whoami", func(w http.ResponseWriter, r *http.Request, u user) error { return send(w, 200, u.User) })
	handle("POST /api/v1/projects/{project}/runs", s.submit)
	handle("GET /api/v1/runs", s.listRuns)
	handle("GET /api/v1/runs/{id}", func(w http.ResponseWriter, r *http.Request, u user) error {
		x, err := s.runFor(u, r.PathValue("id"))
		if err != nil {
			return err
		}
		return send(w, 200, s.view(x))
	})
	handle("POST /api/v1/runs/{id}/stop", s.stopRun)
	handle("GET /api/v1/runs/{id}/logs", s.logs)
	handle("GET /api/v1/nodes", admin(s.listNodes))
	handle("DELETE /api/v1/nodes/{id}", admin(s.removeNode))
	handle("POST /api/v1/join-tokens", admin(func(w http.ResponseWriter, r *http.Request, u user) error {
		expires := time.Now().Add(joinLifetime)
		secret, err := s.store.newJoinSecret(u.id, expires)
		if err != nil {
			return err
		}
		return send(w, 201, api.JoinToken{Token: s.ca.JoinToken(secret), ExpiresAt: expires.UTC()})
	}))
	return mux
}

func send(w http.ResponseWriter, status int, body any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
	return nil
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		return
	}
	var e *api.Error
	var field *api.FieldError
	switch {
	case errors.As(err, &e):
	case errors.As(err, &field):
		e = &api.Error{Status: 400, Field: field.Field, Message: field.Message}
	case errors.Is(err, errNotFound):
		e = &api.Error{Status: 404, Message: "not found"}
	default:
		s.log.Error("request failed", "path", r.URL.Path, "error", err)
		e = &api.Error{Status: 500, Message: "something went wrong on the server; its log has the details"}
	}
	send(w, e.Status, e)
}

// read decodes a request. Unknown fields are errors, so that a misspelled or
// misplaced setting is never silently ignored.
func read(w http.ResponseWriter, r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	err := d.Decode(into)
	if err == nil && d.Decode(new(any)) != io.EOF {
		err = errors.New("unexpected data after the request")
	}
	if err == nil {
		return nil
	}
	var field *api.FieldError
	if errors.As(err, &field) {
		return field
	}
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) && wrong.Field != "" {
		return &api.FieldError{Field: wrong.Field, Message: "has the wrong type"}
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return &api.FieldError{Field: strings.Trim(name, `"`), Message: "is not a known field"}
	}
	return &api.Error{Status: 400, Message: "cannot read the request: " + err.Error()}
}

func (s *Server) enroll(w http.ResponseWriter, r *http.Request) error {
	var req api.EnrollRequest
	if err := read(w, r, &req); err != nil {
		return err
	}
	secret, _, err := pki.ParseJoinToken(req.Token)
	if err != nil {
		return &api.FieldError{Field: "token", Message: err.Error()}
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 || strings.ContainsFunc(req.Name, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return &api.FieldError{Field: "name", Message: "must be 1 to 100 characters without spaces"}
	}
	id := newID()
	cert, err := s.ca.SignNode(req.CSR, id) // Before the token is used up.
	if err != nil {
		return &api.FieldError{Field: "csr", Message: err.Error()}
	}
	switch err := s.store.enroll(secret, id, req.Name); {
	case errors.Is(err, errNotFound):
		return &api.Error{Status: 403, Message: "the join token is wrong, expired or already used"}
	case errors.Is(err, errNameTaken):
		return &api.Error{Status: 409, Field: "name", Message: err.Error()}
	case err != nil:
		return err
	}
	s.log.Info("node joined", "node", id, "name", req.Name)
	return send(w, 201, api.EnrollResponse{NodeID: id, Cert: cert, CA: string(s.ca.PEM())})
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request, u user) error {
	var spec api.RunSpec
	if err := read(w, r, &spec); err != nil {
		return err
	}
	if err := spec.Normalize(); err != nil {
		return err
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) > 200 {
		return &api.Error{Status: 400, Message: "the Idempotency-Key is too long"}
	}
	id, created, err := s.store.submit(u.id, r.PathValue("project"), key, spec)
	if errors.Is(err, errNoProject) {
		return &api.Error{Status: 404, Message: err.Error()}
	} else if err != nil {
		return err
	}
	s.place()
	x, err := s.store.run(id)
	if err != nil {
		return err
	}
	status := 200
	if created {
		status = 201
	}
	return send(w, status, s.view(x))
}

// runFor finds a run the user may see. Others look as if they do not exist.
func (s *Server) runFor(u user, id string) (run, error) {
	x, err := s.store.run(id)
	if err == nil && u.Role != "admin" && x.User != u.Name {
		return run{}, errNotFound
	}
	return x, err
}

// view adds the states that depend on what is happening now.
func (s *Server) view(x run) api.Run {
	if x.State.Final() || x.State == api.Queued {
		return x.Run
	}
	if !s.online(x.nodeID) {
		x.State = api.Unreachable
		x.Reason = "its node is not connected; the run may still be going"
	} else if x.stopRequested {
		x.State = api.Stopping
	}
	return x.Run
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request, u user) error {
	rows, err := s.store.runs(`WHERE (? OR u.name = ?) ORDER BY r.seq DESC LIMIT 100`, u.Role == "admin", u.Name)
	if err != nil {
		return err
	}
	out := make([]api.Run, 0, len(rows))
	for _, x := range rows {
		out = append(out, s.view(x))
	}
	return send(w, 200, out)
}

func (s *Server) stopRun(w http.ResponseWriter, r *http.Request, u user) error {
	x, err := s.runFor(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := s.store.requestStop(x.ID); err != nil {
		return err
	}
	if n := s.session(x.nodeID); n != nil {
		n.nudge()
	}
	go s.place() // It may have been first in the queue.
	if x, err = s.store.run(x.ID); err != nil {
		return err
	}
	return send(w, 202, s.view(x))
}

// logs sends the log as plain text. With ?follow=1 it continues until the run
// has ended and its log is complete.
func (s *Server) logs(w http.ResponseWriter, r *http.Request, u user) error {
	x, err := s.runFor(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	follow := r.URL.Query().Get("follow") == "1"
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rc := http.NewResponseController(w)
	rc.Flush()
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	for {
		// Check for the end before reading, or the last lines could be missed.
		complete := x.State.Final() && x.logsDone
		if f == nil {
			if f, err = os.Open(s.logPath(x.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
				s.log.Error("reading a log", "run", x.ID, "error", err)
				return nil
			} else if err != nil {
				f = nil
			}
		}
		if f != nil {
			if n, err := io.Copy(w, f); err != nil {
				return nil
			} else if n > 0 {
				rc.Flush()
			}
		}
		if complete || !follow {
			return nil
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-r.Context().Done():
			return nil
		case <-s.ctx.Done():
			panic(http.ErrAbortHandler) // Not the end of the log.
		}
		if x, err = s.store.run(x.ID); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request, u user) error {
	nodes, err := s.store.nodes()
	if err != nil {
		return err
	}
	for i := range nodes {
		nodes[i].Online = s.online(nodes[i].ID)
	}
	return send(w, 200, nodes)
}

func (s *Server) removeNode(w http.ResponseWriter, r *http.Request, u user) error {
	id := r.PathValue("id")
	err := s.store.removeNode(id, r.URL.Query().Get("force") == "1")
	if errors.Is(err, errNodeBusy) {
		return &api.Error{Status: 409, Message: err.Error()}
	} else if err != nil {
		return err
	}
	if x := s.session(id); x != nil {
		x.peer.Close()
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
