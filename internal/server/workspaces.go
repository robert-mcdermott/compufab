package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"compufab/internal/api"
)

// This file keeps track of files that outlive runs. A workspace is a volume on
// one node. Shared storage is on the nodes whose owners offer it, and needs no
// record here.

func volumeOf(workspaceID string) string { return "cfab-ws-" + workspaceID }

// assignment is what the run's node has to know about it.
func (r *run) assignment() api.Assignment {
	a := api.Assignment{RunSpec: r.Spec, User: r.User, Devices: r.GPUs}
	if share, ok := strings.CutPrefix(r.Spec.Workspace, api.SharedPrefix); ok {
		a.Share, a.Identity = share, r.identity
	} else if r.workspaceID != "" {
		a.Volume = volumeOf(r.workspaceID)
	}
	return a
}

// place is where a workspace is.
type place struct{ id, node string }

// workspaces lists those of one user, and where each is.
func (s *Store) workspaces(userID int64) (out []api.Workspace, at []place, err error) {
	rows, err := s.db.Query(`SELECT w.id, coalesce(n.id, ''), w.name, coalesce(n.name, ''), w.created_at, w.used_at,
		(SELECT json_group_array(id) FROM runs r WHERE r.workspace_id = w.id AND r.`+active+`)
		FROM workspaces w LEFT JOIN nodes n ON n.id = w.node_id WHERE w.user_id = ? AND w.team_app IS NULL AND w.deleted_at IS NULL ORDER BY w.name`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out = []api.Workspace{}
	for rows.Next() {
		var x api.Workspace
		var p place
		var node, runs string
		var created, used sql.NullInt64
		if err := rows.Scan(&p.id, &p.node, &x.Name, &node, &created, &used, &runs); err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal([]byte(runs), &x.Runs); err != nil {
			return nil, nil, err
		}
		if x.Nodes = []string{}; node != "" {
			x.Nodes = append(x.Nodes, node)
		}
		x.Created, x.LastUsed = fromMillis(created), fromMillis(used)
		out, at = append(out, x), append(at, p)
	}
	return out, at, rows.Err()
}

func (s *Store) workspace(userID int64, name string) (id, node string, err error) {
	err = s.db.QueryRow(`SELECT id, coalesce(node_id, '') FROM workspaces WHERE user_id = ? AND name = ? AND team_app IS NULL AND deleted_at IS NULL`, userID, name).Scan(&id, &node)
	return id, node, missing(err)
}

// addWorkspace only takes a name. The first run that uses it decides where it
// lives.
func (s *Store) addWorkspace(by actor, userID int64, name string) (id string, err error) {
	id = newID()
	return id, s.tx(func(tx *sql.Tx) error {
		err := oneRow(tx.Exec(`INSERT INTO workspaces(id, user_id, name, created_at) VALUES(?, ?, ?, ?) ON CONFLICT DO NOTHING`, id, userID, name, millis(time.Now())))
		if errors.Is(err, errNotFound) {
			return errTaken
		} else if err != nil {
			return err
		}
		return audit(tx, by, "workspace.add", name, "ID %s", id)
	})
}

var errInUse = errors.New("a run still uses this workspace; stop it first")

// deleteWorkspace gives up a workspace. Its node deletes the files as soon as
// it can be told to.
func (s *Store) deleteWorkspace(by actor, userID int64, name string) (nodeID string, err error) {
	return nodeID, s.tx(func(tx *sql.Tx) error {
		var id string
		var busy bool
		if err := missing(tx.QueryRow(`SELECT id, coalesce(node_id, ''), EXISTS (SELECT 1 FROM runs WHERE workspace_id = w.id AND `+active+`)
			FROM workspaces w WHERE user_id = ? AND name = ? AND team_app IS NULL AND deleted_at IS NULL`, userID, name).Scan(&id, &nodeID, &busy)); err != nil {
			return err
		} else if busy {
			return errInUse
		}
		if _, err := tx.Exec(`UPDATE workspaces SET deleted_at = ? WHERE id = ?`, millis(time.Now()), id); err != nil {
			return err
		}
		return audit(tx, by, "workspace.delete", name, "ID %s", id)
	})
}

// doomed lists the workspaces whose files a node still has to delete.
func (s *Store) doomed(nodeID string) (ids []string, err error) {
	rows, err := s.db.Query(`SELECT id FROM workspaces WHERE node_id = ? AND deleted_at IS NOT NULL`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) purged(id string) error {
	_, err := s.db.Exec(`UPDATE workspaces SET node_id = NULL WHERE id = ? AND deleted_at IS NOT NULL`, id)
	return err
}

// setIdentity records a user's IDs on shared storage. A user ID of 0 removes them.
func setIdentity(tx *sql.Tx, by actor, name string, id *api.Identity) error {
	var data any
	detail := "none"
	if id.UID != 0 {
		b, err := json.Marshal(id)
		if err != nil {
			return err
		}
		data, detail = string(b), fmt.Sprintf("user %d, group %d, other groups %v", id.UID, id.GID, id.Groups)
	}
	if err := oneRow(tx.Exec(`UPDATE users SET identity = ? WHERE name = ?`, data, name)); err != nil {
		return err
	}
	return audit(tx, by, "user.identity", name, "%s", detail)
}

// findWorkspace checks that u may use the workspace a run asks for. ID is
// empty for shared storage, where the file permissions decide.
func (s *Server) findWorkspace(u user, name string) (id, node string, err error) {
	if name == "" {
		return "", "", nil
	}
	bad := func(format string, args ...any) (string, string, error) {
		return "", "", &api.FieldError{Field: "workspace", Message: fmt.Sprintf(format, args...)}
	}
	if share, ok := strings.CutPrefix(name, api.SharedPrefix); ok {
		if !api.ShareName.MatchString(share) {
			return bad("%q is not the name of a shared storage", share)
		}
		who, err := s.store.user(u.Name)
		if err != nil {
			return "", "", err
		} else if who.Identity == nil {
			return bad("cannot be shared storage until an administrator has entered your user ID there")
		}
		return "", "", nil
	}
	id, node, err = s.store.workspace(u.id, name)
	if errors.Is(err, errNotFound) && name == api.MainWorkspace {
		if id, err = s.store.addWorkspace(u.actor(), u.id, name); errors.Is(err, errTaken) { // At the same moment.
			id, node, err = s.store.workspace(u.id, name)
		}
	}
	if errors.Is(err, errNotFound) {
		return bad("you have none named %q", name)
	}
	return id, node, err
}

// listWorkspaces returns the user's own workspaces, then the shared storage
// that some node has.
func (s *Server) listWorkspaces(w http.ResponseWriter, r *http.Request, u user) error {
	out, at, err := s.store.workspaces(u.id)
	if err != nil {
		return err
	}
	for i, p := range at {
		out[i].Size = s.keeps(p.node, p.id)
	}
	who, err := s.store.user(u.Name)
	if err != nil {
		return err
	}
	nodes, _, err := s.survey()
	if err != nil {
		return err
	}
	own := len(out)
	for _, n := range nodes {
		for _, share := range n.Info.Offer.Shares {
			i := slices.IndexFunc(out, func(x api.Workspace) bool { return x.Name == api.SharedPrefix+share })
			if i < 0 {
				i = len(out)
				out = append(out, api.Workspace{Name: api.SharedPrefix + share, Shared: true})
				if who.Identity == nil {
					out[i].Note = "an administrator has to enter your user ID there first"
				}
			}
			out[i].Nodes = append(out[i].Nodes, n.Name)
		}
	}
	slices.SortFunc(out[own:], func(a, b api.Workspace) int { return strings.Compare(a.Name, b.Name) })
	return send(w, 200, out)
}

func (s *Server) addWorkspace(w http.ResponseWriter, r *http.Request, u user) error {
	var req api.NewWorkspace
	if err := read(w, r, &req); err != nil {
		return err
	}
	if err := checkName(req.Name); err != nil {
		return err
	}
	if req.Name == api.NoWorkspace {
		return &api.FieldError{Field: "name", Message: "cannot be \"none\", which stands for no workspace"}
	}
	if _, err := s.store.addWorkspace(u.actor(), u.id, req.Name); errors.Is(err, errTaken) {
		return &api.Error{Status: 409, Field: "name", Message: err.Error()}
	} else if err != nil {
		return err
	}
	return send(w, 201, api.Workspace{Name: req.Name, Nodes: []string{}})
}

func (s *Server) deleteWorkspace(w http.ResponseWriter, r *http.Request, u user) error {
	node, err := s.store.deleteWorkspace(u.actor(), u.id, r.PathValue("name"))
	if errors.Is(err, errInUse) {
		return &api.Error{Status: 409, Message: err.Error()}
	} else if err != nil {
		return err
	}
	if x := s.session(node); x != nil {
		x.nudge()
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
