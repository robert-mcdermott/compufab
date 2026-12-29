package server

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"compufab/internal/api"

	_ "modernc.org/sqlite"
)

// Each entry upgrades the database by one version. Never edit an entry that
// has been released; add another.
var migrations = []string{`
CREATE TABLE users (
	id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, role TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE api_tokens (
	hash BLOB PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id), name TEXT NOT NULL,
	created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL);
CREATE TABLE projects (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE);
CREATE TABLE join_tokens (
	hash BLOB PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id),
	expires_at INTEGER NOT NULL, used_at INTEGER);
CREATE TABLE nodes (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, info TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL, last_seen_at INTEGER, removed_at INTEGER);
CREATE UNIQUE INDEX nodes_name ON nodes(name) WHERE removed_at IS NULL;
CREATE TABLE runs (
	seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE,
	project_id INTEGER NOT NULL REFERENCES projects(id), user_id INTEGER NOT NULL REFERENCES users(id),
	request_key TEXT, spec TEXT NOT NULL, state TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
	stop_requested INTEGER NOT NULL DEFAULT 0, logs_done INTEGER NOT NULL DEFAULT 0,
	node_id TEXT REFERENCES nodes(id), exit_code INTEGER,
	created_at INTEGER NOT NULL, assigned_at INTEGER, started_at INTEGER, finished_at INTEGER,
	UNIQUE (user_id, request_key));
CREATE INDEX runs_active ON runs(state, node_id) WHERE state NOT IN ('succeeded','failed','cancelled');
`, `
ALTER TABLE users ADD COLUMN password TEXT;
ALTER TABLE users ADD COLUMN disabled_at INTEGER;
ALTER TABLE api_tokens ADD COLUMN last_used_at INTEGER;
CREATE TABLE sessions (
	hash BLOB PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id),
	may_reset INTEGER NOT NULL, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL);
CREATE TABLE sign_in_codes (
	hash BLOB PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id),
	may_reset INTEGER NOT NULL, expires_at INTEGER NOT NULL);
ALTER TABLE projects ADD COLUMN quota TEXT NOT NULL DEFAULT '{}';
CREATE TABLE members (
	project_id INTEGER NOT NULL REFERENCES projects(id), user_id INTEGER NOT NULL REFERENCES users(id),
	PRIMARY KEY (project_id, user_id)) WITHOUT ROWID;
INSERT INTO members SELECT p.id, u.id FROM projects p, users u;
ALTER TABLE nodes ADD COLUMN drained_at INTEGER;
ALTER TABLE runs ADD COLUMN attempt INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN losses INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN outputs TEXT;
ALTER TABLE runs ADD COLUMN outputs_done INTEGER NOT NULL DEFAULT 0;
UPDATE runs SET attempt = 1 WHERE node_id IS NOT NULL;
UPDATE runs SET reason = '' WHERE state = 'queued';
UPDATE runs SET outputs_done = 1 WHERE state IN ('succeeded','failed','cancelled');
CREATE TABLE audit (
	seq INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, user TEXT NOT NULL, action TEXT NOT NULL,
	target TEXT NOT NULL, detail TEXT NOT NULL, address TEXT NOT NULL);
`, `
ALTER TABLE users ADD COLUMN identity TEXT;
CREATE TABLE templates (
	name TEXT NOT NULL, version INTEGER NOT NULL, spec TEXT NOT NULL, created_by TEXT NOT NULL,
	created_at INTEGER NOT NULL, retired_at INTEGER, PRIMARY KEY (name, version));
CREATE TABLE workspaces (
	id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id), name TEXT NOT NULL,
	node_id TEXT REFERENCES nodes(id), filled INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL, used_at INTEGER, deleted_at INTEGER);
CREATE UNIQUE INDEX workspaces_name ON workspaces(user_id, name) WHERE deleted_at IS NULL;
ALTER TABLE runs ADD COLUMN workspace_id TEXT REFERENCES workspaces(id);
ALTER TABLE runs ADD COLUMN ready_at INTEGER;
ALTER TABLE runs ADD COLUMN locked_by TEXT;
ALTER TABLE runs ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN app_port INTEGER;
CREATE INDEX runs_app_port ON runs(app_port) WHERE app_port IS NOT NULL;
CREATE TABLE app_tickets (
	hash BLOB PRIMARY KEY, run_id TEXT NOT NULL, expires_at INTEGER NOT NULL,
	session BLOB NOT NULL REFERENCES sessions(hash) ON DELETE CASCADE);
CREATE TABLE app_sessions (
	hash BLOB PRIMARY KEY, run_id TEXT NOT NULL,
	session BLOB NOT NULL REFERENCES sessions(hash) ON DELETE CASCADE);
`, `
ALTER TABLE runs ADD COLUMN gpus TEXT;
ALTER TABLE runs ADD COLUMN gpu_use TEXT;
`, `
CREATE TABLE load (
	at INTEGER PRIMARY KEY, samples INTEGER NOT NULL,
	offered_cpus REAL NOT NULL, offered_memory REAL NOT NULL, offered_gpus REAL NOT NULL,
	reserved_cpus REAL NOT NULL, reserved_memory REAL NOT NULL, reserved_gpus REAL NOT NULL,
	used_cpus REAL NOT NULL, used_memory REAL NOT NULL, used_gpus REAL NOT NULL);
CREATE INDEX runs_started ON runs(started_at);
CREATE INDEX runs_finished ON runs(finished_at);
CREATE INDEX audit_at ON audit(at);
`, `
CREATE TABLE settings (name TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID;
ALTER TABLE runs ADD COLUMN saved_at INTEGER;
ALTER TABLE runs ADD COLUMN log_deleted_at INTEGER;
ALTER TABLE runs ADD COLUMN outputs_deleted_at INTEGER;
`, `
CREATE TABLE connections (
	issuer TEXT NOT NULL, subject TEXT NOT NULL, user_id INTEGER NOT NULL UNIQUE REFERENCES users(id),
	label TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY (issuer, subject)) WITHOUT ROWID;
`, `
ALTER TABLE runs ADD COLUMN assistant TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE uploads (
	id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id), run_id TEXT UNIQUE REFERENCES runs(id),
	files INTEGER NOT NULL DEFAULT 0, size INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
`, `
CREATE TABLE image_logins (
	registry TEXT PRIMARY KEY, user TEXT NOT NULL, password TEXT NOT NULL, everyone INTEGER NOT NULL,
	changed_by TEXT NOT NULL, changed_at INTEGER NOT NULL, used_at INTEGER) WITHOUT ROWID;
CREATE TABLE image_login_projects (
	registry TEXT NOT NULL REFERENCES image_logins(registry) ON DELETE CASCADE, project_id INTEGER NOT NULL REFERENCES projects(id),
	PRIMARY KEY (registry, project_id)) WITHOUT ROWID;
`, `
CREATE TABLE team_apps (
	name TEXT PRIMARY KEY, project_id INTEGER NOT NULL REFERENCES projects(id), user_id INTEGER NOT NULL REFERENCES users(id),
	template TEXT NOT NULL, version INTEGER NOT NULL, previous INTEGER NOT NULL DEFAULT 0, settings TEXT NOT NULL,
	stopped INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
	run_id TEXT REFERENCES runs(id), workspace_id TEXT REFERENCES workspaces(id), app_port INTEGER,
	restarts INTEGER NOT NULL DEFAULT 0, streak INTEGER NOT NULL DEFAULT 0, start_after INTEGER,
	last_end TEXT NOT NULL DEFAULT '', last_end_at INTEGER);
CREATE TABLE team_app_secrets (
	app TEXT NOT NULL REFERENCES team_apps(name) ON DELETE CASCADE, name TEXT NOT NULL, value TEXT NOT NULL,
	PRIMARY KEY (app, name)) WITHOUT ROWID;
ALTER TABLE runs ADD COLUMN team_app TEXT;
ALTER TABLE workspaces ADD COLUMN team_app TEXT;
`}

// Runs that have not ended, and those that also hold capacity on a node. A
// queued run may still name the node that lost it.
const (
	active = `state NOT IN ('succeeded','failed','cancelled')`
	placed = `state NOT IN ('succeeded','failed','cancelled','queued')`
)

var errNotFound = errors.New("not found")

// Store keeps all durable state except certificates and log files.
type Store struct {
	db     *sql.DB
	issuer string // The address of the sign-in provider, or empty.
}

func openDatabase(file string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+file+
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// One connection avoids lock conflicts inside the process. Every query
	// here is short and finishes before the next begins.
	db.SetMaxOpenConns(1)
	return db, nil
}

// openStore opens the database in dir, and upgrades one of an older version.
func openStore(dir string) (*Store, error) { return openStoreAs(dir, true) }

func openStoreAs(dir string, keepCopy bool) (*Store, error) {
	db, err := openDatabase(filepath.Join(dir, "cfab.db"))
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(dir, keepCopy); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// migrate brings the database up to date, all at once or not at all. First it
// makes a copy, for going back to the older version.
func (s *Store) migrate(dir string, keepCopy bool) error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	copied := filepath.Join(dir, upgradeCopy)
	if v > len(migrations) {
		err := fmt.Errorf("the database is from a newer CompuFab (version %d, this one knows %d)", v, len(migrations))
		if _, missing := os.Stat(copied); missing == nil {
			err = fmt.Errorf("%w; to go back to how it was before the upgrade: cfab server restore --data %s %s", err, dir, copied)
		}
		return err
	}
	if v == len(migrations) {
		return nil
	}
	unlock, err := lockDir(dir) // A server of the older version may still be running.
	if err != nil {
		return fmt.Errorf("the database has to be upgraded: %w", err)
	}
	defer unlock()
	if v > 0 && keepCopy {
		if err := os.Remove(copied + ".new"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := copyDatabase(filepath.Join(dir, "cfab.db"), copied+".new"); err != nil {
			return fmt.Errorf("the database has to be upgraded, but could not be copied before: %w", err)
		}
		if err := os.Rename(copied+".new", copied); err != nil {
			return err
		}
	}
	return s.tx(func(tx *sql.Tx) error {
		for ; v < len(migrations); v++ {
			if _, err := tx.Exec(migrations[v] + fmt.Sprintf("PRAGMA user_version = %d;", v+1)); err != nil {
				return fmt.Errorf("upgrading the database to version %d: %w", v+1, err)
			}
		}
		return nil
	})
}

func (s *Store) tx(f func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func millis(t time.Time) int64 { return t.UnixMilli() }

func fromMillis(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := time.UnixMilli(n.Int64).UTC()
	return &t
}

func toMillis(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMilli()
}

func newID() string { return strings.ToLower(rand.Text()[:10]) }

// actor is who caused a change. An empty name means the server itself.
type actor struct{ name, address string }

// audit records a change in the same transaction that makes it, so there is
// never one without the other.
func audit(tx *sql.Tx, by actor, action, target, format string, args ...any) error {
	_, err := tx.Exec(`INSERT INTO audit(at, user, action, target, detail, address) VALUES(?, ?, ?, ?, ?, ?)`,
		millis(time.Now()), by.name, action, target, fmt.Sprintf(format, args...), by.address)
	return err
}

func (s *Store) auditLog(before int64, limit int) ([]api.AuditEntry, error) {
	rows, err := s.db.Query(`SELECT seq, at, user, action, target, detail, address FROM audit
		WHERE ? = 0 OR seq < ? ORDER BY seq DESC LIMIT ?`, before, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.AuditEntry{}
	for rows.Next() {
		var e api.AuditEntry
		var at int64
		if err := rows.Scan(&e.Seq, &at, &e.User, &e.Action, &e.Target, &e.Detail, &e.From); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

func hash(secret []byte) []byte { h := sha256.Sum256(secret); return h[:] }

// Setup creates the first administrator and project.
func (s *Store) setup() error {
	return s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO users(name, role, created_at) VALUES('admin', 'admin', ?);
			INSERT INTO projects(name) VALUES('default');
			INSERT INTO members SELECT p.id, u.id FROM projects p, users u`, millis(time.Now()))
		return err
	})
}

func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errNotFound
	}
	return nil
}

func missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	return err
}

func (s *Store) newJoinSecret(by actor, userID int64, expires time.Time) ([]byte, error) {
	secret := make([]byte, 16)
	rand.Read(secret)
	return secret, s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO join_tokens(hash, user_id, expires_at) VALUES(?, ?, ?)`, hash(secret), userID, millis(expires)); err != nil {
			return err
		}
		return audit(tx, by, "join-token.create", "", "")
	})
}

var errNameTaken = errors.New("another node already has this name")

// enroll uses up a join token and creates the node in one step.
func (s *Store) enroll(address string, secret []byte, id, name string) error {
	now := millis(time.Now())
	return s.tx(func(tx *sql.Tx) error {
		if err := oneRow(tx.Exec(`UPDATE join_tokens SET used_at = ? WHERE hash = ? AND used_at IS NULL AND expires_at > ?`,
			now, hash(secret), now)); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM nodes WHERE name = ? AND removed_at IS NULL`, name).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return errNameTaken
		}
		if _, err := tx.Exec(`INSERT INTO nodes(id, name, created_at) VALUES(?, ?, ?)`, id, name, now); err != nil {
			return err
		}
		return audit(tx, actor{address: address}, "node.join", name, "node ID %s", id)
	})
}

// node is a stored node. Its State is only "draining" or empty; the rest
// depends on its connection.
func (s *Store) nodes() ([]api.Node, error) {
	rows, err := s.db.Query(`SELECT id, name, info, last_seen_at, CASE WHEN drained_at IS NULL THEN '' ELSE 'draining' END,
		(SELECT count(*) FROM workspaces w WHERE w.node_id = nodes.id AND w.filled AND w.deleted_at IS NULL)
		FROM nodes WHERE removed_at IS NULL ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.Node{}
	for rows.Next() {
		var n api.Node
		var info string
		var seen sql.NullInt64
		if err := rows.Scan(&n.ID, &n.Name, &info, &seen, &n.State, &n.Workspaces); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(info), &n.Info); err != nil {
			return nil, err
		}
		n.LastSeenAt = fromMillis(seen)
		out = append(out, n)
	}
	return out, rows.Err()
}

// nodeRef finds a node by its ID or name.
func (s *Store) nodeRef(ref string) (id, name string, err error) {
	err = s.db.QueryRow(`SELECT id, name FROM nodes WHERE (id = ? OR name = ?) AND removed_at IS NULL ORDER BY id = ? DESC LIMIT 1`,
		ref, ref, ref).Scan(&id, &name)
	return id, name, missing(err)
}

// drain keeps new work off a node, or lets it back on.
func (s *Store) drain(by actor, id, name string, on bool) error {
	var at any
	action := "node.resume"
	if on {
		at, action = millis(time.Now()), "node.drain"
	}
	return s.tx(func(tx *sql.Tx) error {
		err := oneRow(tx.Exec(`UPDATE nodes SET drained_at = ? WHERE id = ? AND removed_at IS NULL AND (drained_at IS NULL) = ?`, at, id, on))
		if errors.Is(err, errNotFound) {
			return nil // It is so already.
		} else if err != nil {
			return err
		}
		return audit(tx, by, action, name, "")
	})
}

func (s *Store) nodeExists(id string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM nodes WHERE id = ? AND removed_at IS NULL`, id).Scan(&n)
	return n == 1, err
}

func (s *Store) nodeSeen(id string, info api.NodeInfo) error {
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE nodes SET last_seen_at = ?, info = ? WHERE id = ?`, millis(time.Now()), string(data), id)
	return err
}

// errNodeBusy keeps a node from being removed by mistake.
type errNodeBusy struct{ runs, workspaces int }

func (e *errNodeBusy) Error() string {
	return fmt.Sprintf("the node still has unfinished runs (%d) or workspaces (%d), which would be given up", e.runs, e.workspaces)
}

// removeNode retires a node. With force, its unfinished runs are started
// elsewhere if they allow that, and marked failed otherwise. Workspaces that
// live there are gone for the pool.
func (s *Store) removeNode(by actor, id, name string, force bool) error {
	now := millis(time.Now())
	return s.tx(func(tx *sql.Tx) error {
		var n, files int
		if err := tx.QueryRow(`SELECT (SELECT count(*) FROM runs WHERE node_id = ? AND `+placed+`),
			(SELECT count(*) FROM workspaces WHERE node_id = ? AND filled AND deleted_at IS NULL)`, id, id).Scan(&n, &files); err != nil {
			return err
		}
		if (n > 0 || files > 0) && !force {
			return &errNodeBusy{n, files}
		}
		if err := oneRow(tx.Exec(`UPDATE nodes SET removed_at = ? WHERE id = ? AND removed_at IS NULL`, now, id)); err != nil {
			return err
		}
		if err := audit(tx, by, "node.remove", name, "with %d unfinished runs and %d workspaces", n, files); err != nil {
			return err
		}
		if err := giveUpTeamApps(tx, id, name, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE workspaces SET deleted_at = ? WHERE node_id = ? AND filled AND deleted_at IS NULL`, now, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE workspaces SET node_id = NULL WHERE node_id = ?`, id); err != nil {
			return err
		}
		if _, err := requeue(tx, `node_id = ?`, "node "+name+" was removed", id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE runs SET state = 'failed', reason = 'its node was removed', finished_at = ?
			WHERE node_id = ? AND `+placed, now, id); err != nil {
			return err
		}
		// Nothing more can arrive from this node.
		_, err := tx.Exec(`UPDATE runs SET logs_done = 1, outputs_done = 1 WHERE node_id = ? AND state <> 'queued'`, id)
		return err
	})
}

// maxLosses stops a run that takes its nodes down from working through the
// whole pool. An app of a team is to go on in any case.
const maxLosses = 3

// requeue puts runs that lost their node back in the queue, if they said that
// running twice is safe. They keep their node and attempt, so that the old
// copy can be taken back if it returns before a new one starts.
func requeue(tx *sql.Tx, where, why string, args ...any) (n int64, err error) {
	return requeueAs(tx, `(team_app IS NOT NULL OR losses + 1 < `+fmt.Sprint(maxLosses)+`)`, `reason = '', losses = losses + 1`, where, why, args...)
}

func requeueAs(tx *sql.Tx, allowed, set, where, why string, args ...any) (n int64, err error) {
	where += ` AND ` + placed + ` AND stop_requested = 0 AND ` + allowed + `
		AND json_extract(spec, '$.on_node_loss') = 'rerun'`
	if _, err := tx.Exec(`INSERT INTO audit(at, user, action, target, detail, address)
		SELECT ?, '', 'run.requeue', id, ?, '' FROM runs WHERE `+where, append([]any{millis(time.Now()), why}, args...)...); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`UPDATE runs SET state = 'queued', `+set+`, exit_code = NULL,
		assigned_at = NULL, started_at = NULL, ready_at = NULL, finished_at = NULL WHERE `+where, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// requeueNode gives up waiting for a node that has been away too long. It says
// how many runs that moved.
func (s *Store) requeueNode(id, why string) (n int64, err error) {
	err = s.tx(func(tx *sql.Tx) error { n, err = requeue(tx, `node_id = ?`, why, id); return err })
	return n, err
}

// requeueRun does the same for one attempt that its node reports as lost.
func (s *Store) requeueRun(id string, attempt int, why string) (n int64, err error) {
	err = s.tx(func(tx *sql.Tx) error { n, err = requeue(tx, `id = ? AND attempt = ?`, why, id, attempt); return err })
	return n, err
}

// requeueTakenBack does so when the machine's owner wanted it back. That says
// nothing about the run, so it can happen any number of times, such as at the
// end of every night.
func (s *Store) requeueTakenBack(id string, attempt int) (n int64, err error) {
	err = s.tx(func(tx *sql.Tx) error {
		n, err = requeueAs(tx, `1`, `reason = '`+takenBack+`'`, `id = ? AND attempt = ?`, takenBack, id, attempt)
		return err
	})
	return n, err
}

const takenBack = "the owner of its machine took that back"

// takeBack returns a requeued run to the node that turned out to still have
// it, unless it has been started elsewhere in the meantime.
func (s *Store) takeBack(r run) error {
	return s.tx(func(tx *sql.Tx) error {
		err := oneRow(tx.Exec(`UPDATE runs SET state = 'assigned', assigned_at = ? WHERE id = ? AND state = 'queued' AND attempt = ? AND node_id = ?`,
			millis(time.Now()), r.ID, r.Attempt, r.nodeID))
		if errors.Is(err, errNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		return audit(tx, actor{}, "run.take-back", r.ID, "node %s returned with it", r.Node)
	})
}

// decline puts a run back in the queue after its node refused it.
func (s *Store) decline(id string, attempt int) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE runs SET state = 'queued', assigned_at = NULL WHERE id = ? AND attempt = ? AND state = 'assigned'`, id, attempt); err != nil {
			return err
		}
		return unplace(tx, id)
	})
}

// unplace lets a run's workspace go to another node if nothing has been put
// into it yet and no other run is about to.
func unplace(tx *sql.Tx, runID string) error {
	_, err := tx.Exec(`UPDATE workspaces SET node_id = NULL WHERE id = (SELECT workspace_id FROM runs WHERE id = ?) AND NOT filled
		AND NOT EXISTS (SELECT 1 FROM runs WHERE workspace_id = workspaces.id AND `+placed+`)`, runID)
	return err
}

// run is a stored run with the fields users do not see.
type run struct {
	api.Run
	seq           int64
	nodeID        string
	losses        int
	stopRequested bool
	stopReason    string
	logsDone      bool
	outputsDone   bool
	readyAt       *time.Time
	savedAt       *time.Time // When the last of its log and outputs arrived. Older runs may lack it.
	outputsGone   *time.Time // When its outputs were deleted.
	port          int        // The app's own port on the server, once it has one.
	stranger      bool       // It is not in the database. See session.stranger.
	team          string     // The app of a team that it belongs to, or empty.
	startAfter    *time.Time // When that may start again after it ended.

	workspaceID   string // Set if it has one that lives on one node.
	workspaceNode string
	identity      *api.Identity
}

// mayMove reports whether requeueTakenBack would accept this run.
func (r *run) mayMove() bool { return r.Spec.OnNodeLoss == api.Rerun && !r.stopRequested }

// mayRerun reports whether requeue would accept this run.
func (r *run) mayRerun() bool {
	return r.mayMove() && (r.team != "" || r.losses+1 < maxLosses)
}

const runQuery = `SELECT r.seq, r.id, p.name, u.name, r.spec, r.state, r.reason, r.stop_requested, r.logs_done,
	r.attempt, r.losses, r.outputs, r.outputs_done,
	coalesce(r.node_id, ''), coalesce(n.name, ''), r.exit_code, r.created_at, r.assigned_at, r.started_at, r.finished_at,
	r.ready_at, coalesce(r.locked_by, ''), r.stop_reason, coalesce(r.app_port, 0), coalesce(w.id, ''), coalesce(w.node_id, ''), u.identity,
	r.gpus, r.gpu_use, r.saved_at, r.log_deleted_at, r.outputs_deleted_at, r.assistant, up.files, up.size,
	coalesce(r.team_app, ''), (SELECT start_after FROM team_apps WHERE run_id = r.id)
	FROM runs r JOIN projects p ON p.id = r.project_id JOIN users u ON u.id = r.user_id LEFT JOIN nodes n ON n.id = r.node_id
	LEFT JOIN workspaces w ON w.id = r.workspace_id LEFT JOIN uploads up ON up.run_id = r.id `

func (s *Store) runs(where string, args ...any) ([]run, error) {
	rows, err := s.db.Query(runQuery+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []run{}
	for rows.Next() {
		var r run
		var spec string
		var outputs, identity, gpus, gpuUse sql.NullString
		var code, created, assigned, started, finished, ready, saved, logGone, outputsGone, sentFiles, sentSize, after sql.NullInt64
		if err := rows.Scan(&r.seq, &r.ID, &r.Project, &r.User, &spec, &r.State, &r.Reason, &r.stopRequested, &r.logsDone,
			&r.Attempt, &r.losses, &outputs, &r.outputsDone,
			&r.nodeID, &r.Node, &code, &created, &assigned, &started, &finished,
			&ready, &r.LockedBy, &r.stopReason, &r.port, &r.workspaceID, &r.workspaceNode, &identity,
			&gpus, &gpuUse, &saved, &logGone, &outputsGone, &r.Assistant, &sentFiles, &sentSize,
			&r.team, &after); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(spec), &r.Spec); err != nil {
			return nil, err
		}
		for _, x := range []struct {
			from sql.NullString
			to   any
		}{{identity, &r.identity}, {outputs, &r.Outputs}, {gpus, &r.GPUs}, {gpuUse, &r.GPUUse}} {
			if x.from.Valid {
				if err := json.Unmarshal([]byte(x.from.String), x.to); err != nil {
					return nil, err
				}
			}
		}
		if sentFiles.Valid {
			r.Sent = &api.Sent{Files: int(sentFiles.Int64), Size: api.Bytes(sentSize.Int64)}
		}
		r.TeamApp, r.startAfter = r.team, fromMillis(after)
		if code.Valid {
			c := int(code.Int64)
			r.ExitCode = &c
		}
		r.CreatedAt = *fromMillis(created)
		r.AssignedAt, r.StartedAt, r.FinishedAt, r.readyAt = fromMillis(assigned), fromMillis(started), fromMillis(finished), fromMillis(ready)
		r.savedAt, r.LogDeletedAt, r.outputsGone = fromMillis(saved), fromMillis(logGone), fromMillis(outputsGone)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) run(id string) (run, error) {
	rs, err := s.runs(`WHERE r.id = ?`, id)
	if err != nil {
		return run{}, err
	}
	if len(rs) == 0 {
		return run{}, errNotFound
	}
	return rs[0], nil
}

var errQueueFull = fmt.Errorf("the project already has %d runs waiting; let some finish first", maxQueued)

const maxQueued = 1000

// submit queues a run. Repeating a request with the same key returns the run
// the first one made.
func (s *Store) submit(by actor, userID int64, project, key, workspaceID, assistant string, spec api.RunSpec) (id string, created bool, err error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return "", false, err
	}
	var requestKey, workspace any
	if key != "" {
		requestKey = key
	}
	if workspaceID != "" {
		workspace = workspaceID
	}
	err = s.tx(func(tx *sql.Tx) error {
		if key != "" {
			err := tx.QueryRow(`SELECT id FROM runs WHERE user_id = ? AND request_key = ?`, userID, key).Scan(&id)
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		var waiting int
		if err := tx.QueryRow(`SELECT count(*) FROM runs r JOIN projects p ON p.id = r.project_id
			WHERE p.name = ? AND r.state = 'queued'`, project).Scan(&waiting); err != nil {
			return err
		} else if waiting >= maxQueued {
			return errQueueFull
		}
		if workspaceID != "" { // It may have been deleted a moment ago.
			if err := oneRow(tx.Exec(`UPDATE workspaces SET used_at = ? WHERE id = ? AND deleted_at IS NULL`, millis(time.Now()), workspaceID)); err != nil {
				return err
			}
		}
		id, created = newID(), true
		if err := oneRow(tx.Exec(`INSERT INTO runs(id, project_id, user_id, request_key, spec, state, created_at, workspace_id, assistant)
			SELECT ?, id, ?, ?, ?, 'queued', ?, ?, ? FROM projects WHERE name = ?`,
			id, userID, requestKey, string(data), millis(time.Now()), workspace, assistant, project)); err != nil {
			return err
		}
		if spec.Upload != "" {
			if err := oneRow(tx.Exec(`UPDATE uploads SET run_id = ? WHERE id = ? AND user_id = ? AND run_id IS NULL AND files > 0`, id, spec.Upload, userID)); errors.Is(err, errNotFound) {
				return errNoUpload
			} else if err != nil {
				return err
			}
		}
		what := spec.Image
		if spec.App != nil {
			what = fmt.Sprintf("%s version %d", spec.App.Template, spec.App.Version)
		}
		if what += " in project " + project; spec.Upload != "" {
			what += ", with files that were sent"
		}
		if assistant != "" {
			what += ", through the assistant " + assistant
		}
		return audit(tx, by, "run.submit", id, "%s", what)
	})
	return id, created, err
}

// assign gives a run to a node, with those of its GPUs. A workspace that is new
// comes to live there. The node may have been removed since it was chosen, and
// then the run stays in the queue.
func (s *Store) assign(id, nodeID string, gpus []api.GPU) error {
	devices, err := maybeJSON(len(gpus) > 0, gpus)
	if err != nil {
		return err
	}
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE workspaces SET node_id = ? WHERE node_id IS NULL AND id = (SELECT workspace_id FROM runs WHERE id = ? AND state = 'queued')`, nodeID, id); err != nil {
			return err
		}
		return oneRow(tx.Exec(`UPDATE runs SET state = 'assigned', reason = '', node_id = ?, assigned_at = ?, attempt = attempt + 1, logs_done = 0, gpus = ?, gpu_use = NULL
			WHERE id = ? AND state = 'queued' AND (workspace_id IS NULL OR ? = (SELECT node_id FROM workspaces w WHERE w.id = workspace_id))
				AND EXISTS (SELECT 1 FROM nodes WHERE id = ? AND removed_at IS NULL)`,
			nodeID, millis(time.Now()), devices, id, nodeID, nodeID))
	})
}

// maybeJSON is v for a column that is empty if there is nothing to say.
func maybeJSON(ok bool, v any) (any, error) {
	if !ok {
		return nil, nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

var errLocked = errors.New("this run is locked so that it is not stopped by mistake; unlock it first")

// requestStop records the wish to stop, and why if it was not a person's. A
// run still in the queue ends at once.
func (s *Store) requestStop(by actor, id, why string) error {
	return s.tx(func(tx *sql.Tx) error {
		var locked bool
		if err := missing(tx.QueryRow(`SELECT locked_by IS NOT NULL AND `+active+` FROM runs WHERE id = ?`, id).Scan(&locked)); err != nil {
			return err
		} else if locked {
			return errLocked
		}
		return stopRun(tx, by, id, why)
	})
}

// stopRun does that as part of something larger.
func stopRun(tx *sql.Tx, by actor, id, why string) error {
	err := oneRow(tx.Exec(`UPDATE runs SET stop_requested = 1, stop_reason = ? WHERE id = ? AND stop_requested = 0 AND `+active, why, id))
	if errors.Is(err, errNotFound) {
		return nil // It has ended, or was asked before.
	} else if err != nil {
		return err
	}
	if err := audit(tx, by, "run.stop", id, "%s", why); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE runs SET state = 'cancelled', reason = '', logs_done = 1, outputs_done = 1, finished_at = ?
			WHERE id = ? AND state = 'queued'`, millis(time.Now()), id)
	return err
}

// report stores what a node says about one of its runs. A final state is
// never changed again.
func (s *Store) report(nodeID, id string, attempt int, st api.RunStatus) error {
	var code any
	if st.ExitCode != nil {
		code = *st.ExitCode
	}
	use, err := maybeJSON(st.GPU != nil, st.GPU)
	if err != nil {
		return err
	}
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE runs SET state = ?, reason = ?, exit_code = ?, started_at = ?, ready_at = ?, finished_at = ?, gpu_use = ?
			WHERE id = ? AND node_id = ? AND attempt = ? AND `+placed,
			st.State, st.Reason, code, toMillis(st.StartedAt), toMillis(st.ReadyAt), toMillis(st.FinishedAt), use, id, nodeID, attempt); err != nil {
			return err
		}
		if st.StartedAt == nil {
			if st.State.Final() {
				return unplace(tx, id)
			}
			return nil
		}
		_, err := tx.Exec(`UPDATE workspaces SET filled = 1 WHERE NOT filled AND node_id = ? AND id = (SELECT workspace_id FROM runs WHERE id = ?)`, nodeID, id)
		return err
	})
}

// lock keeps a run from being stopped until it is unlocked.
func (s *Store) lock(by actor, id string, on bool) error {
	who, action := any(by.name), "run.lock"
	if !on {
		who, action = nil, "run.unlock"
	}
	return s.tx(func(tx *sql.Tx) error {
		err := oneRow(tx.Exec(`UPDATE runs SET locked_by = ? WHERE id = ? AND (locked_by IS NULL) = ? AND `+active, who, id, on))
		if errors.Is(err, errNotFound) {
			return nil // It is so already, or has ended.
		} else if err != nil {
			return err
		}
		return audit(tx, by, action, id, "")
	})
}

// outputsDone records that a run's outputs are complete. Nil means none.
func (s *Store) outputsDone(id string, o *api.Outputs) error {
	var data any
	if o != nil {
		b, err := json.Marshal(o)
		if err != nil {
			return err
		}
		data = string(b)
	}
	_, err := s.db.Exec(`UPDATE runs SET outputs_done = 1, outputs = ?, saved_at = ? WHERE id = ?`, data, millis(time.Now()), id)
	return err
}

func (s *Store) logsDone(id string, attempt int) error {
	_, err := s.db.Exec(`UPDATE runs SET logs_done = 1, saved_at = ? WHERE id = ? AND attempt = ?`, millis(time.Now()), id, attempt)
	return err
}
