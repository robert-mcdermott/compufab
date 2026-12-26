package server

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/oidc"
)

// This file stores people, the ways they prove who they are, and projects.

const (
	tokenLifetime   = 90 * 24 * time.Hour
	sessionLifetime = 7 * 24 * time.Hour
	inviteLifetime  = 3 * 24 * time.Hour
	portalLifetime  = 5 * time.Minute
)

type user struct {
	api.User
	id       int64
	address  string // Where this request came from.
	session  []byte // The hash of the browser session in use, if any.
	mayReset bool   // The session may set a password without knowing the old one.
}

func (u user) actor() actor { return actor{u.Name, u.address} }

func secret(prefix string) string { return prefix + rand.Text() + rand.Text() }

func (s *Store) userByToken(token string) (user, error) {
	var u user
	h, now := hash([]byte(token)), time.Now()
	var used sql.NullInt64
	err := s.db.QueryRow(`SELECT u.id, u.name, u.role, u.password IS NOT NULL, t.last_used_at FROM api_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.hash = ? AND t.expires_at > ? AND u.disabled_at IS NULL`, h, millis(now)).Scan(&u.id, &u.Name, &u.Role, &u.Password, &used)
	if err == nil && millis(now)-used.Int64 > 60_000 {
		_, err = s.db.Exec(`UPDATE api_tokens SET last_used_at = ? WHERE hash = ?`, millis(now), h)
	}
	return u, missing(err)
}

func (s *Store) userBySession(token string) (user, error) {
	u := user{session: hash([]byte(token))}
	err := s.db.QueryRow(`SELECT u.id, u.name, u.role, u.password IS NOT NULL, s.may_reset FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.hash = ? AND s.expires_at > ? AND u.disabled_at IS NULL`, u.session, millis(time.Now())).
		Scan(&u.id, &u.Name, &u.Role, &u.Password, &u.mayReset)
	return u, missing(err)
}

// newToken makes an API token. Only its hash is kept.
func (s *Store) newToken(by actor, name string) (api.Token, error) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	t := api.Token{Name: name, Token: secret("cfab_"), CreatedAt: now, ExpiresAt: now.Add(tokenLifetime)}
	h := hash([]byte(t.Token))
	t.ID = hex.EncodeToString(h[:6])
	return t, s.tx(func(tx *sql.Tx) error {
		if err := oneRow(tx.Exec(`INSERT INTO api_tokens(hash, user_id, name, created_at, expires_at)
			SELECT ?, id, ?, ?, ? FROM users WHERE name = ?`, h, name, millis(now), millis(t.ExpiresAt), by.name)); err != nil {
			return err
		}
		return audit(tx, by, "token.create", t.ID, "%s", name)
	})
}

func (s *Store) tokens(userID int64) ([]api.Token, error) {
	rows, err := s.db.Query(`SELECT hash, name, created_at, expires_at, last_used_at FROM api_tokens
		WHERE user_id = ? AND expires_at > ? ORDER BY created_at DESC`, userID, millis(time.Now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.Token{}
	for rows.Next() {
		var t api.Token
		var h []byte
		var created, expires, used sql.NullInt64
		if err := rows.Scan(&h, &t.Name, &created, &expires, &used); err != nil {
			return nil, err
		}
		t.ID, t.CreatedAt, t.ExpiresAt, t.LastUsed = hex.EncodeToString(h[:6]), *fromMillis(created), *fromMillis(expires), fromMillis(used)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) revokeToken(by actor, userID int64, id string) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := oneRow(tx.Exec(`DELETE FROM api_tokens WHERE user_id = ? AND lower(hex(substr(hash, 1, 6))) = ?`, userID, id)); err != nil {
			return err
		}
		return audit(tx, by, "token.revoke", id, "")
	})
}

// newCode makes a code that signs its holder in once as name. It replaces any
// earlier one of the same kind.
func (s *Store) newCode(by actor, name string, mayReset bool, life time.Duration) (api.SignInCode, error) {
	c := api.SignInCode{User: name, Code: secret(""), ExpiresAt: time.Now().Add(life).UTC()}
	return c, s.tx(func(tx *sql.Tx) error {
		var id int64
		if err := missing(tx.QueryRow(`SELECT id FROM users WHERE name = ? AND disabled_at IS NULL`, name).Scan(&id)); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sign_in_codes WHERE user_id = ? AND may_reset = ? OR expires_at < ?`, id, mayReset, millis(time.Now())); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sign_in_codes(hash, user_id, may_reset, expires_at) VALUES(?, ?, ?, ?)`,
			hash([]byte(c.Code)), id, mayReset, millis(c.ExpiresAt)); err != nil {
			return err
		}
		return audit(tx, by, "sign-in-code.create", name, "")
	})
}

// useCode trades a code for the user it belongs to.
func (s *Store) useCode(code string) (name string, mayReset bool, err error) {
	err = s.tx(func(tx *sql.Tx) error {
		return missing(tx.QueryRow(`DELETE FROM sign_in_codes WHERE hash = ? AND expires_at > ?
			RETURNING (SELECT name FROM users WHERE id = user_id AND disabled_at IS NULL), may_reset`,
			hash([]byte(code)), millis(time.Now())).Scan((*nullable)(&name), &mayReset))
	})
	if err == nil && name == "" {
		err = errNotFound
	}
	return name, mayReset, err
}

// nullable reads NULL as "".
type nullable string

func (n *nullable) Scan(v any) error {
	s, _ := v.(string)
	*n = nullable(s)
	return nil
}

// newSession signs a browser in.
func (s *Store) newSession(by actor, mayReset bool, how string) (string, error) {
	token, now := secret(""), time.Now()
	return token, s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM sessions WHERE expires_at < ?`, millis(now)); err != nil {
			return err
		}
		if err := oneRow(tx.Exec(`INSERT INTO sessions(hash, user_id, may_reset, created_at, expires_at)
			SELECT ?, id, ?, ?, ? FROM users WHERE name = ? AND disabled_at IS NULL`,
			hash([]byte(token)), mayReset, millis(now), millis(now.Add(sessionLifetime)), by.name)); err != nil {
			return err
		}
		return audit(tx, by, "sign-in", "", "with %s", how)
	})
}

func (s *Store) endSession(u user) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM sessions WHERE hash = ?`, u.session); err != nil {
			return err
		}
		return audit(tx, u.actor(), "sign-out", "", "")
	})
}

// Passwords are kept as "pbkdf2-sha256$rounds$salt$key".
const passwordRounds = 600_000

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	return passwordEntry(password, salt, passwordRounds)
}

func passwordEntry(password string, salt []byte, rounds int) (string, error) {
	key, err := pbkdf2.Key(sha256.New, password, salt, rounds, 32)
	b64 := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", rounds, b64(salt), b64(key)), err
}

func passwordMatches(entry, password string) bool {
	parts, rounds := strings.Split(entry, "$"), 0
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &rounds); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	again, err := passwordEntry(password, salt, rounds)
	return err == nil && subtle.ConstantTimeCompare([]byte(entry), []byte(again)) == 1
}

// passwordEntryFor returns "" if there is no such user or no password.
func (s *Store) passwordEntryFor(name string) (string, error) {
	var entry sql.NullString
	err := s.db.QueryRow(`SELECT password FROM users WHERE name = ? AND disabled_at IS NULL`, name).Scan(&entry)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return entry.String, err
}

// setPassword also ends the user's other browser sessions.
func (s *Store) setPassword(u user, entry string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE users SET password = ? WHERE id = ?`, entry, u.id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND hash IS NOT ?`, u.id, u.session); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE sessions SET may_reset = 0 WHERE user_id = ?`, u.id); err != nil {
			return err
		}
		return audit(tx, u.actor(), "password.set", "", "")
	})
}

func (s *Store) noteFailedSignIn(by actor, detail string) error {
	return s.tx(func(tx *sql.Tx) error { return audit(tx, by, "sign-in.failed", "", "%s", detail) })
}

// connected returns whose account belongs to someone at the provider.
func (s *Store) connected(issuer string, who oidc.Person) (name string, disabled bool, err error) {
	var label string
	err = missing(s.db.QueryRow(`SELECT u.name, u.disabled_at IS NOT NULL, c.label FROM connections c JOIN users u ON u.id = c.user_id
		WHERE c.issuer = ? AND c.subject = ?`, issuer, who.Subject).Scan(&name, &disabled, &label))
	if err == nil && label != who.Label { // They have another name there now.
		_, err = s.db.Exec(`UPDATE connections SET label = ? WHERE issuer = ? AND subject = ?`, who.Label, issuer, who.Subject)
	}
	return name, disabled, err
}

// connect lets a user sign in as someone at the provider from now on. It
// replaces whom they were connected with before.
func (s *Store) connect(u user, issuer string, who oidc.Person, provider string) error {
	return s.tx(func(tx *sql.Tx) error { return connect(tx, u.actor(), u.id, issuer, who, provider) })
}

func connect(tx *sql.Tx, by actor, id int64, issuer string, who oidc.Person, provider string) error {
	if _, err := tx.Exec(`DELETE FROM connections WHERE user_id = ?`, id); err != nil {
		return err
	}
	err := oneRow(tx.Exec(`INSERT INTO connections(issuer, subject, user_id, label, created_at) VALUES(?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		issuer, who.Subject, id, who.Label, millis(time.Now())))
	if errors.Is(err, errNotFound) {
		return errTaken
	} else if err != nil {
		return err
	}
	return audit(tx, by, "account.connect", by.name, "with %s at %s", who.Label, provider)
}

func (s *Store) disconnect(u user) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := oneRow(tx.Exec(`DELETE FROM connections WHERE user_id = ?`, u.id)); err != nil {
			return err
		}
		return audit(tx, u.actor(), "account.disconnect", u.Name, "")
	})
}

var notPlain = regexp.MustCompile(`[^a-z0-9._-]+`)

// addConnected makes an account for someone who came through the provider. If
// their name is taken they get another, never that account.
func (s *Store) addConnected(issuer string, who oidc.Person, address, provider string) (name string, err error) {
	base, _, _ := strings.Cut(strings.ToLower(who.Label), "@")
	base = strings.Trim(notPlain.ReplaceAllString(base, "-"), "._-")
	base = strings.TrimRight(base[:min(len(base), 50)], "._-")
	if base == "" {
		base = "user"
	}
	err = s.tx(func(tx *sql.Tx) error {
		for n := 1; ; n++ {
			if name = base; n > 1 {
				name = fmt.Sprint(base, n)
			}
			var id int64
			err := tx.QueryRow(`INSERT INTO users(name, role, created_at) VALUES(?, ?, ?) ON CONFLICT DO NOTHING RETURNING id`,
				name, api.Member, millis(time.Now())).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			} else if err != nil {
				return err
			}
			by := actor{name, address}
			if err := audit(tx, by, "user.add", name, "as %s, by signing in through %s", api.Member, provider); err != nil {
				return err
			}
			return connect(tx, by, id, issuer, who, provider)
		}
	})
	return name, err
}

func (s *Store) users(where string, args ...any) ([]api.User, error) {
	rows, err := s.db.Query(`SELECT name, role, disabled_at IS NOT NULL, password IS NOT NULL, created_at,
		(SELECT json_group_array(p.name) FROM members m JOIN projects p ON p.id = m.project_id WHERE m.user_id = users.id), coalesce(identity, 'null'),
		coalesce((SELECT label FROM connections WHERE user_id = users.id AND issuer = ?), '')
		FROM users `+where, append([]any{s.issuer}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.User{}
	for rows.Next() {
		var u api.User
		var projects, identity string
		var created sql.NullInt64
		if err := rows.Scan(&u.Name, &u.Role, &u.Disabled, &u.Password, &created, &projects, &identity, &u.Connected); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(projects), &u.Projects), json.Unmarshal([]byte(identity), &u.Identity)); err != nil {
			return nil, err
		}
		u.Created = fromMillis(created)
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) user(name string) (api.User, error) {
	us, err := s.users(`WHERE name = ?`, name)
	if err != nil {
		return api.User{}, err
	}
	if len(us) == 0 {
		return api.User{}, errNotFound
	}
	return us[0], nil
}

var errTaken = errors.New("this name is taken")

func (s *Store) addUser(by actor, u api.NewUser) error {
	return s.tx(func(tx *sql.Tx) error {
		err := oneRow(tx.Exec(`INSERT INTO users(name, role, created_at) VALUES(?, ?, ?) ON CONFLICT DO NOTHING`, u.Name, u.Role, millis(time.Now())))
		if errors.Is(err, errNotFound) {
			return errTaken
		} else if err != nil {
			return err
		}
		if err := audit(tx, by, "user.add", u.Name, "as %s", u.Role); err != nil {
			return err
		}
		for _, p := range u.Projects {
			if err := member(tx, by, p, u.Name, true); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) changeUser(by actor, name string, c api.UserChange) error {
	return s.tx(func(tx *sql.Tx) error {
		if c.Role != nil {
			if err := oneRow(tx.Exec(`UPDATE users SET role = ? WHERE name = ?`, *c.Role, name)); err != nil {
				return err
			}
			if err := audit(tx, by, "user.role", name, "now %s", *c.Role); err != nil {
				return err
			}
		}
		if c.Identity != nil {
			if err := setIdentity(tx, by, name, c.Identity); err != nil {
				return err
			}
		}
		if c.Disabled == nil {
			return nil
		}
		var at any
		action := "user.enable"
		if *c.Disabled {
			at, action = millis(time.Now()), "user.disable"
			for _, q := range []string{
				`DELETE FROM sessions WHERE user_id = (SELECT id FROM users WHERE name = ?)`,
				`DELETE FROM sign_in_codes WHERE user_id = (SELECT id FROM users WHERE name = ?)`,
				`DELETE FROM api_tokens WHERE user_id = (SELECT id FROM users WHERE name = ?)`,
			} {
				if _, err := tx.Exec(q, name); err != nil {
					return err
				}
			}
		}
		if err := oneRow(tx.Exec(`UPDATE users SET disabled_at = ? WHERE name = ?`, at, name)); err != nil {
			return err
		}
		return audit(tx, by, action, name, "")
	})
}

// projects lists the projects a user is in, or all for an administrator.
func (s *Store) projects(u user) ([]api.Project, error) {
	rows, err := s.db.Query(`SELECT name, quota,
		(SELECT json_group_array(u.name) FROM members m JOIN users u ON u.id = m.user_id WHERE m.project_id = projects.id)
		FROM projects WHERE ? OR EXISTS (SELECT 1 FROM members WHERE project_id = projects.id AND user_id = ?) ORDER BY name`,
		u.Role == api.Admin, u.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.Project{}
	for rows.Next() {
		var p api.Project
		var quota, members string
		if err := rows.Scan(&p.Name, &quota, &members); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(quota), &p.Quota), json.Unmarshal([]byte(members), &p.Members)); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) addProject(by actor, p api.NewProject) error {
	return s.tx(func(tx *sql.Tx) error {
		err := oneRow(tx.Exec(`INSERT INTO projects(name) VALUES(?) ON CONFLICT DO NOTHING`, p.Name))
		if errors.Is(err, errNotFound) {
			return errTaken
		} else if err != nil {
			return err
		}
		if err := audit(tx, by, "project.add", p.Name, ""); err != nil {
			return err
		}
		return setQuota(tx, by, p.Name, p.Quota)
	})
}

func (s *Store) setQuota(by actor, name string, q api.Quota) error {
	return s.tx(func(tx *sql.Tx) error { return setQuota(tx, by, name, q) })
}

func setQuota(tx *sql.Tx, by actor, name string, q api.Quota) error {
	data, err := json.Marshal(q)
	if err != nil {
		return err
	}
	if err := oneRow(tx.Exec(`UPDATE projects SET quota = ? WHERE name = ?`, string(data), name)); err != nil {
		return err
	}
	return audit(tx, by, "project.quota", name, "%g CPUs, %s memory, %d GPUs, %d runs (0 is no limit)", q.CPUs, q.Memory.Human(), q.GPUs, q.Runs)
}

func (s *Store) setMember(by actor, project, name string, in bool) error {
	return s.tx(func(tx *sql.Tx) error { return member(tx, by, project, name, in) })
}

func member(tx *sql.Tx, by actor, project, name string, in bool) error {
	var p, u int64
	if err := missing(tx.QueryRow(`SELECT p.id, u.id FROM projects p, users u WHERE p.name = ? AND u.name = ?`, project, name).Scan(&p, &u)); err != nil {
		return err
	}
	q, action := `INSERT INTO members(project_id, user_id) VALUES(?, ?) ON CONFLICT DO NOTHING`, "project.member-add"
	if !in {
		q, action = `DELETE FROM members WHERE project_id = ? AND user_id = ?`, "project.member-remove"
	}
	err := oneRow(tx.Exec(q, p, u))
	if errors.Is(err, errNotFound) {
		return nil // It is so already.
	} else if err != nil {
		return err
	}
	return audit(tx, by, action, project, "%s", name)
}

func (s *Store) quota(project string) (api.Quota, error) {
	var q api.Quota
	var data string
	if err := missing(s.db.QueryRow(`SELECT quota FROM projects WHERE name = ?`, project).Scan(&data)); err != nil {
		return q, err
	}
	return q, json.Unmarshal([]byte(data), &q)
}

func (s *Store) quotas() (map[string]limits, error) {
	ps, err := s.projects(user{User: api.User{Role: api.Admin}})
	out := map[string]limits{}
	for _, p := range ps {
		out[p.Name] = limits{size{cpus: api.Amount{CPUs: p.Quota.CPUs}.MilliCPUs(), mem: int64(p.Quota.Memory), gpus: int64(p.Quota.GPUs)}, p.Quota.Runs}
	}
	return out, err
}

func (s *Store) isMember(project string, userID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM members m JOIN projects p ON p.id = m.project_id WHERE p.name = ? AND m.user_id = ?`,
		project, userID).Scan(&n)
	return n > 0, err
}
