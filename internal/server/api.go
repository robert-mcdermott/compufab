package server

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"compufab/internal/api"
	"compufab/internal/install"
	"compufab/internal/pki"
)

const (
	joinLifetime = time.Hour
	readTimeout  = 30 * time.Second
)

// openAPI describes this API for other programs. Package apidoc writes it.
//
//go:embed openapi.json
var openAPI []byte

type handler func(w http.ResponseWriter, r *http.Request, u user) error

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	open := func(pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { s.fail(w, r, h(w, r)) })
	}
	handle := func(pattern string, h handler) {
		open(pattern, func(w http.ResponseWriter, r *http.Request) error {
			u, err := s.identify(r)
			if err != nil {
				return err
			}
			return h(w, r, u)
		})
	}
	admin := func(pattern string, h handler) {
		handle(pattern, func(w http.ResponseWriter, r *http.Request, u user) error {
			if u.Role != api.Admin {
				return &api.Error{Status: 403, Message: "only an administrator can do this"}
			}
			return h(w, r, u)
		})
	}

	open("GET /healthz", func(w http.ResponseWriter, r *http.Request) error {
		io.WriteString(w, "ok\n")
		return nil
	})
	open("GET /metrics", s.serveMetrics)
	open("/api/", func(w http.ResponseWriter, r *http.Request) error {
		return &api.Error{Status: 404, Message: "no such address"}
	})
	mux.Handle("/", portal())
	open("GET /api/v1/openapi.json", func(w http.ResponseWriter, r *http.Request) error { // It is no secret.
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(openAPI)
		return nil
	})
	open("POST /api/v1/enroll", s.enroll)
	open("POST /api/v1/sign-in", s.signIn)
	open("GET /api/v1/sign-in", s.signInOptions)
	open("POST /api/v1/sign-in/elsewhere", s.signInElsewhere)
	mux.HandleFunc("GET "+callbackPath, s.comeBack)
	handle("POST /api/v1/sign-out", s.signOut)
	handle("GET /api/v1/server", func(w http.ResponseWriter, r *http.Request, u user) error {
		return send(w, 200, api.ServerInfo{Version: s.Version, Fingerprint: s.ca.Fingerprint(), Install: install.Command(s.Version), MaxUpload: api.Bytes(s.MaxUpload), Address: addressOf(s.listening)})
	})

	handle("GET /api/v1/whoami", func(w http.ResponseWriter, r *http.Request, u user) error {
		x, err := s.store.user(u.Name)
		if err != nil {
			return err
		}
		return send(w, 200, api.Me{User: x, ChoosePassword: u.mayReset || !x.Password})
	})
	handle("POST /api/v1/me/password", s.changePassword)
	handle("POST /api/v1/me/connection", s.connect)
	handle("PUT /api/v1/me/connection", s.finishConnecting)
	handle("DELETE /api/v1/me/connection", s.disconnect)
	handle("POST /api/v1/me/code", func(w http.ResponseWriter, r *http.Request, u user) error {
		c, err := s.store.newCode(u.actor(), u.Name, false, portalLifetime)
		if err != nil {
			return err
		}
		return send(w, 201, c)
	})
	handle("GET /api/v1/me/tokens", func(w http.ResponseWriter, r *http.Request, u user) error {
		ts, err := s.store.tokens(u.id)
		if err != nil {
			return err
		}
		return send(w, 200, ts)
	})
	handle("POST /api/v1/me/tokens", s.addToken)
	handle("DELETE /api/v1/me/tokens/{id}", func(w http.ResponseWriter, r *http.Request, u user) error {
		if err := s.store.revokeToken(u.actor(), u.id, r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	admin("GET /api/v1/users", func(w http.ResponseWriter, r *http.Request, u user) error {
		us, err := s.store.users(`ORDER BY name`)
		if err != nil {
			return err
		}
		return send(w, 200, us)
	})
	admin("POST /api/v1/users", s.addUser)
	admin("PATCH /api/v1/users/{name}", s.changeUser)
	admin("POST /api/v1/users/{name}/code", func(w http.ResponseWriter, r *http.Request, u user) error {
		c, err := s.store.newCode(u.actor(), r.PathValue("name"), true, inviteLifetime)
		if err != nil {
			return err
		}
		return send(w, 201, c)
	})

	handle("GET /api/v1/projects", s.listProjects)
	admin("POST /api/v1/projects", s.addProject)
	admin("PUT /api/v1/projects/{project}/quota", s.changeQuota)
	admin("PUT /api/v1/projects/{project}/members/{user}", s.setMember(true))
	admin("DELETE /api/v1/projects/{project}/members/{user}", s.setMember(false))

	handle("GET /api/v1/templates", s.listTemplates)
	handle("GET /api/v1/templates/{name}", s.templateHistory)
	admin("PUT /api/v1/templates/{name}", s.saveTemplate)
	admin("DELETE /api/v1/templates/{name}", s.retireTemplate)
	handle("GET /api/v1/workspaces", s.listWorkspaces)
	handle("POST /api/v1/workspaces", s.addWorkspace)
	handle("DELETE /api/v1/workspaces/{name}", s.deleteWorkspace)
	handle("GET /api/v1/team-apps", s.listTeamApps)
	admin("POST /api/v1/team-apps", s.addTeamApp)
	handle("GET /api/v1/team-apps/{name}", s.showTeamApp)
	admin("PATCH /api/v1/team-apps/{name}", s.changeTeamApp)
	admin("DELETE /api/v1/team-apps/{name}", s.removeTeamApp)
	admin("POST /api/v1/team-apps/{name}/stop", s.stopTeamApp(true))
	admin("POST /api/v1/team-apps/{name}/start", s.stopTeamApp(false))
	mux.HandleFunc("GET /open/{id}", s.openApp)

	handle("POST /api/v1/projects/{project}/runs", s.submit)
	handle("POST /api/v1/projects/{project}/apps", s.launch)
	handle("POST /api/v1/uploads", s.upload)
	handle("DELETE /api/v1/uploads/{id}", s.dropUpload)
	handle("GET /api/v1/runs", s.listRuns)
	handle("GET /api/v1/runs/{id}", func(w http.ResponseWriter, r *http.Request, u user) error {
		x, err := s.runFor(u, r.PathValue("id"))
		if err != nil {
			return err
		}
		return send(w, 200, s.explain(x))
	})
	handle("POST /api/v1/runs/{id}/stop", s.stopRun)
	handle("POST /api/v1/runs/{id}/extend", s.extend)
	handle("POST /api/v1/runs/{id}/lock", s.lockRun(true))
	handle("POST /api/v1/runs/{id}/unlock", s.lockRun(false))
	handle("GET /api/v1/runs/{id}/logs", s.logs)
	handle("GET /api/v1/runs/{id}/sent", s.listSent)
	handle("GET /api/v1/runs/{id}/sent.tar", s.sentTar)
	handle("GET /api/v1/runs/{id}/sent/{path...}", s.sentFile)
	handle("GET /api/v1/runs/{id}/outputs", s.listOutputs)
	handle("GET /api/v1/runs/{id}/outputs.tar", s.outputsTar)
	handle("GET /api/v1/runs/{id}/outputs/{path...}", s.outputFile)

	handle("GET /api/v1/pool", func(w http.ResponseWriter, r *http.Request, u user) error {
		p, err := s.pool()
		if err != nil {
			return err
		}
		return send(w, 200, p)
	})
	handle("GET /api/v1/load", s.loadHistory)
	handle("GET /api/v1/events", s.listEvents)
	handle("GET /api/v1/nodes", s.listNodes)
	admin("DELETE /api/v1/nodes/{node}", s.removeNode)
	admin("POST /api/v1/nodes/{node}/drain", s.drainNode(true))
	admin("POST /api/v1/nodes/{node}/resume", s.drainNode(false))
	admin("POST /api/v1/join-tokens", func(w http.ResponseWriter, r *http.Request, u user) error {
		expires := time.Now().Add(joinLifetime)
		secret, err := s.store.newJoinSecret(u.actor(), u.id, expires)
		if err != nil {
			return err
		}
		return send(w, 201, api.JoinToken{Token: s.ca.JoinToken(secret), ExpiresAt: expires.UTC()})
	})
	admin("GET /api/v1/registries", s.listImageLogins)
	admin("PUT /api/v1/registries/{registry...}", s.saveImageLogin)
	admin("DELETE /api/v1/registries/{registry...}", s.removeImageLogin)
	admin("POST /api/v1/metrics/token", s.newMetricsToken)
	admin("GET /api/v1/storage", s.showStorage)
	admin("PUT /api/v1/storage/keep", s.changeKeep)
	admin("GET /api/v1/audit", func(w http.ResponseWriter, r *http.Request, u user) error {
		before, err := strconv.ParseInt(cmpOr(r.URL.Query().Get("before"), "0"), 10, 64)
		if err != nil {
			return &api.FieldError{Field: "before", Message: "must be a sequence number"}
		}
		log, err := s.store.auditLog(before, 100)
		if err != nil {
			return err
		}
		return send(w, 200, log)
	})
	return mux
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func send(w http.ResponseWriter, status int, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(append(b, '\n'))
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
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(readTimeout)) // Or anybody could keep us waiting for the rest.
	defer rc.SetReadDeadline(time.Time{})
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
	if errors.As(api.Explain(err), &field) {
		return field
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
	switch err := s.store.enroll(remoteAddress(r), secret, id, req.Name); {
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
	if spec.App != nil {
		return &api.FieldError{Field: "app", Message: "cannot be set here; launch an app from the catalog instead"}
	}
	return s.enqueue(w, r, u, spec)
}

// enqueue checks a run and puts it into the queue of the project in the path.
func (s *Server) enqueue(w http.ResponseWriter, r *http.Request, u user, spec api.RunSpec) error {
	if err := spec.Normalize(); err != nil {
		return err
	}
	// Others' projects look as if they do not exist.
	project := r.PathValue("project")
	quota, err := s.store.quota(project)
	if err == nil && u.Role != api.Admin {
		if ok, memberErr := s.store.isMember(project, u.id); memberErr != nil {
			return memberErr
		} else if !ok {
			err = errNotFound
		}
	}
	if errors.Is(err, errNotFound) {
		return &api.Error{Status: 404, Message: "you have no project named " + project}
	} else if err != nil {
		return err
	}
	if rule := s.loginFor(project, spec.Image); rule != nil && !rule.Mine {
		return &api.FieldError{Field: "image", Message: "the project " + project + " may not use the images at " + rule.Registry + "; an administrator decides which projects may"}
	}
	if err := s.checkUpload(u, spec); err != nil {
		return err
	}
	x := run{Run: api.Run{Spec: spec}}
	if x.workspaceID, x.workspaceNode, err = s.findWorkspace(u, spec.Workspace); err != nil {
		return err
	}
	if why, err := s.impossibleNow(x, quota); err != nil {
		return err
	} else if why != "" {
		return &api.Error{Status: 400, Message: why}
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) > 200 {
		return &api.Error{Status: 400, Message: "the Idempotency-Key is too long"}
	}
	assistant := strings.TrimSpace(r.Header.Get(api.AssistantHeader))
	if len(assistant) > 100 || strings.ContainsFunc(assistant, func(c rune) bool { return c == utf8.RuneError || !unicode.IsPrint(c) }) {
		return &api.Error{Status: 400, Message: "the " + api.AssistantHeader + " must be at most 100 printable characters"}
	}
	id, created, err := s.store.submit(u.actor(), u.id, project, key, x.workspaceID, assistant, spec)
	if errors.Is(err, errQueueFull) {
		return &api.Error{Status: 429, Message: err.Error()}
	} else if err != nil {
		return err
	}
	s.place()
	if x, err = s.store.run(id); err != nil {
		return err
	}
	status := 200
	if created {
		status = 201
	}
	return send(w, status, s.explain(x))
}

// runFor finds a run the user may see. Others look as if they do not exist.
func (s *Server) runFor(u user, id string) (run, error) {
	x, err := s.store.run(id)
	if err == nil && u.Role != api.Admin && (x.User != u.Name || x.team != "") {
		return run{}, errNotFound
	}
	return x, err
}

// notOfTeam refuses what only makes sense for a run of a person.
func notOfTeam(x run) error {
	if x.team == "" {
		return nil
	}
	return &api.Error{Status: 409, Message: "this run belongs to the team app " + x.team + "; change, stop or start that instead"}
}

// listRuns returns the newest runs first. It can be narrowed with project,
// state (queued, active, unfinished for both of those, or finished), mine=1,
// apps=1, and before=RUN for more.
func (s *Server) listRuns(w http.ResponseWriter, r *http.Request, u user) error {
	q := r.URL.Query()
	where := map[string]string{"": "1", "queued": "r.state = 'queued'", "active": "r." + placed, "unfinished": "r." + active, "finished": "NOT r." + active}[q.Get("state")]
	if where == "" {
		return &api.FieldError{Field: "state", Message: "must be queued, active, unfinished or finished"}
	}
	if q.Get("apps") == "1" {
		where += " AND json_extract(r.spec, '$.app') IS NOT NULL"
	}
	rows, err := s.store.runs(`WHERE (? OR u.name = ? AND r.team_app IS NULL) AND (? = '' OR p.name = ?)
		AND (? = '' OR r.seq < (SELECT seq FROM runs WHERE id = ?)) AND `+where+` ORDER BY r.seq DESC LIMIT 100`,
		u.Role == api.Admin && q.Get("mine") != "1", u.Name, q.Get("project"), q.Get("project"), q.Get("before"), q.Get("before"))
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
		y, found, stopErr := s.stopStranger(r.Context(), u, r.PathValue("id"))
		switch {
		case !found:
			return err
		case stopErr != nil:
			return stopErr
		}
		return send(w, 202, y.Run)
	}
	if err := notOfTeam(x); err != nil {
		return err
	}
	if err := s.store.requestStop(u.actor(), x.ID, ""); errors.Is(err, errLocked) {
		return &api.Error{Status: 409, Message: err.Error()}
	} else if err != nil {
		return err
	}
	if n := s.session(x.nodeID); n != nil {
		n.nudge()
	}
	go s.place() // It may have been first in the queue.
	before := x.State
	if x, err = s.store.run(x.ID); err != nil {
		return err
	}
	if before == api.Queued && x.State == api.Cancelled {
		s.tally.finished(x, api.Cancelled, "")
	}
	return send(w, 202, s.view(x))
}

// stopStranger ends a run that a node has and the database does not, for an
// administrator.
func (s *Server) stopStranger(ctx context.Context, u user, id string) (x run, found bool, err error) {
	if u.Role != api.Admin {
		return x, false, nil
	}
	for _, n := range s.connected() {
		list := n.strange.Load()
		if list == nil {
			continue
		}
		for _, x := range *list {
			if x.ID != id {
				continue
			}
			err := s.store.tx(func(tx *sql.Tx) error { return audit(tx, u.actor(), "run.stop", id, "not known to this server") })
			if err == nil {
				_, err = n.call(ctx, "POST", "/v1/runs/"+api.AssignmentID(x.ID, x.Attempt)+"/stop", nil)
			}
			x.State = api.Stopping
			return x, true, err
		}
	}
	return x, false, nil
}

// restarted separates the output of one attempt from the next.
const restarted = "\n[CompuFab: its machine was lost or taken back. The run started again from here]\n"

const startedAgain = "\n[CompuFab: it ended, or its machine was lost or taken back. It started again from here]\n"

// logs sends the log as plain text. With ?follow=1 it continues until the run
// has ended and its log is complete. The logs of earlier attempts come first
// and no longer change, so a client can always continue by position.
func (s *Server) logs(w http.ResponseWriter, r *http.Request, u user) error {
	x, err := s.runFor(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	if x.LogDeletedAt != nil {
		return &api.Error{Status: 410, Message: "the output of this run was deleted because of its age"}
	}
	follow := r.URL.Query().Get("follow") == "1"
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rc := http.NewResponseController(w)
	rc.Flush()
	attempt, between := 1, restarted
	if x.team != "" {
		attempt, between = max(1, x.Attempt-keptAttempts+1), startedAgain
	}
	log := &logReader{s: s, id: api.AssignmentID(x.ID, attempt)}
	defer func() { log.Close() }()
	for {
		// Check for the end before reading, or the last lines could be missed.
		complete, old := x.State.Final() && x.logsDone, attempt < x.Attempt
		if n, err := log.copyTo(w); err != nil {
			if r.Context().Err() == nil {
				s.log.Error("reading a log", "run", x.ID, "error", err)
			}
			return nil
		} else if n > 0 {
			rc.Flush()
		}
		if old {
			if log.f != nil {
				io.WriteString(w, between)
				log.Close()
			}
			attempt++
			log = &logReader{s: s, id: api.AssignmentID(x.ID, attempt)}
			continue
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

func (s *Server) drainNode(on bool) handler {
	return func(w http.ResponseWriter, r *http.Request, u user) error {
		id, name, err := s.store.nodeRef(r.PathValue("node"))
		if err != nil {
			return err
		}
		if err := s.store.drain(u.actor(), id, name, on); err != nil {
			return err
		}
		s.place()
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func (s *Server) removeNode(w http.ResponseWriter, r *http.Request, u user) error {
	id, name, err := s.store.nodeRef(r.PathValue("node"))
	if err != nil {
		return err
	}
	held, err := s.store.runs(`WHERE r.node_id = ? AND r.`+placed, id)
	if err != nil {
		return err
	}
	err = s.store.removeNode(u.actor(), id, name, r.URL.Query().Get("force") == "1")
	if errors.As(err, new(*errNodeBusy)) {
		return &api.Error{Status: 409, Message: err.Error()}
	} else if err != nil {
		return err
	}
	if x := s.session(id); x != nil {
		x.peer.Close()
	}
	for _, x := range held {
		if x, err = s.store.run(x.ID); err != nil {
			return err
		}
		switch x.State {
		case api.Failed:
			s.tally.finished(x, api.Failed, api.CauseMachine)
		case api.Queued:
			s.tally.again(1)
		}
	}
	s.place()
	w.WriteHeader(http.StatusNoContent)
	return nil
}
