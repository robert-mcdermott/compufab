package server

import (
	"slices"
	"testing"
	"time"

	"compufab/internal/api"
)

// burn makes a run's container use this many CPUs, and this much memory.
func (m *machine) burn(run string, cpus float64, memory int64) {
	done := make(chan struct{})
	m.w.t.Cleanup(func() { close(done) })
	go func() {
		for last := time.Now(); ; {
			now := time.Now()
			m.rt.mu.Lock()
			m.rt.cpu[run] += time.Duration(cpus * float64(now.Sub(last)))
			m.rt.mem[run] = memory
			m.rt.mu.Unlock()
			last = now
			select {
			case <-time.After(20 * time.Millisecond):
			case <-done:
				return
			}
		}
	}()
}

// Everybody sees what is reserved and used, but only administrators see who
// the others are.
func TestWhoHoldsWhat(t *testing.T) {
	w := newWorld(t)
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "GB10", total: "N/A", percent: 80, procs: map[int]int{}})
	w.up()
	admin := w.token
	spec := withGPUs(1, script("wait:go"))
	spec.Name, spec.CPUs, spec.Memory, spec.GPUMemory = "secret-plan", 2, 1<<30, 2<<30
	a := w.submit(spec)
	w.until(a.ID, api.Running)
	w.burn(a.ID, 0.5, 300<<20)
	w.become("ann", "default")
	b := w.submit(script("wait:go"))
	w.until(b.ID, api.Running)

	near := func(got, want float64) bool { return got > want*0.6 && got < want*1.4 }
	holds := func() []api.Hold { return w.nodeNamed("node-1").Holds }
	w.eventually("measurements", func() bool {
		hs := holds()
		return len(hs) == 2 && hs[0].Use != nil && near(hs[0].Use.CPUs, 0.5) && hs[0].GPUPercent != nil && hs[1].Use != nil
	})
	hs := holds()
	if h := hs[0]; h.Run != "" || h.Name != "" || h.User != "" || h.Mine || h.CPUs != 2 || h.Memory != 3<<30 || h.Use.Memory != 300<<20 ||
		*h.GPUPercent != 80 || !slices.Equal(h.Devices, []string{"GPU-aaaa-1"}) || h.State != api.Running {
		t.Fatalf("%+v %+v", h, h.Use)
	}
	if h := hs[1]; h.Run != b.ID || h.Name != "img" || h.User != "ann" || !h.Mine || h.GPUs != 0 || h.GPUPercent != nil {
		t.Fatalf("%+v", h)
	}
	if u := w.get(b.ID).Use; u == nil {
		t.Fatal("a run does not show what it uses")
	}
	var l api.LoadHistory
	w.must("GET", "/load", nil, 200, &l)
	if n := l.Now; n.Offered.CPUs != 4 || n.Offered.GPUs != 1 || n.Reserved.GPUs != 1 || n.Reserved.CPUs != 2+hs[1].CPUs || !near(n.Used.CPUs, 0.5) ||
		n.Used.Memory != 300<<20 || n.Used.GPUs != 0.8 || time.Duration(l.Every) != loadEvery || len(l.Points) != 0 {
		t.Fatalf("%+v", l)
	}

	w.token = admin
	if h := holds()[0]; h.Run != a.ID || h.Name != "secret-plan" || h.User != "admin" || !h.Mine {
		t.Fatalf("%+v", h)
	}
	if h := holds()[1]; h.Run != b.ID || h.User != "ann" || h.Mine {
		t.Fatalf("%+v", h)
	}
	w.rt.release("go")
	w.until(a.ID, api.Succeeded)
	w.until(b.ID, api.Succeeded)
	w.eventually("nothing to be held", func() bool { return len(holds()) == 0 })
	if u := w.get(a.ID).Use; u != nil {
		t.Fatalf("%+v", u)
	}
}

func TestLoadHistory(t *testing.T) {
	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	start := time.Now().Truncate(loadEvery).Add(-30 * time.Hour)
	at := func(d time.Duration, used float64) {
		t.Helper()
		if err := s.addLoad(api.Load{At: start.Add(d), Offered: api.Share{CPUs: 8, Memory: 1 << 40, GPUs: 2}, Reserved: api.Share{CPUs: 4, Memory: 1 << 39, GPUs: 1},
			Used: api.Share{CPUs: used, Memory: 1 << 38, GPUs: used / 4}}); err != nil {
			t.Fatal(err)
		}
	}
	at(0, 1)
	at(10*time.Hour, 1)
	at(10*time.Hour+loadEvery-time.Second, 4) // The same stretch.
	at(10*time.Hour+loadEvery, 2)
	at(30*time.Hour, 3)
	got, err := s.loads(start)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 { // The first is too old by now.
		t.Fatalf("%+v", got)
	}
	if x := got[0]; !x.At.Equal(start.Add(10*time.Hour)) || x.Used.CPUs != 2.5 || x.Offered.CPUs != 8 || x.Offered.Memory != 1<<40 || x.Reserved.Memory != 1<<39 || x.Used.GPUs != 0.625 {
		t.Fatalf("%+v", x)
	}
	if got, err = s.loads(start.Add(11 * time.Hour)); err != nil || len(got) != 1 || got[0].Used.CPUs != 3 {
		t.Fatal(got, err)
	}
}

func TestEvents(t *testing.T) {
	w := newWorld(t).up()
	admin := w.token
	mine := script("wait:go")
	mine.Name = "mine"
	a := w.submit(mine)
	w.until(a.ID, api.Running)
	what := func() (out []string) {
		var es []api.Event
		w.must("GET", "/events", nil, 200, &es)
		for i, e := range es {
			if i > 0 && e.At.After(es[i-1].At) {
				t.Fatalf("not in order: %+v", es)
			}
			out = append(out, e.What+" "+e.Name+" "+e.User+" "+e.Node)
		}
		return out
	}
	w.become("ann", "default")
	b := w.submit(script("exit:3"))
	w.until(b.ID, api.Failed)
	if got := what(); !slices.Equal(got, []string{"failed img ann node-1", "started img ann node-1", "joined   node-1"}) {
		t.Fatalf("%q", got)
	}
	w.token = admin
	w.must("POST", "/nodes/node-1/drain", nil, 204, nil)
	w.stopAgent()
	w.nodeState("node-1", api.NodeOffline)
	got := what()
	if len(got) != 6 || !slices.Contains(got, "lost   node-1") || !slices.Contains(got, "started mine admin node-1") || !slices.Contains(got, "drained   node-1") {
		t.Fatalf("%q", got)
	}
}
