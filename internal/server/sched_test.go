package server

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"compufab/internal/api"
)

var t0 = time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

const gib = 1 << 30

func node(name string, cpus int64) slot {
	return slot{id: name, name: name, offer: room{size: size{cpus: cpus * 1000, mem: 64 * gib, disk: plenty}}}
}

// want is a run by "project/user" asking for whole CPUs.
func want(id, who string, cpus int64) claim {
	project, user, _ := strings.Cut(who, "/")
	return claim{id: id, project: project, user: user, image: "img", need: size{cpus: cpus * 1000, mem: gib}}
}

func (c claim) on(node string, ends time.Time) claim { c.node, c.ends = node, ends; return c }
func (c claim) limited(d time.Duration) claim        { c.limit = d; return c }
func in(d time.Duration) time.Time                   { return t0.Add(d) }
func starts(b *board) (out []string) {
	for _, p := range b.starts {
		out = append(out, p.run+"@"+p.node)
	}
	return out
}

func expect(t *testing.T, b *board, want ...string) {
	t.Helper()
	if got := starts(b); !slices.Equal(got, want) {
		t.Fatalf("started %v, want %v; waiting: %+v", got, want, b.waiting)
	}
}

func TestSchedulePacksTheFullestNode(t *testing.T) {
	b := schedule(t0, []slot{node("a", 8), node("b", 8)}, []claim{want("old", "p/u", 3).on("b", time.Time{})},
		[]claim{want("r1", "p/u", 2), want("r2", "p/u", 8)}, nil)
	expect(t, b, "r1@b", "r2@a") // Putting r1 on the empty node would have kept r2 out.
}

func TestScheduleIsFair(t *testing.T) {
	one := []slot{node("a", 4)}
	many := func(who string, n int) (out []claim) {
		for i := range n {
			out = append(out, want(fmt.Sprintf("%s%d", who[len(who)-1:], i), who, 1))
		}
		return out
	}
	// A crowd that came first does not keep a newcomer out.
	b := schedule(t0, one, nil, append(many("p/a", 10), many("q/b", 10)...), nil)
	expect(t, b, "a0@a", "b0@a", "a1@a", "b1@a")
	// The same holds between people in one project.
	b = schedule(t0, one, nil, append(many("p/a", 10), many("p/b", 10)...), nil)
	expect(t, b, "a0@a", "b0@a", "a1@a", "b1@a")
	// What is already running counts.
	b = schedule(t0, one, []claim{want("x", "p/a", 2).on("a", time.Time{})}, append(many("p/a", 2), many("q/b", 2)...), nil)
	expect(t, b, "b0@a", "b1@a")
}

func TestScheduleQuota(t *testing.T) {
	quotas := map[string]limits{"p": {size: size{cpus: 2000}}, "q": {runs: 1}, "m": {size: size{mem: gib}}}
	b := schedule(t0, []slot{node("a", 16)}, []claim{want("x", "p/a", 1).on("a", time.Time{})}, []claim{
		want("p1", "p/a", 2), want("p2", "p/a", 1), want("q1", "q/b", 1), want("q2", "q/b", 1), want("m1", "m/c", 1), want("m2", "m/c", 1), want("o", "o/d", 1),
	}, quotas)
	expect(t, b, "q1@a", "m1@a", "o@a")
	for id, text := range map[string]string{
		"p1": "waiting for project p, which is at its limit: 1 of 2 CPUs in use, and this needs 2",
		"p2": "waiting behind an earlier run in project p, which is at its limit", // It fits, but would delay p1 forever.
		"q2": "waiting for project q, which is at its limit: 1 of 1 runs at once",
		"m2": "waiting for project m, which is at its limit: 1 GiB of 1 GiB of memory in use, and this needs 1 GiB",
	} {
		if got := b.waiting[id].Summary; got != text {
			t.Errorf("%s: %q", id, got)
		}
	}
}

func TestScheduleHoldsANodeForLargeRuns(t *testing.T) {
	slots := []slot{node("a", 4), node("b", 4)}
	active := []claim{want("x", "z/z", 3).on("a", in(time.Hour)), want("y", "z/z", 2).on("b", in(3*time.Hour))}
	b := schedule(t0, slots, active, []claim{want("big", "p/u", 4),
		want("other", "p/u", 2),                           // Goes to the other node and fills it.
		want("endless", "p/u", 1),                         // Fits on the held node, but might never leave.
		want("long", "p/u", 1).limited(90 * time.Minute),  // Would leave too late.
		want("short", "p/u", 1).limited(30 * time.Minute), // Will be gone in time.
	}, nil)
	expect(t, b, "other@b", "short@a")
	for _, id := range []string{"endless", "long"} {
		if got := b.waiting[id].Summary; got != "waiting behind an earlier run: it would fit on a, which is being kept for that run" {
			t.Error(id, got)
		}
	}
}

func TestScheduleExplains(t *testing.T) {
	slots := []slot{node("a", 4), node("b", 2), {id: "c", name: "c", offer: room{size: size{cpus: 8000, mem: 64 * gib, disk: plenty}}, closed: "paused by its owner"},
		{id: "d", name: "d", offer: room{size: size{cpus: 8000, mem: 64 * gib, disk: plenty}}, images: []string{"registry.example.org/*"}}}
	active := []claim{want("x", "z/z", 3).on("a", in(time.Hour))}
	c := want("r", "p/u", 4)
	b := schedule(t0, slots, active, []claim{c, want("s", "p/u", 1), want("huge", "q/u", 99)}, nil)
	expect(t, b, "s@b")
	w := b.waiting["r"]
	if w.Node != "a" || w.StartsBy == nil || !w.StartsBy.Equal(in(time.Hour)) || w.Position != 2 && w.Position != 1 ||
		w.Summary != "first in line for capacity: needs 4 CPUs and 1 GiB. a is being kept for it and has 1 CPU and 63 GiB free so far" {
		t.Errorf("%+v", w)
	}
	if got := b.waiting["huge"].Summary; got != "waiting for a larger node: needs 99 CPUs and 1 GiB, and no available node offers that much" {
		t.Error(got)
	}
	var got []string
	for _, v := range b.verdicts(c) {
		got = append(got, v.Node+": "+v.Why)
	}
	if want := []string{"a: 1 CPU and 63 GiB free", "b: too small: offers 2 CPUs and 64 GiB", "c: paused by its owner", "d: its owner does not allow this image"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// Runs come and go at random for a long time. Whatever happens, no node or
// quota is ever exceeded, everything is explained, the same input gives the
// same answer, and large runs get their turn.
func TestScheduleSimulation(t *testing.T) {
	for seed := range uint64(40) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rnd := rand.New(rand.NewPCG(seed, 1))
			var slots []slot
			for i := range 1 + rnd.IntN(4) {
				slots = append(slots, node(fmt.Sprint("n", i), int64(4+4*rnd.IntN(3))))
				if gpus := seed%2 == 1; gpus && (i == 0 || rnd.IntN(2) == 0) {
					slots[i] = slots[i].with(1+rnd.IntN(4), []string{"GB10", "L40S"}[i%2], []api.Bytes{0, 45 * gib}[i%2])
				}
			}
			largest := slices.MaxFunc(slots, func(a, b slot) int { return int(a.offer.cpus - b.offer.cpus) }).offer.cpus / 1000
			most := slices.MaxFunc(slots, func(a, b slot) int { return int(a.offer.gpus - b.offer.gpus) }).offer.gpus
			quotas := map[string]limits{"p0": {size: size{cpus: largest * 1000}}, "p1": {runs: 5}}
			var active, queue []claim
			waited, really, id := map[string]int{}, map[string]time.Time{}, 0
			now := t0
			for step := range 1500 {
				now = now.Add(time.Minute)
				active = slices.DeleteFunc(active, func(c claim) bool { return !really[c.id].After(now) })
				for range rnd.IntN(3) {
					id++
					c := want(fmt.Sprint(id), fmt.Sprintf("p%d/u%d", rnd.IntN(3), rnd.IntN(2)), 1+rnd.Int64N(2))
					if rnd.IntN(25) == 0 {
						c.need.cpus = largest * 1000
					} else if most > 0 && rnd.IntN(6) == 0 {
						c = c.asks(1+rnd.Int64N(2), "", 0)
						if rnd.IntN(8) == 0 {
							c.need.gpus = most
						}
						if c.need.gpus = min(c.need.gpus, most); rnd.IntN(2) == 0 {
							c.each = 4 * gib
						}
					}
					if rnd.IntN(2) == 0 {
						c.limit = time.Duration(1+rnd.IntN(30)) * time.Minute
					}
					if len(queue) < 60 { // Demand is higher than capacity, but not without end.
						queue = append(queue, c)
					}
				}
				b := schedule(now, slots, active, queue, quotas)
				if step%100 == 0 {
					if again := schedule(now, slots, active, queue, quotas); !reflect.DeepEqual(again.starts, b.starts) || !reflect.DeepEqual(again.waiting, b.waiting) {
						t.Fatal("the same input gave two answers")
					}
				}
				if len(b.starts)+len(b.waiting) != len(queue) {
					t.Fatalf("%d started and %d waiting, of %d", len(b.starts), len(b.waiting), len(queue))
				}
				for _, p := range b.starts {
					i := slices.IndexFunc(queue, func(c claim) bool { return c.id == p.run })
					c := queue[i]
					queue = slices.Delete(queue, i, i+1)
					c.node, c.devices = p.node, p.gpus
					lasts := time.Duration(1+rnd.IntN(20)) * time.Minute
					if c.limit > 0 {
						c.ends, lasts = now.Add(c.limit), min(lasts, c.limit)
					}
					really[c.id] = now.Add(lasts)
					active = append(active, c)
				}
				for _, c := range queue {
					if waited[c.id]++; waited[c.id] > 1000 {
						t.Fatalf("run %s (%v) has waited %d minutes: %s", c.id, c.need, waited[c.id], b.waiting[c.id].Summary)
					}
				}
				used, held, taken := map[string]size{}, map[string]usage{}, map[string]string{}
				for _, c := range active {
					used[c.node] = used[c.node].plus(c.takes(c.devices))
					if len(c.devices) != int(c.need.gpus) {
						t.Fatalf("run %s got %v", c.id, c.devices)
					}
					for _, g := range c.devices {
						if holder := taken[g.ID]; holder != "" || !strings.Contains(g.ID, "-"+c.node+"-") {
							t.Fatalf("%s for run %s on %s, but run %q has it", g.ID, c.id, c.node, holder)
						}
						taken[g.ID] = c.id
					}
					u := held[c.project]
					u.add(c.need)
					held[c.project] = u
				}
				for _, s := range slots {
					if !used[s.id].fits(s.offer.size) {
						t.Fatalf("%s offers %v but %v is taken", s.name, s.offer, used[s.id])
					}
				}
				if held["p0"].cpus > quotas["p0"].cpus || held["p1"].runs > quotas["p1"].runs {
					t.Fatalf("over quota: %+v", held)
				}
			}
			longest := 0
			for _, n := range waited {
				longest = max(longest, n)
			}
			t.Logf("%d runs on %d nodes; the longest wait was %d minutes", id, len(slots), longest)
		})
	}
}

func TestScheduleDisk(t *testing.T) {
	small, unknown := node("a", 8), node("b", 8)
	small.offer.disk = 10 * gib
	disk := func(c claim, n int64) claim { c.need.disk = n * gib; return c }
	b := schedule(t0, []slot{small}, []claim{disk(want("x", "p/u", 1), 7).on("a", time.Time{})},
		[]claim{disk(want("r1", "p/u", 1), 4), disk(want("r2", "q/u", 1), 3), disk(want("r3", "q/u", 1), 99)}, nil)
	expect(t, b, "r2@a")
	if got := b.waiting["r1"].Summary; !strings.Contains(got, "4 GiB of disk") || !strings.Contains(got, "0 B of disk free") {
		t.Error(got)
	}
	if got := b.waiting["r3"].Summary; !strings.Contains(got, "99 GiB of disk") {
		t.Error(got)
	}
	// A node that does not say how much disk it has is not ruled out for it.
	b = schedule(t0, []slot{small, unknown}, nil, []claim{disk(want("r", "p/u", 1), 500)}, nil)
	expect(t, b, "r@b")
}

func TestScheduleFullWorkspaces(t *testing.T) {
	disk := func(c claim, n int64) claim { c.need.disk = n * gib; return c }
	at := func(c claim, workspace, pin string, there int64) claim {
		c.workspace, c.workspaceName, c.pin, c.there = "id-"+workspace, workspace, pin, there*gib
		return c
	}
	filled := func(name string, offer, kept int64) slot { // As slotOf makes it.
		s := node(name, 8)
		s.offer.disk, s.kept = (offer-kept)*gib, kept*gib
		return s
	}
	a := filled("a", 100, 60)
	// A run holds only what it may add to its workspace. That goes back when it ends, but the files stay.
	b := schedule(t0, []slot{a}, []claim{at(disk(want("x", "z/z", 1), 70), "big", "a", 50).on("a", in(time.Hour))}, []claim{
		disk(want("r1", "p/u", 1).limited(time.Minute), 20), disk(want("r2", "q/u", 1), 30), disk(want("r3", "s/u", 1), 41)}, nil)
	expect(t, b, "r1@a")
	if w := b.waiting["r2"]; w.StartsBy == nil || !w.StartsBy.Equal(in(time.Hour)) || !strings.Contains(w.Summary, "30 GiB of disk") || !strings.Contains(w.Summary, "0 B of disk free") {
		t.Errorf("%+v", w)
	}
	// This has to wait for people to delete files, so nothing is kept for it meanwhile.
	if w := b.waiting["r3"]; w.Node != "" || w.Summary != "waiting for disk space. The closest is a, where workspaces take up 60 GiB of the 100 GiB of disk that it offers, and this needs 41 GiB more" {
		t.Errorf("%+v", w)
	}
	// With a large workspace, a run needs less, and is told about what it asked for.
	own := at(disk(want("own", "p/u", 1), 80), "big", "a", 50)
	expect(t, schedule(t0, []slot{a}, nil, []claim{own}, nil), "own@a")
	b = schedule(t0, []slot{a}, []claim{disk(want("x", "z/z", 1), 20).on("a", time.Time{})}, []claim{own}, nil)
	expect(t, b)
	if got := b.waiting["own"].Summary; !strings.Contains(got, "80 GiB of disk") || !strings.Contains(got, "70 GiB of disk free") {
		t.Error(got)
	}
	own.need.disk = 95 * gib
	b = schedule(t0, []slot{a}, nil, []claim{own}, nil)
	expect(t, b)
	if got := b.waiting["own"].Summary; got != "waiting for a, which has the workspace big: workspaces take up 60 GiB of the 100 GiB of disk that it offers, and this needs 45 GiB more" {
		t.Error(got)
	}
	// Where they take up more than is on offer, people can still get at their files, to delete some.
	over := filled("a", 40, 60)
	own.need.disk = 50 * gib
	b = schedule(t0, []slot{over}, nil, []claim{own, disk(want("r", "q/u", 1), 1)}, nil)
	expect(t, b, "own@a")
	if got := b.verdicts(disk(want("r", "q/u", 1), 1))[0].Why; !strings.Contains(got, "workspaces take up 60 GiB of the 40 GiB") {
		t.Error(got)
	}
	// Other machines are free for the rest.
	expect(t, schedule(t0, []slot{over, node("b", 8)}, nil, []claim{disk(want("r", "q/u", 1), 1)}, nil), "r@b")
}

func TestScheduleWorkspaces(t *testing.T) {
	uses := func(c claim, workspace, pin string) claim {
		c.workspace, c.workspaceName, c.pin = "id-"+workspace, workspace, pin
		return c
	}
	slots := []slot{node("a", 4), node("b", 8)}
	busy := []claim{want("x", "z/z", 1).on("a", time.Time{})}
	// A new workspace goes where the most room is, and its other runs follow.
	b := schedule(t0, slots, busy, []claim{uses(want("r1", "p/u", 1), "main", ""), uses(want("r2", "p/u", 1), "main", "")}, nil)
	expect(t, b, "r1@b", "r2@b")
	// One that has files waits for its machine, though there is room elsewhere.
	b = schedule(t0, slots, busy, []claim{uses(want("r", "p/u", 4), "main", "a")}, nil)
	expect(t, b)
	if got := b.waiting["r"]; !strings.Contains(got.Summary, "needs 4 CPUs") || got.Node != "a" {
		t.Errorf("%+v", got)
	}
	// Where that machine is gone, nothing else will do.
	b = schedule(t0, slots, nil, []claim{uses(want("r", "p/u", 1), "main", "c")}, nil)
	expect(t, b)
	if got := b.waiting["r"].Summary; !strings.Contains(got, "has the workspace main") {
		t.Error(got)
	}
}

func TestScheduleNeedsTheRightMachine(t *testing.T) {
	share, app := want("share", "p/u", 1), want("app", "q/u", 1)
	share.share, app.app = "lab", true
	old, none, has := node("old", 8), node("none", 8), node("has", 2)
	old.old, old.shares = true, []string{"lab"}
	none.noApps = "its agent is not a static program"
	has.shares = []string{"lab", "other"}
	b := schedule(t0, []slot{old, none, has}, nil, []claim{share, app}, nil)
	expect(t, b, "share@has", "app@has")
	b = schedule(t0, []slot{old, none}, nil, []claim{share, app}, nil)
	expect(t, b)
	for _, x := range []struct {
		c    claim
		want []string
	}{
		{share, []string{"none: does not have the shared storage lab", "old: its agent is too old for this"}},
		{app, []string{"none: cannot run apps: its agent is not a static program", "old: its agent is too old for this"}},
	} {
		var got []string
		for _, v := range b.verdicts(x.c) {
			got = append(got, v.Node+": "+v.Why)
		}
		if slices.Sort(got); !slices.Equal(got, x.want) {
			t.Errorf("%q", got)
		}
	}
}

// with gives a node GPUs of one model. Memory of 0 means that they use the
// machine's.
func (s slot) with(n int, model string, memory api.Bytes) slot {
	for i := range n {
		s.gpus = append(s.gpus, api.GPU{ID: fmt.Sprintf("GPU-%s-%s-%d", s.name, model, i), Model: model, Memory: memory, SharesMemory: memory == 0})
	}
	s.offer.devices, s.offer.gpus = slices.Clone(s.gpus), int64(len(s.gpus))
	return s
}

func (c claim) asks(n int64, model string, each api.Bytes) claim {
	c.need.gpus, c.model, c.each = n, model, each
	return c
}

// holds is a claim that runs and has n GPUs of s, from the one numbered first.
func (c claim) holds(s slot, first, n int, ends time.Time) claim {
	c = c.on(s.id, ends)
	c.devices, c.need.gpus = s.gpus[first:first+n], int64(n)
	return c
}

func TestScheduleGPUs(t *testing.T) {
	plain, big := node("plain", 8), node("big", 8).with(2, "A100-SXM4-80GB", 80*gib).with(2, "L40S", 45*gib)
	got := func(b *board) (out []string) {
		for _, p := range b.starts {
			s := p.run + "@" + p.node
			for _, g := range p.gpus {
				s += " " + strings.TrimPrefix(g.ID, "GPU-big-")
			}
			out = append(out, s)
		}
		return out
	}
	b := schedule(t0, []slot{big, plain}, nil, []claim{
		want("cpu", "a/a", 1),                          // Leaves the machine with GPUs alone.
		want("any", "b/b", 1).asks(1, "", 0),           // Gets the smallest.
		want("two", "c/c", 1).asks(2, "", 0),           // Gets two of a kind.
		want("large", "d/d", 1).asks(1, "", 60*gib),    // Only an A100 would do, and none is left.
		want("last", "e/e", 1).asks(1, "l40s", 48*gib), // Sold as having 48.
	}, nil)
	if want := []string{"cpu@plain", "any@big L40S-0", "two@big A100-SXM4-80GB-0 A100-SXM4-80GB-1", "last@big L40S-1"}; !slices.Equal(got(b), want) {
		t.Fatalf("%q %+v", got(b), b.waiting["last"])
	}
	if got := b.waiting["large"].Summary; got != "first in line for a GPU: big is being kept for this run, and both of its suitable GPUs are in use" {
		t.Error(got)
	}

	// Whatever a run holds is not given out again, even if it is not on offer
	// any more. Losing it then does not make room for another.
	kept := big
	kept.offer.devices, kept.offer.gpus = big.offer.devices[1:], 3
	b = schedule(t0, []slot{kept}, []claim{want("old", "z/z", 1).holds(big, 0, 1, time.Time{})}, []claim{want("r", "a/a", 1).asks(3, "", 0), want("s", "b/b", 1).asks(1, "", 0)}, nil)
	if want := []string{"r@big A100-SXM4-80GB-1 L40S-0 L40S-1"}; len(got(b)) != 1 || len(b.starts[0].gpus) != 3 {
		t.Errorf("%q, not %q", got(b), want)
	}
}

func TestScheduleExplainsGPUs(t *testing.T) {
	spark, none, broken := node("spark", 20).with(1, "GB10", 0), node("none", 4), node("broken", 4)
	broken.noGPUs = "its NVIDIA driver does not answer"
	busy := want("x", "z/z", 1).holds(spark, 0, 1, time.Time{})
	first, second := want("first", "a/a", 2).asks(1, "", 8*gib), want("second", "b/b", 2).asks(1, "", 0)
	b := schedule(t0, []slot{spark, none, broken}, []claim{busy}, []claim{first, second,
		want("model", "c/c", 1).asks(1, "A100", 0), want("many", "d/d", 1).asks(2, "", 0), want("large", "e/e", 1).asks(1, "", 100*gib),
		want("cpu", "f/f", 6), // The GPU's machine is being kept, but not all of it is needed.
	}, nil)
	expect(t, b, "cpu@spark")
	for id, text := range map[string]string{
		"first":  "first in line for a GPU: spark is being kept for this run, and its GB10 is in use",
		"second": "waiting for a GPU: the closest is spark, but its GB10 is in use",
		"model":  "waiting for a node that offers 1 GPU of model A100. There is only: GB10",
		"many":   "waiting for a node that offers 2 GPUs. There is only: GB10",
		"large":  "waiting for a larger node: needs 1 CPU and 101 GiB, and no available node offers that much",
	} {
		if got := b.waiting[id].Summary; got != text {
			t.Errorf("%s: %q", id, got)
		}
	}
	verdicts := func(c claim) (out []string) {
		for _, v := range b.verdicts(c) {
			out = append(out, v.Node+": "+v.Why)
		}
		return out
	}
	if got, want := verdicts(first), []string{"spark: its GB10 is in use", "none: has no GPU", "broken: cannot offer its GPUs: its NVIDIA driver does not answer"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	// With a time limit on the run that has it, there is a time to give.
	busy.ends = in(time.Hour)
	b = schedule(t0, []slot{spark}, []claim{busy}, []claim{first}, nil)
	if w := b.waiting["first"]; w.StartsBy == nil || !w.StartsBy.Equal(in(time.Hour)) || w.Node != "spark" {
		t.Errorf("%+v", w)
	}
	// Where GPUs use the machine's memory, that has to be free as well.
	full := want("x", "z/z", 1).on("spark", time.Time{})
	full.need.mem = 60 * gib
	b = schedule(t0, []slot{spark}, []claim{full}, []claim{first}, nil)
	if got := b.waiting["first"].Summary; got != "first in line for capacity: needs 2 CPUs and 9 GiB. spark is being kept for it and has 19 CPUs and 4 GiB free so far" {
		t.Error(got)
	}
	// A workspace can be on the wrong machine.
	pinned := first
	pinned.workspace, pinned.workspaceName, pinned.pin = "id", "main", "none"
	b = schedule(t0, []slot{spark, none}, nil, []claim{pinned}, nil)
	if got := b.waiting["first"].Summary; got != "waiting for none, which has the workspace main: has no GPU. With another workspace it can run elsewhere" {
		t.Error(got)
	}
	// Quotas count GPUs.
	b = schedule(t0, []slot{spark}, []claim{busy}, []claim{want("r", "z/z", 1).asks(1, "", 0)}, map[string]limits{"z": {size: size{gpus: 1}}})
	if got := b.waiting["r"].Summary; got != "waiting for project z, which is at its limit: 1 of 1 GPU in use, and this needs 1" {
		t.Error(got)
	}
}

// A GPU can stay taken for days. Large runs that need none must get their turn
// all the same, on the same machine.
func TestScheduleHoldsForBothKinds(t *testing.T) {
	spark := node("spark", 20).with(1, "GB10", 0)
	active := []claim{want("notebook", "z/z", 2).holds(spark, 0, 1, time.Time{}), want("job", "y/y", 10).on("spark", in(time.Hour))}
	b := schedule(t0, []slot{spark}, active, []claim{
		want("gpu", "a/a", 2).asks(1, "", 0), want("large", "b/b", 16),
		want("small", "c/c", 1),                           // Would keep the large one waiting.
		want("quick", "d/d", 1).limited(20 * time.Minute), // Might too, as nobody knows when the GPU will be free.
		want("other", "e/e", 1).asks(1, "", 0),
	}, nil)
	expect(t, b)
	for id, text := range map[string]string{
		"gpu":   "first in line for a GPU: spark is being kept for this run, and its GB10 is in use",
		"large": "first in line for capacity: needs 16 CPUs and 1 GiB. spark is being kept for it and has 8 CPUs and 62 GiB free so far",
		"small": "waiting behind an earlier run: it would fit on spark, which is being kept for that run",
	} {
		if got := b.waiting[id].Summary; got != text {
			t.Errorf("%s: %q", id, got)
		}
	}
}
