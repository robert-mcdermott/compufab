package server

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

const gib = 1 << 30

func node(name string, cpus int64) slot {
	return slot{id: name, name: name, offer: size{cpus * 1000, 64 * gib, plenty}}
}

// want is a run by "project/user" asking for whole CPUs.
func want(id, who string, cpus int64) claim {
	project, user, _ := strings.Cut(who, "/")
	return claim{id: id, project: project, user: user, image: "img", need: size{cpus * 1000, gib, 0}}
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
	slots := []slot{node("a", 4), node("b", 2), {id: "c", name: "c", offer: size{8000, 64 * gib, plenty}, closed: "paused by its owner"},
		{id: "d", name: "d", offer: size{8000, 64 * gib, plenty}, images: []string{"registry.example.org/*"}}}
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
			}
			largest := slices.MaxFunc(slots, func(a, b slot) int { return int(a.offer.cpus - b.offer.cpus) }).offer.cpus / 1000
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
					c.node = p.node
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
				used, held := map[string]size{}, map[string]usage{}
				for _, c := range active {
					used[c.node] = used[c.node].plus(c.need)
					u := held[c.project]
					u.add(c.need)
					held[c.project] = u
				}
				for _, s := range slots {
					if !used[s.id].fits(s.offer) {
						t.Fatalf("%s offers %v but %v is taken", s.name, s.offer, used[s.id])
					}
				}
				if held["p0"].cpus > quotas["p0"].cpus || held["p1"].runs > quotas["p1"].runs {
					t.Fatalf("over quota: %+v", held)
				}
			}
			most := 0
			for _, n := range waited {
				most = max(most, n)
			}
			t.Logf("%d runs on %d nodes; the longest wait was %d minutes", id, len(slots), most)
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
