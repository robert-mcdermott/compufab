package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"compufab/internal/api"
)

// This file keeps the logins for private images. Machines have to download
// those by themselves, so they get a login when they need it, for one download.
// Everything else only knows that there is one, and which projects may use it.

const mostLogins = 200 // Each run takes the list along.

// rulesFor says what the logins mean for one project.
func rulesFor(logins []api.ImageLogin, project string) []api.LoginRule {
	var out []api.LoginRule
	for _, l := range logins {
		out = append(out, api.LoginRule{Registry: l.Registry, Mine: l.Everyone || slices.Contains(l.Projects, project)})
	}
	return out
}

// loginFor returns the rule for a project's image, or nil if it needs no login.
func (s *Server) loginFor(project, image string) *api.LoginRule {
	return api.LoginFor(rulesFor(*s.logins.Load(), project), image)
}

// refreshLogins has to follow every change.
func (s *Server) refreshLogins() error {
	s.learning.Lock()
	defer s.learning.Unlock()
	ls, err := s.store.imageLogins()
	if err == nil {
		s.logins.Store(&ls)
	}
	return err
}

func (s *Store) imageLogins() ([]api.ImageLogin, error) {
	rows, err := s.db.Query(`SELECT registry, user, everyone, changed_by, changed_at, used_at,
		(SELECT json_group_array(name) FROM (SELECT p.name FROM image_login_projects lp JOIN projects p ON p.id = lp.project_id
			WHERE lp.registry = l.registry ORDER BY p.name))
		FROM image_logins l ORDER BY registry`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.ImageLogin{}
	for rows.Next() {
		var l api.ImageLogin
		var changed, used sql.NullInt64
		var projects string
		if err := rows.Scan(&l.Registry, &l.User, &l.Everyone, &l.ChangedBy, &changed, &used, &projects); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(projects), &l.Projects); err != nil {
			return nil, err
		}
		l.ChangedAt, l.UsedAt = *fromMillis(changed), fromMillis(used)
		out = append(out, l)
	}
	return out, rows.Err()
}

// saveImageLogin makes a login, or replaces everything about it but what is
// left out: a password that is there already.
func (s *Store) saveImageLogin(by actor, registry string, c api.ImageLoginChange) error {
	return s.tx(func(tx *sql.Tx) error {
		var user, password string
		err := tx.QueryRow(`SELECT user, password FROM image_logins WHERE registry = ?`, registry).Scan(&user, &password)
		isNew := errors.Is(err, sql.ErrNoRows)
		if err != nil && !isNew {
			return err
		}
		what := "user " + c.User
		switch {
		case c.Password != "" && !isNew:
			what += ", with a new password"
		case c.Password == "" && isNew:
			return &api.FieldError{Field: "password", Message: "is needed"}
		case c.Password == "" && user != c.User:
			return &api.FieldError{Field: "password", Message: "is needed for another user"}
		case c.Password == "":
			c.Password = password
		}
		if isNew {
			var n int
			if err := tx.QueryRow(`SELECT count(*) FROM image_logins`).Scan(&n); err != nil {
				return err
			} else if n >= mostLogins {
				return &api.Error{Status: 409, Message: "there are too many logins already; remove some first"}
			}
		}
		if _, err := tx.Exec(`INSERT INTO image_logins(registry, user, password, everyone, changed_by, changed_at) VALUES(?, ?, ?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET user = excluded.user, password = excluded.password, everyone = excluded.everyone, changed_by = excluded.changed_by, changed_at = excluded.changed_at`,
			registry, c.User, c.Password, c.Everyone, by.name, millis(time.Now())); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM image_login_projects WHERE registry = ?`, registry); err != nil {
			return err
		}
		for _, p := range c.Projects {
			err := oneRow(tx.Exec(`INSERT INTO image_login_projects(registry, project_id) SELECT ?, id FROM projects WHERE name = ?`, registry, p))
			if errors.Is(err, errNotFound) {
				return &api.FieldError{Field: "projects", Message: "there is no project named " + p}
			} else if err != nil {
				return err
			}
		}
		return audit(tx, by, "image-login.save", registry, "%s, for %s", what, api.ImageLogin{Everyone: c.Everyone, Projects: c.Projects}.For())
	})
}

func (s *Store) removeImageLogin(by actor, registry string) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := oneRow(tx.Exec(`DELETE FROM image_logins WHERE registry = ?`, registry)); err != nil {
			return err
		}
		return audit(tx, by, "image-login.remove", registry, "")
	})
}

// takeImageLogin reads a login for a machine that is about to download an
// image, and records where it went.
func (s *Store) takeImageLogin(registry, run, node string) (l api.Login, err error) {
	return l, s.tx(func(tx *sql.Tx) error {
		if err := missing(tx.QueryRow(`UPDATE image_logins SET used_at = ? WHERE registry = ? RETURNING user, password`, millis(time.Now()), registry).Scan(&l.User, &l.Password)); err != nil {
			return err
		}
		return audit(tx, actor{}, "image-login.use", registry, "machine %s, for run %s", node, run)
	})
}

// sendLogin gives the node what it needs to download a run's image. Things may
// have changed since the run was submitted, so this looks at them again.
func (x *session) sendLogin(ctx context.Context, id string, r run) error {
	var l api.Login
	err := error(errNotFound)
	if rule := x.s.loginFor(r.Project, r.Spec.Image); rule != nil && rule.Mine {
		l, err = x.s.store.takeImageLogin(rule.Registry, r.ID, r.Node)
	}
	if errors.Is(err, errNotFound) {
		l = api.Login{Problem: "the login for this image was removed, or is no longer for the project " + r.Project}
	} else if err != nil {
		return err
	}
	body, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = x.call(ctx, "PUT", "/v1/runs/"+id+"/login", body)
	return err
}

func (s *Server) listImageLogins(w http.ResponseWriter, r *http.Request, u user) error {
	ls, err := s.store.imageLogins()
	if err != nil {
		return err
	}
	return send(w, 200, ls)
}

func (s *Server) saveImageLogin(w http.ResponseWriter, r *http.Request, u user) error {
	registry, err := api.CleanRegistry(r.PathValue("registry"))
	if err != nil {
		return err
	}
	var c api.ImageLoginChange
	if err := read(w, r, &c); err != nil {
		return err
	}
	if err := c.Normalize(registry); err != nil {
		return err
	}
	if err := s.store.saveImageLogin(u.actor(), registry, c); err != nil {
		return err
	}
	return s.loginsChanged(w)
}

func (s *Server) removeImageLogin(w http.ResponseWriter, r *http.Request, u user) error {
	registry, err := api.CleanRegistry(r.PathValue("registry"))
	if err != nil {
		return errNotFound
	}
	if err := s.store.removeImageLogin(u.actor(), registry); err != nil {
		return err
	}
	return s.loginsChanged(w)
}

func (s *Server) loginsChanged(w http.ResponseWriter) error {
	if err := s.refreshLogins(); err != nil {
		return err
	}
	s.place() // Which machines can take a run may have changed.
	w.WriteHeader(http.StatusNoContent)
	return nil
}
