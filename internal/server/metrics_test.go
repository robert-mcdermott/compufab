package server

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"compufab/internal/api"
)

var (
	metricLine  = regexp.MustCompile(`^([a-z_]+)(\{([a-z]+="(?:[^"\\\n]|\\["\\n])*",?)+\})? ([0-9.e+-]+)$`)
	metricTypes = map[string]bool{"gauge": true, "counter": true, "histogram": true}
)

// parseMetrics reads a page as strictly as a monitoring system does.
func parseMetrics(t *testing.T, text string) map[string]float64 {
	t.Helper()
	if !strings.HasSuffix(text, "\n") {
		t.Fatal("the last line has no end")
	}
	out, kinds, helped, now := map[string]float64{}, map[string]string{}, "", ""
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if rest, ok := strings.CutPrefix(line, "# HELP "); ok {
			name, help, _ := strings.Cut(rest, " ")
			if helped = name; help == "" {
				t.Errorf("%s has no help", name)
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "# TYPE "); ok {
			name, kind, _ := strings.Cut(rest, " ")
			if now = name; helped != name || !metricTypes[kind] || kinds[name] != "" {
				t.Errorf("%q does not fit", line)
			}
			if strings.HasSuffix(name, "_total") != (kind == "counter") {
				t.Errorf("%s is a %s", name, kind)
			}
			kinds[name] = kind
			continue
		}
		m := metricLine.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("%q cannot be read", line)
		}
		base := m[1]
		if kinds[now] == "histogram" {
			for _, end := range []string{"_bucket", "_sum", "_count"} {
				base = strings.TrimSuffix(base, end)
			}
		}
		key := m[1] + m[2]
		if _, twice := out[key]; twice || base != now {
			t.Errorf("%q is there twice, or out of place", line)
		}
		v, err := strconv.ParseFloat(m[4], 64)
		if err != nil {
			t.Error(err)
		}
		out[key] = v
	}
	return out
}

func TestMetrics(t *testing.T) {
	w := newWorld(t)
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "GB10", total: "24576 MiB", used: 2048, percent: 50, procs: map[int]int{}})
	w.up()
	ask := func(token string) (int, string, http.Header) {
		req, _ := http.NewRequest("GET", "https://"+w.addr+"/metrics", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := w.hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}
	var text string
	look := func() map[string]float64 {
		status, body, header := ask(w.token)
		if kind := header.Get("Content-Type"); status != 200 || kind != "text/plain; version=0.0.4; charset=utf-8" {
			t.Fatal(status, kind, body)
		}
		text = body
		return parseMetrics(t, body)
	}
	expect := func(want map[string]float64) {
		t.Helper()
		var got map[string]float64
		last := ""
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			got, last = look(), ""
			for k, v := range want {
				if x, ok := got[k]; !ok || x != v {
					last += fmt.Sprintf("%s is %v, not %v\n", k, x, v)
				}
			}
			if last == "" {
				return
			}
		}
		t.Fatal(last)
	}

	// Everything is there from the start, so that the first of its kind is seen as a change.
	expect(map[string]float64{`cfab_machines{state="ready"}`: 1, `cfab_machines{state="offline"}`: 0, `cfab_machine_ready{machine="node-1"}`: 1,
		`cfab_machine_offered_cpus{machine="node-1"}`: 4, `cfab_machine_offered_gpus{machine="node-1"}`: 1, `cfab_machine_reserved_cpus{machine="node-1"}`: 0,
		`cfab_run_failures_total{cause="memory"}`: 0, `cfab_runs_ended_total{kind="app",state="failed"}`: 0, `cfab_queue_oldest_seconds`: 0,
		`cfab_run_queue_seconds_bucket{kind="job",le="+Inf"}`: 0, `cfab_run_startup_seconds_count{kind="app"}`: 0, `cfab_runs_requeued_total`: 0})

	spec := withGPUs(1, script("wait:go"))
	spec.Name, spec.CPUs, spec.Memory = "secret-plan", 3, 1<<30
	a := w.submit(spec)
	w.until(a.ID, api.Running)
	big := script()
	big.CPUs = 2
	b := w.submit(big) // There is no room for this one.
	expect(map[string]float64{`cfab_runs{kind="job",state="running"}`: 1, `cfab_runs{kind="job",state="queued"}`: 1, `cfab_runs{kind="app",state="running"}`: 0,
		`cfab_machine_reserved_cpus{machine="node-1"}`: 3, `cfab_machine_reserved_memory_bytes{machine="node-1"}`: 1 << 30, `cfab_machine_reserved_gpus{machine="node-1"}`: 1,
		`cfab_machine_used_gpus{machine="node-1"}`: 0.5, `cfab_run_queue_seconds_count{kind="job"}`: 1, `cfab_run_queue_seconds_bucket{kind="job",le="10"}`: 1,
		`cfab_run_startup_seconds_count{kind="job"}`: 1})
	if got := look()["cfab_queue_oldest_seconds"]; got <= 0 || got > 20 {
		t.Error("the oldest has waited", got)
	}
	for _, name := range []string{"secret-plan", "admin", "default", a.ID, "img"} {
		if strings.Contains(text, name) {
			t.Errorf("everybody can read %q there", name)
		}
	}
	w.must("POST", "/runs/"+b.ID+"/stop", nil, 202, nil)
	w.rt.release("go")
	w.until(a.ID, api.Succeeded)
	w.until(w.submit(script("exit:3")).ID, api.Failed)
	w.until(w.submit(api.RunSpec{Image: "nothing"}).ID, api.Failed)
	slow := script("wait:never")
	slow.TimeLimit = api.Duration(time.Second)
	w.until(w.submit(slow).ID, api.Failed)
	expect(map[string]float64{`cfab_runs_ended_total{kind="job",state="succeeded"}`: 1, `cfab_runs_ended_total{kind="job",state="cancelled"}`: 1,
		`cfab_runs_ended_total{kind="job",state="failed"}`: 3, `cfab_run_failures_total{cause="exit_code"}`: 1, `cfab_run_failures_total{cause="image"}`: 1, `cfab_run_failures_total{cause="time_limit"}`: 1,
		`cfab_run_failures_total{cause="other"}`: 0, `cfab_runs{kind="job",state="queued"}`: 0, `cfab_run_queue_seconds_count{kind="job"}`: 4,
		`cfab_run_startup_seconds_count{kind="job"}`: 3})

	// A machine that is removed takes its runs with it, or gives them back.
	gone, moves := w.submit(script("wait:never")), script("wait:never")
	moves.OnNodeLoss = api.Rerun
	moved := w.submit(moves)
	w.until(gone.ID, api.Running)
	w.until(moved.ID, api.Running)
	w.stopAgent()
	w.nodeState("node-1", api.NodeOffline)
	w.must("DELETE", "/nodes/node-1?force=1", nil, 204, nil)
	expect(map[string]float64{`cfab_run_failures_total{cause="machine"}`: 1, `cfab_runs_requeued_total`: 1, `cfab_runs{kind="job",state="queued"}`: 1})
	if strings.Contains(text, "node-1") {
		t.Error("the machine is still there")
	}

	// The token for monitoring reads this and nothing else, and the last one counts.
	var first, second api.MetricsToken
	w.must("POST", "/metrics/token", nil, 201, &first)
	w.must("POST", "/metrics/token", nil, 201, &second)
	admin := w.token
	for token, want := range map[string]int{"": 401, "wrong": 401, first.Token: 401, second.Token: 200} {
		if got, body, _ := ask(token); got != want {
			t.Errorf("got %d, want %d: %s", got, want, body)
		}
	}
	w.token = second.Token
	w.must("GET", "/pool", nil, 401, nil)
	w.must("POST", "/metrics/token", nil, 401, nil)
	w.token = admin
	w.become("ann", "default")
	look() // Everybody with an account may.
	w.must("POST", "/metrics/token", nil, 403, nil)

	// A monitoring system checks the certificate with what comes with the token.
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(second.CA)) {
		t.Fatal("no certificate")
	}
	strict := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: second.ServerName}, DisableKeepAlives: true}}
	req, _ := http.NewRequest("GET", "https://"+w.addr+"/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+second.Token)
	if resp, err := strict.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatal(resp, err)
	} else {
		resp.Body.Close()
	}
}

func TestTally(t *testing.T) {
	begin := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(s float64) *time.Time { x := begin.Add(time.Duration(s * float64(time.Second))); return &x }
	c := newTally()
	job := run{Run: api.Run{CreatedAt: begin, AssignedAt: at(5), State: api.Assigned}}
	app := job
	app.Spec.App = &api.App{}
	c.placed(job, *at(5))
	again := job
	again.Attempt = 2
	c.placed(again, *at(500)) // It had its turn before.
	c.changed(job, api.RunStatus{State: api.Running, StartedAt: at(12)}, *at(13))
	c.changed(job, api.RunStatus{State: api.Running, StartedAt: at(4)}, *at(13))    // This clock is slow,
	c.changed(job, api.RunStatus{State: api.Running, StartedAt: at(9000)}, *at(15)) // and this one fast.
	c.changed(app, api.RunStatus{State: api.Running, StartedAt: at(6)}, *at(6))     // It does not answer yet.
	app.StartedAt = at(6)
	c.changed(app, api.RunStatus{State: api.Running, StartedAt: at(6), ReadyAt: at(35)}, *at(36))
	c.changed(app, api.RunStatus{State: api.Failed, StartedAt: at(6), Cause: "a new one"}, *at(40))
	c.changed(app, api.RunStatus{State: api.Failed, StartedAt: at(6), Cause: api.CauseMemory}, *at(40))
	p := &page{}
	p.histograms("queued", "x", c.queued)
	p.histograms("starting", "x", c.starting)
	got := parseMetrics(t, p.String())
	for k, want := range map[string]float64{
		`queued_bucket{kind="job",le="2"}`: 0, `queued_bucket{kind="job",le="5"}`: 1, `queued_bucket{kind="job",le="+Inf"}`: 1, `queued_sum{kind="job"}`: 5,
		`starting_bucket{kind="job",le="1"}`: 1, `starting_bucket{kind="job",le="5"}`: 1, `starting_bucket{kind="job",le="10"}`: 3, `starting_count{kind="job"}`: 3, `starting_sum{kind="job"}`: 17,
		`starting_bucket{kind="app",le="10"}`: 0, `starting_bucket{kind="app",le="30"}`: 1, `starting_sum{kind="app"}`: 30,
	} {
		if v, ok := got[k]; !ok || v != want {
			t.Errorf("%s is %v, not %v", k, v, want)
		}
	}
	if c.causes["other"] != 1 || c.causes["memory"] != 1 || c.ended[[2]string{"app", "failed"}] != 2 {
		t.Error(c.causes, c.ended)
	}
}

func TestMetricLabels(t *testing.T) {
	p := &page{}
	p.head("a", "gauge", "one\\two\nthree")
	p.row("a", 1.5e10, "machine", "x\"y\\z\n", "b", "c")
	if want := "# HELP a one\\\\two\\nthree\n# TYPE a gauge\na{machine=\"x\\\"y\\\\z\\n\",b=\"c\"} 15000000000\n"; p.String() != want {
		t.Errorf("got %q, want %q", p.String(), want)
	}
	if len(waits)+1 != len(histogram{}.counts) {
		t.Error("the ranges and their counts do not fit")
	}
}
