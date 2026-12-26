package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"compufab/internal/api"
)

// This file keeps the catalog: the apps that people can launch.

// builtIn templates come with CompuFab. A newer release replaces them, unless
// an administrator has changed or retired them.
var builtIn = []api.Template{
	jupyterLab(api.Template{
		Name:        "jupyterlab",
		Title:       "JupyterLab",
		Description: "Notebooks, a terminal and a file browser, with Python.",
		Image:       "quay.io/jupyter/base-notebook:lab-4.7.0",
		CPUs:        1, Memory: 2 << 30, Disk: 5 << 30,
		IdleAfter: api.Duration(2 * time.Hour),
	}),
	jupyterLab(api.Template{
		Name:        "jupyterlab-gpu",
		Title:       "JupyterLab with a GPU",
		Description: "Notebooks with PyTorch on an NVIDIA GPU. The first start on a machine downloads about 5 GB.",
		Image:       "quay.io/jupyter/pytorch-notebook:cuda13-lab-4.7.0", // Needs NVIDIA driver 580 or newer.
		CPUs:        2, Memory: 16 << 30, Disk: 20 << 30,
		GPUs: 1, GPUMemory: 8 << 30,
		IdleAfter: api.Duration(time.Hour), // Others may be waiting for the GPU.
	}),
}

// jupyterLab fills in what every template with JupyterLab has in common.
func jupyterLab(t api.Template) api.Template {
	// It listens on the container's loopback address only and needs no login
	// of its own, because the app gateway decides who gets in.
	t.Command = []string{"jupyter", "lab", "--ServerApp.ip=127.0.0.1", "--ServerApp.port=8888", "--ServerApp.allow_remote_access=True",
		"--IdentityProvider.token=", "--ServerApp.root_dir=/workspace"}
	t.Env = map[string]string{"PYTHONUSERBASE": "/workspace/.python"} // What "pip install --user" adds is still there next time.
	t.Port, t.Ready, t.Open, t.Workspace = 8888, "/api", "/lab", "/workspace"
	t.Background = []string{"/lab/api/workspaces"} // An open tab saves its layout every 10 seconds.
	return t
}

func (s *Store) addBuiltIn(ts []api.Template) error {
	for _, t := range ts {
		if err := t.Normalize(); err != nil {
			return err
		}
		old, retired, err := s.template(t.Name, 0)
		if errors.Is(err, errNotFound) || err == nil && !retired && old.CreatedBy == "" {
			_, err = s.saveTemplate(actor{}, t)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

const templateQuery = `SELECT name, version, spec, created_by, created_at, retired_at IS NOT NULL FROM templates t `

func scanTemplate(row interface{ Scan(...any) error }) (t api.Template, retired bool, err error) {
	var name, by, spec string
	var version int
	var created sql.NullInt64
	if err := row.Scan(&name, &version, &spec, &by, &created, &retired); err != nil {
		return t, false, missing(err)
	}
	err = json.Unmarshal([]byte(spec), &t)
	t.Name, t.Version, t.CreatedBy, t.CreatedAt = name, version, by, fromMillis(created)
	return t, retired, err
}

func (s *Store) templates(where string, args ...any) ([]api.Template, error) {
	rows, err := s.db.Query(templateQuery+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.Template{}
	for rows.Next() {
		t, _, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// template returns one version, or the latest if version is 0.
func (s *Store) template(name string, version int) (t api.Template, retired bool, err error) {
	return scanTemplate(s.db.QueryRow(templateQuery+`WHERE name = ? AND (? = 0 OR version = ?) ORDER BY version DESC LIMIT 1`, name, version, version))
}

// saveTemplate adds a version, unless nothing has changed.
func (s *Store) saveTemplate(by actor, t api.Template) (api.Template, error) {
	t.Version, t.CreatedBy, t.CreatedAt = 0, "", nil
	data, err := json.Marshal(t)
	if err != nil {
		return t, err
	}
	err = s.tx(func(tx *sql.Tx) error {
		var latest int
		var same bool
		err := tx.QueryRow(`SELECT version, spec = ? AND retired_at IS NULL FROM templates WHERE name = ? ORDER BY version DESC LIMIT 1`, string(data), t.Name).Scan(&latest, &same)
		if err != nil && !errors.Is(err, sql.ErrNoRows) || same {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO templates(name, version, spec, created_by, created_at) VALUES(?, ?, ?, ?, ?)`,
			t.Name, latest+1, string(data), by.name, millis(time.Now())); err != nil {
			return err
		}
		return audit(tx, by, "template.save", t.Name, "version %d, image %s", latest+1, t.Image)
	})
	if err != nil {
		return t, err
	}
	t, _, err = s.template(t.Name, 0)
	return t, err
}

// retireTemplate takes a template out of the catalog.
func (s *Store) retireTemplate(by actor, name string) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := oneRow(tx.Exec(`UPDATE templates SET retired_at = ? WHERE name = ? AND retired_at IS NULL
			AND version = (SELECT max(version) FROM templates WHERE name = ?)`, millis(time.Now()), name, name)); err != nil {
			return err
		}
		return audit(tx, by, "template.retire", name, "")
	})
}

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request, u user) error {
	ts, err := s.store.templates(`WHERE retired_at IS NULL AND version = (SELECT max(version) FROM templates WHERE name = t.name) ORDER BY name`)
	if err != nil {
		return err
	}
	return send(w, 200, ts)
}

// templateHistory returns every version of a template, newest first.
func (s *Server) templateHistory(w http.ResponseWriter, r *http.Request, u user) error {
	ts, err := s.store.templates(`WHERE name = ? ORDER BY version DESC`, r.PathValue("name"))
	if err != nil {
		return err
	} else if len(ts) == 0 {
		return errNotFound
	}
	return send(w, 200, ts)
}

func (s *Server) saveTemplate(w http.ResponseWriter, r *http.Request, u user) error {
	var t api.Template
	if err := read(w, r, &t); err != nil {
		return err
	}
	if name := r.PathValue("name"); t.Name != "" && t.Name != name {
		return &api.FieldError{Field: "name", Message: "does not match the address"}
	} else if t.Name = name; true {
		if err := checkName(name); err != nil {
			return err
		}
	}
	if err := t.Normalize(); err != nil {
		return err
	}
	t, err := s.store.saveTemplate(u.actor(), t)
	if err != nil {
		return err
	}
	return send(w, 200, t)
}

func (s *Server) retireTemplate(w http.ResponseWriter, r *http.Request, u user) error {
	if err := s.store.retireTemplate(u.actor(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
