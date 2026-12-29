package server

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"compufab/internal/api"
)

// This file keeps the apps of teams going. Such an app belongs to a project,
// and all its members can open it. At any moment it has at most one run, and a
// new one only once the last has ended, since both would use the same files.
//
//   - If it ends by itself, the same run starts again on the same machine, after
//     a while that gets longer if this goes on. Its capacity stays reserved.
//   - If its machine is lost, or taken back by its owner, it goes back into the
//     queue. With files it waits there for that machine.
//   - A change stops the run. The next one is made with the new settings.

const (
	againAfter = 10 * time.Second // How long an app that ended waits the first time.
	againMost  = 5 * time.Minute  // And at most.
	goodRun    = 10 * time.Minute // After running for this long, that starts anew.
)

type teamApp struct {
	name, project, template string
	projectID, userID       int64
	version, previous       int
	settings                api.TeamAppSettings
	rawSettings             string
	stopped                 bool
	note                    string // Why the server stopped it.
	createdBy               string
	createdAt               time.Time
	secrets                 []string // Their names.

	runID                string
	workspaceID          string
	filesNode, filesName string // The machine that has its files, once some have been written.
	port                 int

	restarts   int
	startAfter *time.Time
	lastEnd    string
	lastEndAt  *time.Time
}

func (s *Store) teamApps(where string, args ...any) ([]teamApp, error) {
	rows, err := s.db.Query(`SELECT t.name, p.name, t.project_id, t.user_id, u.name, t.template, t.version, t.previous, t.settings, t.stopped, t.note, t.created_at,
		coalesce(t.run_id, ''), coalesce(t.workspace_id, ''), coalesce(n.id, ''), coalesce(n.name, ''), coalesce(t.app_port, 0), t.restarts, t.start_after, t.last_end, t.last_end_at,
		(SELECT json_group_array(name) FROM (SELECT name FROM team_app_secrets WHERE app = t.name ORDER BY name))
		FROM team_apps t JOIN projects p ON p.id = t.project_id JOIN users u ON u.id = t.user_id
		LEFT JOIN workspaces w ON w.id = t.workspace_id LEFT JOIN nodes n ON n.id = w.node_id `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []teamApp{}
	for rows.Next() {
		var a teamApp
		var secrets string
		var created, after, ended sql.NullInt64
		if err := rows.Scan(&a.name, &a.project, &a.projectID, &a.userID, &a.createdBy, &a.template, &a.version, &a.previous, &a.rawSettings, &a.stopped, &a.note, &created,
			&a.runID, &a.workspaceID, &a.filesNode, &a.filesName, &a.port, &a.restarts, &after, &a.lastEnd, &ended, &secrets); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(a.rawSettings), &a.settings), json.Unmarshal([]byte(secrets), &a.secrets)); err != nil {
			return nil, err
		}
		a.createdAt, a.startAfter, a.lastEndAt = *fromMillis(created), fromMillis(after), fromMillis(ended)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) teamApp(name string) (teamApp, error) {
	as, err := s.teamApps(`WHERE t.name = ?`, name)
	if err == nil && len(as) == 0 {
		err = errNotFound
	}
	if err != nil {
		return teamApp{}, err
	}
	return as[0], nil
}

// addTeamApp stores a new one. The server starts it as soon as it looks.
func (s *Store) addTeamApp(by actor, a teamApp, secrets map[string]string) error {
	return s.tx(func(tx *sql.Tx) error {
		err := oneRow(tx.Exec(`INSERT INTO team_apps(name, project_id, user_id, template, version, settings, created_at)
			SELECT ?, p.id, ?, ?, ?, ?, ? FROM projects p WHERE p.name = ? ON CONFLICT DO NOTHING`,
			a.name, a.userID, a.template, a.version, a.rawSettings, millis(time.Now()), a.project))
		if errors.Is(err, errNotFound) {
			return errTaken
		} else if err != nil {
			return err
		}
		for name, value := range secrets {
			if err := setSecret(tx, a.name, name, value); err != nil {
				return err
			}
		}
		return audit(tx, by, "team-app.add", a.name, "%s version %d in project %s", a.template, a.version, a.project)
	})
}

func setSecret(tx *sql.Tx, app, name, value string) error {
	_, err := tx.Exec(`INSERT INTO team_app_secrets(app, name, value) VALUES(?, ?, ?) ON CONFLICT DO UPDATE SET value = excluded.value`, app, name, value)
	return err
}

// changeTeamApp stores new settings. If they matter to its run, that stops, and
// the next one has them.
func (s *Store) changeTeamApp(by actor, old, a teamApp, secrets map[string]string, remove []string, title string, again bool) error {
	return s.tx(func(tx *sql.Tx) error {
		err := oneRow(tx.Exec(`UPDATE team_apps SET version = ?, previous = ?, settings = ? WHERE name = ? AND version = ? AND settings = ?`,
			a.version, a.previous, a.rawSettings, a.name, old.version, old.rawSettings))
		if err != nil {
			return err
		}
		var what []string
		if a.version != old.version {
			what = append(what, fmt.Sprintf("version %d instead of %d", a.version, old.version))
		}
		if a.rawSettings != old.rawSettings {
			what = append(what, "settings")
		}
		for _, name := range remove {
			if _, err := tx.Exec(`DELETE FROM team_app_secrets WHERE app = ? AND name = ?`, a.name, name); err != nil {
				return err
			}
			what = append(what, "without secret "+name)
		}
		for _, name := range slices.Sorted(maps.Keys(secrets)) {
			if err := setSecret(tx, a.name, name, secrets[name]); err != nil {
				return err
			}
			what = append(what, "secret "+name)
		}
		if err := audit(tx, by, "team-app.change", a.name, "%s", strings.Join(what, ", ")); err != nil {
			return err
		}
		if !again { // Only people see the title.
			_, err := tx.Exec(`UPDATE runs SET spec = json_set(spec, '$.name', ?) WHERE id = ?`, title, a.runID)
			return err
		}
		return stopRun(tx, by, a.runID, "its settings have changed")
	})
}

// stopTeamApp stops one until somebody starts it, or starts it again.
func (s *Store) stopTeamApp(by actor, name string, stop bool) error {
	action := "team-app.start"
	if stop {
		action = "team-app.stop"
	}
	return s.tx(func(tx *sql.Tx) error {
		var run string
		err := tx.QueryRow(`UPDATE team_apps SET stopped = ?, note = '' WHERE name = ? AND stopped <> ? RETURNING coalesce(run_id, '')`, stop, name, stop).Scan(&run)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // It is so already.
		} else if err != nil {
			return err
		}
		if err := audit(tx, by, action, name, ""); err != nil || !stop {
			return err
		}
		return stopRun(tx, by, run, "its team app was stopped")
	})
}

var errHasFiles = errors.New("this app has files, which would be deleted too")

func (s *Store) removeTeamApp(by actor, name string, withFiles bool) error {
	return s.tx(func(tx *sql.Tx) error {
		var run, workspace string
		var filled bool
		if err := missing(tx.QueryRow(`SELECT coalesce(run_id, ''), coalesce(workspace_id, ''), coalesce((SELECT filled FROM workspaces WHERE id = workspace_id), 0)
			FROM team_apps WHERE name = ?`, name).Scan(&run, &workspace, &filled)); err != nil {
			return err
		} else if filled && !withFiles {
			return errHasFiles
		}
		if err := stopRun(tx, by, run, "its team app was removed"); err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM app_sessions WHERE run_id = ?`, `DELETE FROM app_tickets WHERE run_id = ?`, `DELETE FROM team_apps WHERE name = ?`} {
			if _, err := tx.Exec(q, name); err != nil {
				return err
			}
		}
		// Its node keeps the files until the run has ended.
		if _, err := tx.Exec(`UPDATE workspaces SET deleted_at = ? WHERE id = ?`, millis(time.Now()), workspace); err != nil {
			return err
		}
		detail := ""
		if filled {
			detail = "with its files"
		}
		return audit(tx, by, "team-app.remove", name, "%s", detail)
	})
}

// startTeamApp gives an app its next run, unless it has changed since a was
// read. The first run that has files gets a place for them.
func (s *Store) startTeamApp(a teamApp, spec api.RunSpec) (id string, err error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	id = newID()
	return id, s.tx(func(tx *sql.Tx) error {
		now := millis(time.Now())
		workspace := sql.NullString{String: a.workspaceID, Valid: a.workspaceID != ""}
		if !workspace.Valid && spec.Workspace != "" {
			workspace = sql.NullString{String: newID(), Valid: true}
			// People cannot use a colon in the names of theirs.
			if _, err := tx.Exec(`INSERT INTO workspaces(id, user_id, name, team_app, created_at) VALUES(?, ?, ?, ?, ?)`,
				workspace.String, a.userID, "team:"+a.name, a.name, now); err != nil {
				return err
			}
		}
		uses := workspace
		uses.Valid = uses.Valid && spec.Workspace != ""
		if uses.Valid {
			if err := oneRow(tx.Exec(`UPDATE workspaces SET used_at = ? WHERE id = ? AND deleted_at IS NULL`, now, uses)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO runs(id, project_id, user_id, spec, state, created_at, workspace_id, team_app) VALUES(?, ?, ?, ?, 'queued', ?, ?, ?)`,
			id, a.projectID, a.userID, string(data), now, uses, a.name); err != nil {
			return err
		}
		if err := oneRow(tx.Exec(`UPDATE team_apps SET run_id = ?, workspace_id = ?, restarts = 0, streak = 0, start_after = NULL, last_end = '', last_end_at = NULL
			WHERE name = ? AND NOT stopped AND version = ? AND settings = ? AND coalesce(run_id, '') = ?`,
			id, workspace, a.name, a.version, a.rawSettings, a.runID)); err != nil {
			return err
		}
		return audit(tx, actor{}, "run.submit", id, "for the team app %s, %s version %d in project %s", a.name, a.template, a.version, a.project)
	})
}

// startAgain has a run that ended by itself start once more where it was. It
// returns when.
func (s *Store) startAgain(r run, why string, ran, first time.Duration) (at time.Time, err error) {
	return at, s.tx(func(tx *sql.Tx) error {
		var streak int
		if err := missing(tx.QueryRow(`SELECT streak FROM team_apps WHERE run_id = ?`, r.ID).Scan(&streak)); err != nil {
			return err
		}
		if ran >= goodRun {
			streak = 0
		}
		now := time.Now()
		at = now.Add(min(first<<min(streak, 20), againMost))
		if err := oneRow(tx.Exec(`UPDATE runs SET state = 'assigned', attempt = attempt + 1, reason = ?, exit_code = NULL, assigned_at = ?, started_at = NULL, ready_at = NULL,
			finished_at = NULL, gpu_use = NULL, logs_done = 0 WHERE id = ? AND attempt = ? AND node_id = ? AND stop_requested = 0 AND `+placed,
			why+"; it starts again by itself", millis(at), r.ID, r.Attempt, r.nodeID)); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE team_apps SET restarts = restarts + 1, streak = ?, start_after = ?, last_end = ?, last_end_at = ? WHERE run_id = ?`,
			streak+1, millis(at), why, millis(now), r.ID)
		return err
	})
}

// move takes a run off its machine and puts it into the queue. The new attempt
// makes sure that the old copy ends.
func (s *Store) move(r run, why string) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := oneRow(tx.Exec(`UPDATE runs SET state = 'queued', attempt = attempt + 1, reason = ?, assigned_at = NULL, started_at = NULL, ready_at = NULL,
			gpu_use = NULL, logs_done = 0 WHERE id = ? AND attempt = ? AND stop_requested = 0 AND `+placed, why, r.ID, r.Attempt)); err != nil {
			return err
		}
		return audit(tx, actor{}, "run.requeue", r.ID, "%s", why)
	})
}

// secretsOf are the values that go to the machine and nowhere else.
func (s *Store) secretsOf(app string) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT name, value FROM team_app_secrets WHERE app = ?`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, rows.Err()
}

// ended says how an app that nobody stopped came to its end.
func ended(st api.RunStatus) string {
	switch {
	case st.Reason != "":
		return st.Reason
	case st.ExitCode != nil:
		return fmt.Sprintf("exited with code %d", *st.ExitCode)
	}
	return "it ended"
}

// startAgain does so for a run whose end its node reports.
func (x *session) startAgain(r run, st api.RunStatus) error {
	var ran time.Duration
	if st.StartedAt != nil && st.FinishedAt != nil {
		ran = st.FinishedAt.Sub(*st.StartedAt)
	}
	why := ended(st)
	at, err := x.s.store.startAgain(r, why, ran, x.s.againAfter)
	if err != nil {
		return err
	}
	x.s.forgetLogs(r.ID, r.Attempt)
	x.s.tally.again(1)
	x.log.Warn("an app of a team ended; starting it again", "app", r.team, "run", r.ID, "reason", why, "at", at)
	return nil
}

// watchTeamApps compares what should run with what does.
func (s *Server) watchTeamApps() {
	for {
		if err := s.tend(); err != nil && s.ctx.Err() == nil {
			s.log.Error("looking after the apps of teams", "error", err)
		}
		select {
		case <-time.After(time.Second):
		case <-s.ctx.Done():
			return
		}
	}
}

func (s *Server) tend() error {
	s.tending.Lock()
	defer s.tending.Unlock()
	as, err := s.store.teamApps(`WHERE NOT t.stopped`)
	if err != nil || len(as) == 0 {
		return err
	}
	rs, err := s.store.runs(`WHERE r.id IN (SELECT run_id FROM team_apps WHERE NOT stopped)`)
	if err != nil {
		return err
	}
	runs := map[string]run{}
	for _, r := range rs {
		runs[r.ID] = r
	}
	drained, err := s.store.drained()
	if err != nil {
		return err
	}
	now, changed := time.Now(), false
	var errs []error
	for _, a := range as {
		r, ok := runs[a.runID]
		if ok && !r.State.Final() {
			if n := s.session(r.nodeID); n != nil && r.State == api.Assigned && r.startAfter != nil && !now.Before(*r.startAfter) {
				n.nudge()
			}
			if r.State == api.Running && r.workspaceID == "" && drained[r.nodeID] && s.fitsNow(r) {
				if err := s.store.move(r, "its machine takes no more work"); err == nil {
					changed = true
					if n := s.session(r.nodeID); n != nil {
						n.nudge()
					}
				} else if !errors.Is(err, errNotFound) {
					errs = append(errs, err)
				}
			}
			continue
		}
		if ok && r.State != api.Cancelled && r.FinishedAt != nil && now.Sub(*r.FinishedAt) < s.againAfter {
			continue
		}
		t, _, err := s.store.template(a.template, a.version)
		var spec api.RunSpec
		if err == nil {
			spec, err = t.TeamSpec(a.name, a.settings)
		}
		if err == nil {
			_, err = s.store.startTeamApp(a, spec)
		}
		if errors.Is(err, errNotFound) {
			continue // It has just been changed. The next round will tell.
		} else if err != nil {
			errs = append(errs, fmt.Errorf("starting %s: %w", a.name, err))
			continue
		}
		changed = true
	}
	if changed {
		s.place()
	}
	return errors.Join(errs...)
}

// drained lists the nodes that take no new work because of an administrator.
func (s *Store) drained() (map[string]bool, error) {
	nodes, err := s.nodes()
	out := map[string]bool{}
	for _, n := range nodes {
		if n.State == api.NodeDraining {
			out[n.ID] = true
		}
	}
	return out, err
}

// fitsNow reports whether a run could start on another machine at once.
func (s *Server) fitsNow(r run) bool {
	b := s.board.Load()
	if b == nil {
		return false
	}
	r.State = api.Queued // It wants room, rather than having some.
	c := s.claimOf(r, time.Now())
	return slices.ContainsFunc(b.slots, func(x slot) bool {
		_, ok := c.fits(b.free[x.id])
		return ok && x.closed == "" && x.id != r.nodeID && x.refuses(&c) == nil && b.held[x.id] == nil
	})
}

// Handlers.

// viewTeam is an app as u may see it.
func (s *Server) viewTeam(a teamApp, u user) (out api.TeamApp, err error) {
	t, _, err := s.store.template(a.template, a.version)
	if err != nil {
		return out, err
	}
	spec, err := t.TeamSpec(a.name, a.settings)
	if err != nil {
		return out, err
	}
	out = api.TeamApp{Name: a.name, Title: spec.Name, Description: t.Description, Project: a.project, State: api.TeamStopped, Reason: a.note}
	if out.CanOpen, err = s.store.isMember(a.project, u.id); err != nil {
		return out, err
	}
	if !a.stopped {
		out.State = api.TeamStarting
	}
	d := &api.TeamAppDetails{Template: a.template, Version: a.version, Previous: a.previous, Settings: a.settings, Secrets: a.secrets, Spec: spec,
		Run: a.runID, FilesOn: a.filesName, Restarts: a.restarts, LastEnd: a.lastEnd, LastEndAt: a.lastEndAt, CreatedBy: a.createdBy, CreatedAt: a.createdAt}
	if a.runID != "" {
		x, err := s.store.run(a.runID)
		if err != nil {
			return out, err
		}
		if r := s.view(x); !r.State.Final() {
			out.State, out.Reason, d.Node = api.TeamStateOf(r), r.Reason, r.Node
			if r.App != nil {
				out.ReadyAt = r.App.ReadyAt
			}
		}
	}
	if u.Role != api.Admin {
		return out, nil
	}
	d.FilesSize = s.keeps(a.filesNode, a.workspaceID)
	if latest, retired, err := s.store.template(a.template, 0); err != nil {
		return out, err
	} else if !retired {
		d.Latest = latest.Version
	}
	out.Manage = d
	return out, nil
}

// teamAppFor finds one that the user may see. Others look as if they do not exist.
func (s *Server) teamAppFor(u user, name string) (teamApp, error) {
	a, err := s.store.teamApp(name)
	if err != nil || u.Role == api.Admin {
		return a, err
	}
	if ok, err := s.store.isMember(a.project, u.id); err != nil || !ok {
		return teamApp{}, cmp.Or(err, errNotFound)
	}
	return a, nil
}

func (s *Server) sendTeamApp(w http.ResponseWriter, status int, u user, name string) error {
	a, err := s.teamAppFor(u, name)
	if err != nil {
		return err
	}
	out, err := s.viewTeam(a, u)
	if err != nil {
		return err
	}
	return send(w, status, out)
}

func (s *Server) listTeamApps(w http.ResponseWriter, r *http.Request, u user) error {
	as, err := s.store.teamApps(`WHERE ? OR EXISTS (SELECT 1 FROM members m WHERE m.project_id = t.project_id AND m.user_id = ?) ORDER BY t.name`, u.Role == api.Admin, u.id)
	if err != nil {
		return err
	}
	out := []api.TeamApp{}
	for _, a := range as {
		x, err := s.viewTeam(a, u)
		if err != nil {
			return err
		}
		out = append(out, x)
	}
	return send(w, 200, out)
}

func (s *Server) showTeamApp(w http.ResponseWriter, r *http.Request, u user) error {
	return s.sendTeamApp(w, 200, u, r.PathValue("name"))
}

// checkTeamApp makes sure that an app can run with what a says, and returns
// what its run will be.
func (s *Server) checkTeamApp(a *teamApp, secrets []string) (spec api.RunSpec, err error) {
	t, _, err := s.store.template(a.template, a.version)
	if errors.Is(err, errNotFound) {
		return spec, &api.FieldError{Field: "version", Message: "there is no such version of this app"}
	} else if err != nil {
		return spec, err
	}
	a.settings.Title = strings.TrimSpace(a.settings.Title)
	if spec, err = t.TeamSpec(a.name, a.settings); err != nil {
		return spec, err
	}
	probe := spec // Secret variables have to follow the same rules.
	probe.Env = maps.Clone(spec.Env)
	for _, name := range secrets {
		probe.Env[name] = ""
	}
	if err := probe.Normalize(); err != nil {
		var field *api.FieldError
		if errors.As(err, &field) && field.Field == "env" {
			field.Field = "secrets"
		}
		return spec, err
	}
	for _, name := range secrets {
		if _, ok := a.settings.Env[name]; ok {
			return spec, &api.FieldError{Field: "secrets", Message: name + " is among the other variables too; give it only once"}
		}
	}
	if rule := s.loginFor(a.project, spec.Image); rule != nil && !rule.Mine {
		return spec, &api.Error{Status: 400, Message: "the project " + a.project + " may not use the images at " + rule.Registry}
	}
	quota, err := s.store.quota(a.project)
	if err != nil {
		return spec, err
	}
	x := run{Run: api.Run{Spec: spec, Project: a.project}, team: a.name}
	if spec.Workspace != "" {
		x.workspaceID, x.workspaceNode = a.workspaceID, a.filesNode
	}
	if why, err := s.impossibleNow(x, quota); err != nil {
		return spec, err
	} else if why != "" {
		return spec, &api.Error{Status: 400, Message: why}
	}
	b, err := json.Marshal(a.settings)
	a.rawSettings = string(b)
	return spec, err
}

func (s *Server) addTeamApp(w http.ResponseWriter, r *http.Request, u user) error {
	var req api.NewTeamApp
	if err := read(w, r, &req); err != nil {
		return err
	}
	if err := api.CheckTeamAppName(req.Name); err != nil {
		return err
	}
	if !s.gate.open() {
		return errNoAddress
	}
	if _, err := s.store.quota(req.Project); errors.Is(err, errNotFound) {
		return &api.FieldError{Field: "project", Message: "there is no such project"}
	} else if err != nil {
		return err
	}
	t, retired, err := s.store.template(req.Template, 0)
	if errors.Is(err, errNotFound) || retired {
		return &api.FieldError{Field: "template", Message: "there is no app by this name in the catalog"}
	} else if err != nil {
		return err
	}
	a := teamApp{name: req.Name, project: req.Project, userID: u.id, template: t.Name, version: t.Version, settings: req.TeamAppSettings}
	if _, err := s.checkTeamApp(&a, slices.Collect(maps.Keys(req.Secrets))); err != nil {
		return err
	}
	if err := s.store.addTeamApp(u.actor(), a, req.Secrets); errors.Is(err, errTaken) {
		return &api.Error{Status: 409, Field: "name", Message: err.Error()}
	} else if err != nil {
		return err
	}
	if err := s.tend(); err != nil {
		return err
	}
	return s.sendTeamApp(w, 201, u, a.name)
}

func (s *Server) changeTeamApp(w http.ResponseWriter, r *http.Request, u user) error {
	var req api.TeamAppChange
	if err := read(w, r, &req); err != nil {
		return err
	}
	old, err := s.store.teamApp(r.PathValue("name"))
	if err != nil {
		return err
	}
	was, err := s.checkTeamApp(new(old), nil) // It may be impossible by now, which does not matter.
	var no *api.Error
	if err != nil && !errors.As(err, &no) {
		return err
	}
	a := old
	if req.Settings != nil {
		a.settings = *req.Settings
	}
	if req.Version != nil && *req.Version != a.version {
		if a.version = *req.Version; a.version == 0 {
			t, retired, err := s.store.template(a.template, 0)
			if err != nil {
				return err
			} else if retired {
				return &api.Error{Status: 409, Message: "this app is not in the catalog any more, so there is no newer version"}
			}
			a.version = t.Version
		}
		if a.version != old.version {
			a.previous = old.version
		}
	}
	for _, name := range req.Remove {
		if !slices.Contains(a.secrets, name) {
			return &api.FieldError{Field: "remove_secrets", Message: "there is no secret " + name}
		}
	}
	secrets := slices.DeleteFunc(slices.Clone(a.secrets), func(x string) bool { return slices.Contains(req.Remove, x) })
	for name := range req.Secrets {
		secrets = append(secrets, name)
	}
	spec, err := s.checkTeamApp(&a, secrets)
	if err != nil {
		return err
	}
	was.Name = spec.Name
	is, _ := json.Marshal(spec)
	before, _ := json.Marshal(was)
	other := len(req.Secrets)+len(req.Remove) > 0
	again := string(is) != string(before) || other
	if a.version == old.version && a.rawSettings == old.rawSettings && !other {
		return s.sendTeamApp(w, 200, u, a.name)
	}
	if err := s.store.changeTeamApp(u.actor(), old, a, req.Secrets, req.Remove, spec.Name, again); errors.Is(err, errNotFound) {
		return &api.Error{Status: 409, Message: "someone else has just changed this app; look at it again"}
	} else if err != nil {
		return err
	}
	return s.teamAppChanged(w, u, a)
}

// teamAppChanged acts on what is stored now, and shows it.
func (s *Server) teamAppChanged(w http.ResponseWriter, u user, a teamApp) error {
	if a.runID != "" {
		x, err := s.store.run(a.runID)
		if err != nil {
			return err
		}
		if n := s.session(x.nodeID); n != nil {
			n.nudge()
		}
	}
	if err := s.tend(); err != nil {
		return err
	}
	s.place()
	return s.sendTeamApp(w, 200, u, a.name)
}

func (s *Server) stopTeamApp(stop bool) handler {
	return func(w http.ResponseWriter, r *http.Request, u user) error {
		a, err := s.store.teamApp(r.PathValue("name"))
		if err != nil {
			return err
		}
		if err := s.store.stopTeamApp(u.actor(), a.name, stop); err != nil {
			return err
		}
		return s.teamAppChanged(w, u, a)
	}
}

// removeTeamApp deletes one. If it has files, that takes ?files=delete.
func (s *Server) removeTeamApp(w http.ResponseWriter, r *http.Request, u user) error {
	a, err := s.store.teamApp(r.PathValue("name"))
	if err != nil {
		return err
	}
	if err := s.store.removeTeamApp(u.actor(), a.name, r.URL.Query().Get("files") == "delete"); errors.Is(err, errHasFiles) {
		return &api.Error{Status: 409, Message: err.Error()}
	} else if err != nil {
		return err
	}
	for _, n := range s.connected() {
		n.nudge()
	}
	go s.place()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// giveUpTeamApps stops those whose files are on a node that is being removed.
// Starting them elsewhere with nothing would look as if all were well.
func giveUpTeamApps(tx *sql.Tx, nodeID, node string, now int64) error {
	const those = `(SELECT t.run_id FROM team_apps t JOIN workspaces w ON w.id = t.workspace_id WHERE w.node_id = ? AND w.filled AND w.deleted_at IS NULL)`
	if _, err := tx.Exec(`UPDATE runs SET stop_requested = 1, stop_reason = 'its files were removed with its machine' WHERE id IN `+those+` AND `+active, nodeID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE runs SET state = 'cancelled', logs_done = 1, outputs_done = 1, finished_at = ? WHERE id IN `+those+` AND state = 'queued'`, now, nodeID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE team_apps SET stopped = 1, note = ?, workspace_id = NULL WHERE run_id IN `+those,
		"its files were on "+node+", which was removed. When it is started, it begins without any", nodeID)
	return err
}
