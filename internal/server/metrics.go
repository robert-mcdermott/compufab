package server

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"compufab/internal/api"
	"compufab/internal/pki"
)

// This file answers GET /metrics, for a monitoring system such as Prometheus.
// It shows only what everybody in the pool may see, so no names of people,
// projects or runs. What it counts begins at zero whenever the server starts,
// which such systems expect.

// waits are the upper ends of the ranges, in seconds, that times are sorted into.
var waits = []float64{1, 2, 5, 10, 30, 60, 120, 300, 600, 1800, 3600, 4 * 3600, 24 * 3600}

type histogram struct {
	counts [14]int // One more than waits, for what takes longer than all of them.
	sum    float64
}

func (h *histogram) add(d time.Duration) {
	s := max(0, d.Seconds())
	at, _ := slices.BinarySearch(waits, s)
	h.counts[at]++
	h.sum += s
}

var kinds = [2]string{"app", "job"}

func kindOf(x run) string {
	if x.Spec.App != nil {
		return "app"
	}
	return "job"
}

// tally counts what happens to runs.
type tally struct {
	mu       sync.Mutex
	queued   map[string]*histogram // By kind.
	starting map[string]*histogram
	ended    map[[2]string]int // By kind and state.
	causes   map[string]int
	requeued int64
}

func newTally() *tally {
	t := &tally{queued: map[string]*histogram{}, starting: map[string]*histogram{}, ended: map[[2]string]int{}, causes: map[string]int{}}
	for _, k := range kinds {
		t.queued[k], t.starting[k] = &histogram{}, &histogram{}
	}
	return t
}

// placed notes that a run got its machine. Only the first time counts, since a
// run that lost its machine has waited twice.
func (t *tally) placed(x run, now time.Time) {
	if x.Attempt > 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.queued[kindOf(x)].add(now.Sub(x.CreatedAt))
}

// changed notes what is new in what a machine says about a run.
func (t *tally) changed(x run, st api.RunStatus, now time.Time) {
	before, after := x.StartedAt, st.StartedAt
	if x.Spec.App != nil { // People wait until it answers.
		before, after = x.readyAt, st.ReadyAt
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if before == nil && after != nil && x.AssignedAt != nil {
		// The machine's clock may be wrong.
		t.starting[kindOf(x)].add(min(after.Sub(*x.AssignedAt), now.Sub(*x.AssignedAt)))
	}
	if st.State.Final() && !x.State.Final() {
		t.end(x, st.State, st.Cause)
	}
}

// end needs the lock.
func (t *tally) end(x run, how api.State, cause api.Cause) {
	t.ended[[2]string{kindOf(x), string(how)}]++
	if how == api.Failed {
		if !slices.Contains(api.Causes, cause) { // From an older agent, perhaps.
			cause = api.CauseOther
		}
		t.causes[string(cause)]++
	}
}

func (t *tally) finished(x run, how api.State, cause api.Cause) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.end(x, how, cause)
}

func (t *tally) again(n int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.requeued += n
}

// page is a text in the format that Prometheus reads.
type page struct{ bytes.Buffer }

var (
	inHelp  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	inLabel = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
)

func (p *page) head(name, kind, help string) {
	fmt.Fprintf(p, "# HELP %s %s\n# TYPE %s %s\n", name, inHelp.Replace(help), name, kind)
}

// row writes a number. The labels are pairs of a name and a value.
func (p *page) row(name string, value float64, labels ...string) {
	p.WriteString(name)
	for i := 0; i < len(labels); i += 2 {
		p.WriteString(map[bool]string{true: "{", false: ","}[i == 0])
		fmt.Fprintf(p, `%s="%s"`, labels[i], inLabel.Replace(labels[i+1]))
	}
	if len(labels) > 0 {
		p.WriteString("}")
	}
	fmt.Fprintf(p, " %s\n", strconv.FormatFloat(value, 'f', -1, 64))
}

func (p *page) histograms(name, help string, by map[string]*histogram) {
	p.head(name, "histogram", help)
	for _, k := range kinds {
		h, sum := by[k], 0
		for i, n := range h.counts {
			sum += n
			le := "+Inf"
			if i < len(waits) {
				le = fmt.Sprint(waits[i])
			}
			p.row(name+"_bucket", float64(sum), "kind", k, "le", le)
		}
		p.row(name+"_sum", h.sum, "kind", k)
		p.row(name+"_count", float64(sum), "kind", k)
	}
}

func (s *Server) metrics(now time.Time) ([]byte, error) {
	nodes, held, err := s.survey()
	if err != nil {
		return nil, err
	}
	active, oldest, err := s.store.activeRuns()
	if err != nil {
		return nil, err
	}
	p := &page{}
	p.head("cfab_build_info", "gauge", "The release of the server. The value is always 1.")
	p.row("cfab_build_info", 1, "version", s.Version)
	p.head("cfab_start_time_seconds", "gauge", "When the server started, in seconds since 1970.")
	p.row("cfab_start_time_seconds", float64(s.began.Unix()))

	p.head("cfab_machines", "gauge", "Machines by state.")
	states := map[api.NodeState]int{}
	for _, n := range nodes {
		states[n.State]++
	}
	for _, st := range []api.NodeState{api.NodeReady, api.NodeDraining, api.NodePaused, api.NodeProblem, api.NodeOffline} {
		p.row("cfab_machines", float64(states[st]), "state", string(st))
	}
	p.head("cfab_machine_ready", "gauge", "Whether a machine takes new work.")
	for _, n := range nodes {
		ready := 0.0
		if n.State == api.NodeReady {
			ready = 1
		}
		p.row("cfab_machine_ready", ready, "machine", n.Name)
	}
	loads := s.loadsOf(nodes, held)
	for _, m := range []struct {
		name, what string
		of         func(api.Share) float64
	}{
		{"cpus", "CPUs", func(x api.Share) float64 { return x.CPUs }},
		{"memory_bytes", "Memory", func(x api.Share) float64 { return float64(x.Memory) }},
		{"gpus", "GPUs", func(x api.Share) float64 { return x.GPUs }},
	} {
		for _, k := range []struct {
			name, what string
			of         func(api.Load) api.Share
		}{
			{"offered", "that a ready machine offers to the pool.", func(l api.Load) api.Share { return l.Offered }},
			{"reserved", "reserved for the runs on a ready machine.", func(l api.Load) api.Share { return l.Reserved }},
			{"used", "that the runs on a ready machine really use, up to what is reserved for them.", func(l api.Load) api.Share { return l.Used }},
		} {
			name := "cfab_machine_" + k.name + "_" + m.name
			p.head(name, "gauge", m.what+" "+k.what)
			for _, n := range nodes {
				if l, ok := loads[n.ID]; ok {
					p.row(name, m.of(k.of(l)), "machine", n.Name)
				}
			}
		}
	}

	p.head("cfab_runs", "gauge", "Jobs and apps that have not ended, by state.")
	for _, k := range kinds {
		for _, st := range []api.State{api.Queued, api.Preparing, api.Running} {
			p.row("cfab_runs", float64(active[[2]string{k, string(st)}]), "kind", k, "state", string(st))
		}
	}
	p.head("cfab_queue_oldest_seconds", "gauge", "How long the oldest run in the queue has been there, or 0 if the queue is empty.")
	waited := 0.0
	if oldest != nil {
		waited = max(0, now.Sub(*oldest).Seconds())
	}
	p.row("cfab_queue_oldest_seconds", waited)

	t := s.tally
	t.mu.Lock()
	defer t.mu.Unlock()
	p.histograms("cfab_run_queue_seconds", "How long runs waited in the queue before they got a machine.", t.queued)
	p.histograms("cfab_run_startup_seconds", "How long it took from there until a job started, or an app answered.", t.starting)
	p.head("cfab_runs_ended_total", "counter", "Runs that ended, by how.")
	for _, k := range kinds {
		for _, st := range []api.State{api.Succeeded, api.Failed, api.Cancelled} {
			p.row("cfab_runs_ended_total", float64(t.ended[[2]string{k, string(st)}]), "kind", k, "state", string(st))
		}
	}
	p.head("cfab_run_failures_total", "counter", "Runs that failed, by cause.")
	for _, c := range api.Causes {
		p.row("cfab_run_failures_total", float64(t.causes[string(c)]), "cause", string(c))
	}
	p.head("cfab_runs_requeued_total", "counter", "Runs that went back to the queue because their machine was lost.")
	p.row("cfab_runs_requeued_total", float64(t.requeued))
	return p.Bytes(), nil
}

// serveMetrics is for whoever has the token for that, and for everybody with
// an account.
func (s *Server) serveMetrics(w http.ResponseWriter, r *http.Request) error {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if ok, err := s.store.isMetricsToken(token); err != nil {
		return err
	} else if !ok {
		if _, err := s.identify(r); err != nil {
			return err
		}
	}
	b, err := s.metrics(time.Now())
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, err = w.Write(b)
	return err
}

func (s *Server) newMetricsToken(w http.ResponseWriter, r *http.Request, u user) error {
	token, err := s.store.newMetricsToken(u.actor())
	if err != nil {
		return err
	}
	return send(w, 201, api.MetricsToken{Token: token, CA: string(s.ca.PEM()), ServerName: pki.ServerName})
}

// newMetricsToken makes the token that can only read metrics. There is one, and
// it does not expire, because monitoring that stops by itself helps nobody.
func (s *Store) newMetricsToken(by actor) (string, error) {
	token := secret("cfab_metrics_")
	return token, s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO settings VALUES('metrics_token', ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`,
			hex.EncodeToString(hash([]byte(token)))); err != nil {
			return err
		}
		return audit(tx, by, "metrics.token", "", "")
	})
}

func (s *Store) isMetricsToken(token string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(`SELECT value = ? FROM settings WHERE name = 'metrics_token'`, hex.EncodeToString(hash([]byte(token)))).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return ok, err
}

// activeRuns counts the runs that have not ended, by kind and state, and tells
// since when the oldest is in the queue.
func (s *Store) activeRuns() (map[[2]string]int, *time.Time, error) {
	rows, err := s.db.Query(`SELECT CASE WHEN json_extract(spec, '$.app') IS NULL THEN 'job' ELSE 'app' END,
		CASE state WHEN 'assigned' THEN 'preparing' ELSE state END, count(*), min(created_at) FROM runs WHERE ` + active + ` GROUP BY 1, 2`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := map[[2]string]int{}
	var oldest *time.Time
	for rows.Next() {
		var key [2]string
		var n int
		var since sql.NullInt64
		if err := rows.Scan(&key[0], &key[1], &n, &since); err != nil {
			return nil, nil, err
		}
		out[key] = n
		if at := fromMillis(since); key[1] == string(api.Queued) && (oldest == nil || at.Before(*oldest)) {
			oldest = at
		}
	}
	return out, oldest, rows.Err()
}
