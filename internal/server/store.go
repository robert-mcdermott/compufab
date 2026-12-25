package server

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
`}

const active = `state NOT IN ('succeeded','failed','cancelled')`

var errNotFound = errors.New("not found")

// Store keeps all durable state except certificates and log files.
type Store struct{ db *sql.DB }

func openStore(dir string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "cfab.db")+
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// One connection avoids lock conflicts inside the process. Every query
	// here is short and finishes before the next begins.
	db.SetMaxOpenConns(1)
	s := &Store{db}
	return s, s.migrate()
}

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("the database is from a newer CompuFab (version %d, this one knows %d)", v, len(migrations))
	}
	for ; v < len(migrations); v++ {
		if err := s.tx(func(tx *sql.Tx) error {
			_, err := tx.Exec(migrations[v] + fmt.Sprintf("PRAGMA user_version = %d;", v+1))
			return err
		}); err != nil {
			return fmt.Errorf("upgrading the database to version %d: %w", v+1, err)
		}
	}
	return nil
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

func hash(secret []byte) []byte { h := sha256.Sum256(secret); return h[:] }

const tokenLifetime = 90 * 24 * time.Hour

// Setup creates the first administrator and project.
func (s *Store) setup() error {
	return s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO users(name, role, created_at) VALUES('admin', 'admin', ?);
			INSERT INTO projects(name) VALUES('default')`, millis(time.Now()))
		return err
	})
}

// NewToken makes an API token. Only its hash is kept.
func (s *Store) newToken(user, name string) (string, error) {
	token, now := "cfab_"+rand.Text()+rand.Text(), time.Now()
	res, err := s.db.Exec(`INSERT INTO api_tokens(hash, user_id, name, created_at, expires_at)
		SELECT ?, id, ?, ?, ? FROM users WHERE name = ?`,
		hash([]byte(token)), name, millis(now), millis(now.Add(tokenLifetime)), user)
	return token, oneRow(res, err)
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

type user struct {
	id int64
	api.User
}

func (s *Store) userByToken(token string) (user, error) {
	var u user
	err := s.db.QueryRow(`SELECT u.id, u.name, u.role FROM api_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.hash = ? AND t.expires_at > ?`, hash([]byte(token)), millis(time.Now())).Scan(&u.id, &u.Name, &u.Role)
	return u, missing(err)
}

func missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	return err
}

func (s *Store) newJoinSecret(userID int64, expires time.Time) ([]byte, error) {
	secret := make([]byte, 16)
	rand.Read(secret)
	_, err := s.db.Exec(`INSERT INTO join_tokens(hash, user_id, expires_at) VALUES(?, ?, ?)`, hash(secret), userID, millis(expires))
	return secret, err
}

var errNameTaken = errors.New("another node already has this name")

// enroll uses up a join token and creates the node in one step.
func (s *Store) enroll(secret []byte, id, name string) error {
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
		_, err := tx.Exec(`INSERT INTO nodes(id, name, created_at) VALUES(?, ?, ?)`, id, name, now)
		return err
	})
}

func (s *Store) nodes() ([]api.Node, error) {
	rows, err := s.db.Query(`SELECT id, name, info, last_seen_at,
		(SELECT count(*) FROM runs WHERE node_id = nodes.id AND ` + active + `)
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
		if err := rows.Scan(&n.ID, &n.Name, &info, &seen, &n.ActiveRuns); err != nil {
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

var errNodeBusy = errors.New("the node still has unfinished runs")

// removeNode retires a node. With force its unfinished runs are marked failed.
func (s *Store) removeNode(id string, force bool) error {
	now := millis(time.Now())
	return s.tx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM runs WHERE node_id = ? AND `+active, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 && !force {
			return errNodeBusy
		}
		if err := oneRow(tx.Exec(`UPDATE nodes SET removed_at = ? WHERE id = ? AND removed_at IS NULL`, now, id)); err != nil {
			return err
		}
		// Nothing more can arrive from this node, so close its logs too.
		if _, err := tx.Exec(`UPDATE runs SET logs_done = 1 WHERE node_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE runs SET state = 'failed', reason = 'its node was removed', finished_at = ?
			WHERE node_id = ? AND `+active, now, id)
		return err
	})
}

// run is a stored run with the fields users do not see.
type run struct {
	api.Run
	nodeID        string
	stopRequested bool
	logsDone      bool
}

const runQuery = `SELECT r.id, p.name, u.name, r.spec, r.state, r.reason, r.stop_requested, r.logs_done,
	coalesce(r.node_id, ''), coalesce(n.name, ''), r.exit_code, r.created_at, r.assigned_at, r.started_at, r.finished_at
	FROM runs r JOIN projects p ON p.id = r.project_id JOIN users u ON u.id = r.user_id LEFT JOIN nodes n ON n.id = r.node_id `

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
		var code, created, assigned, started, finished sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Project, &r.User, &spec, &r.State, &r.Reason, &r.stopRequested, &r.logsDone,
			&r.nodeID, &r.Node, &code, &created, &assigned, &started, &finished); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(spec), &r.Spec); err != nil {
			return nil, err
		}
		if code.Valid {
			c := int(code.Int64)
			r.ExitCode = &c
		}
		r.CreatedAt = *fromMillis(created)
		r.AssignedAt, r.StartedAt, r.FinishedAt = fromMillis(assigned), fromMillis(started), fromMillis(finished)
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

var errNoProject = errors.New("no such project")

// submit queues a run. Repeating a request with the same key returns the run
// the first one made.
func (s *Store) submit(userID int64, project, key string, spec api.RunSpec) (id string, created bool, err error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return "", false, err
	}
	var requestKey any
	if key != "" {
		requestKey = key
	}
	err = s.tx(func(tx *sql.Tx) error {
		if key != "" {
			err := tx.QueryRow(`SELECT id FROM runs WHERE user_id = ? AND request_key = ?`, userID, key).Scan(&id)
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		id, created = newID(), true
		err := oneRow(tx.Exec(`INSERT INTO runs(id, project_id, user_id, request_key, spec, state, created_at)
			SELECT ?, id, ?, ?, ?, 'queued', ? FROM projects WHERE name = ?`,
			id, userID, requestKey, string(data), millis(time.Now()), project))
		if errors.Is(err, errNotFound) {
			return errNoProject
		}
		return err
	})
	return id, created, err
}

func (s *Store) setReason(id, reason string) error {
	_, err := s.db.Exec(`UPDATE runs SET reason = ? WHERE id = ? AND state = 'queued' AND reason <> ?`, reason, id, reason)
	return err
}

func (s *Store) assign(id, nodeID string) error {
	return oneRow(s.db.Exec(`UPDATE runs SET state = 'assigned', reason = '', node_id = ?, assigned_at = ?
		WHERE id = ? AND state = 'queued'`, nodeID, millis(time.Now()), id))
}

// requestStop records the wish to stop. A run still in the queue ends at once.
func (s *Store) requestStop(id string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE runs SET stop_requested = 1 WHERE id = ? AND `+active, id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE runs SET state = 'cancelled', reason = '', logs_done = 1, finished_at = ?
			WHERE id = ? AND state = 'queued'`, millis(time.Now()), id)
		return err
	})
}

// report stores what a node says about one of its runs. A final state is
// never changed again.
func (s *Store) report(nodeID string, st api.RunStatus) error {
	var code any
	if st.ExitCode != nil {
		code = *st.ExitCode
	}
	_, err := s.db.Exec(`UPDATE runs SET state = ?, reason = ?, exit_code = ?, started_at = ?, finished_at = ?
		WHERE id = ? AND node_id = ? AND `+active,
		st.State, st.Reason, code, toMillis(st.StartedAt), toMillis(st.FinishedAt), st.ID, nodeID)
	return err
}

func (s *Store) logsDone(id string) error {
	_, err := s.db.Exec(`UPDATE runs SET logs_done = 1 WHERE id = ?`, id)
	return err
}
