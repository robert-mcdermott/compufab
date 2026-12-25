package server

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"compufab/internal/api"
)

// This file decides which queued run goes where. It only computes: it reads
// no clock, database or network, so its rules can be tested directly.
//
//   - A run holds what it asked for until it ends, even when idle.
//   - The project using the least of the pool goes first, then the person
//     using the least within it, then the oldest run.
//   - The first run that has to wait for room gets a node held for it. Later
//     runs may use the other nodes, and the held one only if they are sure to
//     be gone in time. That keeps large runs from waiting forever.

// size is an amount of capacity.
type size struct{ cpus, mem int64 } // Thousandths of a CPU, and bytes.

func (a size) plus(b size) size  { return size{a.cpus + b.cpus, a.mem + b.mem} }
func (a size) minus(b size) size { return size{a.cpus - b.cpus, a.mem - b.mem} }
func (a size) fits(b size) bool  { return a.cpus <= b.cpus && a.mem <= b.mem }

func (a size) String() string {
	return fmt.Sprintf("%s and %s", cpuText(a.cpus), api.Bytes(max(0, a.mem)).Human())
}

func cpuText(milli int64) string {
	if milli == 1000 {
		return "1 CPU"
	}
	return fmt.Sprintf("%g CPUs", float64(max(0, milli))/1000)
}

// share is the larger of the two fractions of total that a takes up.
func (a size) share(total size) float64 {
	return max(float64(a.cpus)/float64(max(1, total.cpus)), float64(a.mem)/float64(max(1, total.mem)))
}

// slot is a node as the scheduler sees it.
type slot struct {
	id, name string
	offer    size
	images   []string // Patterns its owner allows. Empty means any.
	closed   string   // Why it takes no new work, or "".
}

func (s *slot) allows(image string) bool { return api.Offer{Images: s.images}.Allows(image) }

// claim is a run that holds or wants capacity.
type claim struct {
	id, project, user string
	image             string
	node              string // Set if it already runs somewhere.
	need              size
	limit             time.Duration // Its time limit, or 0.
	ends              time.Time     // The latest it can end. Zero means unknown.
}

// limits are a project's quota. Zero means no limit.
type limits struct {
	size
	runs int
}

type placement struct{ run, node string }

// board is the outcome of one pass: what to start, and why the rest wait.
type board struct {
	starts  []placement
	waiting map[string]*api.Waiting
	order   []string // Waiting runs, first in line first.

	slots []slot
	free  map[string]size
	held  string // Node kept for the first waiting run, if any.
}

type usage struct {
	size
	runs int
}

func (u *usage) add(n size) { u.size, u.runs = u.plus(n), u.runs+1 }

type person struct{ project, user string }

// schedule decides about every run in queue, which is in order of age. Active
// runs hold their capacity whether or not their node can be reached.
func schedule(now time.Time, slots []slot, active, queue []claim, quotas map[string]limits) *board {
	b := &board{waiting: map[string]*api.Waiting{}, slots: slots, free: map[string]size{}}
	var total size
	onNode := map[string][]claim{}
	for _, s := range slots {
		b.free[s.id] = s.offer
		if s.closed == "" {
			total = total.plus(s.offer)
		}
	}
	projects, people := map[string]*usage{}, map[person]*usage{}
	use := func(c claim) {
		p, who := projects[c.project], person{c.project, c.user}
		if p == nil {
			p = &usage{}
			projects[c.project] = p
		}
		if people[who] == nil {
			people[who] = &usage{}
		}
		p.add(c.need)
		people[who].add(c.need)
		b.free[c.node] = b.free[c.node].minus(c.need)
		onNode[c.node] = append(onNode[c.node], c)
	}
	for _, c := range active {
		use(c)
	}

	// Only the oldest run of each person is a candidate at any moment.
	lines, seen := map[person][]claim{}, map[string]int{}
	for i, c := range queue {
		who := person{c.project, c.user}
		lines[who] = append(lines[who], c)
		seen[c.id] = i
	}
	next := func() (claim, bool) {
		var best person
		found := false
		less := func(a, b person) bool {
			return cmp.Or(
				cmp.Compare(shareOf(projects[a.project], total), shareOf(projects[b.project], total)),
				cmp.Compare(shareOf(people[a], total), shareOf(people[b], total)),
				cmp.Compare(seen[lines[a][0].id], seen[lines[b][0].id])) < 0
		}
		for who := range lines {
			if !found || less(who, best) {
				best, found = who, true
			}
		}
		if !found {
			return claim{}, false
		}
		c := lines[best][0]
		if lines[best] = lines[best][1:]; len(lines[best]) == 0 {
			delete(lines, best)
		}
		return c, true
	}

	full := map[string]bool{} // Projects with a run waiting for their quota.
	var heldUntil time.Time   // When the held node will have room. Zero means unknown.
	var spare size            // What the held node will have left over at that time.
	wait := func(c claim, format string, args ...any) {
		b.order = append(b.order, c.id)
		b.waiting[c.id] = &api.Waiting{Summary: fmt.Sprintf(format, args...), Position: len(b.order)}
	}
	for {
		c, ok := next()
		if !ok {
			return b
		}
		if full[c.project] {
			wait(c, "waiting behind an earlier run in project %s, which is at its limit", c.project)
			continue
		}
		if why := overQuota(c, projects[c.project], quotas[c.project]); why != "" {
			full[c.project] = true
			wait(c, "%s", why)
			continue
		}
		var chosen, passed *slot
		var possible []*slot
		for i := range slots {
			s := &slots[i]
			if s.closed != "" || !c.need.fits(s.offer) || !s.allows(c.image) {
				continue
			}
			possible = append(possible, s)
			if !c.need.fits(b.free[s.id]) {
				continue
			}
			if s.id == b.held {
				inTime := c.limit > 0 && !heldUntil.IsZero() && !now.Add(c.limit).After(heldUntil)
				if !inTime && !c.need.fits(spare) {
					passed = s
					continue
				}
			}
			// The fullest node that fits, to keep large gaps open elsewhere.
			if chosen == nil || fuller(b.free[s.id], s, b.free[chosen.id], chosen) {
				chosen = s
			}
		}
		switch {
		case chosen != nil:
			if chosen.id == b.held && (c.limit == 0 || heldUntil.IsZero() || now.Add(c.limit).After(heldUntil)) {
				spare = spare.minus(c.need)
			}
			c.node = chosen.id
			if c.limit > 0 {
				c.ends = now.Add(c.limit)
			}
			use(c)
			b.starts = append(b.starts, placement{c.id, chosen.id})
		case len(possible) == 0:
			wait(c, "%s", b.impossible(c))
		case b.held == "":
			s, when, left := hold(c, possible, b.free, onNode)
			b.held, heldUntil, spare = s.id, when, left
			wait(c, "first in line for capacity: needs %s. %s is being kept for it and has %s free so far", c.need, s.name, b.free[s.id])
			w := b.waiting[c.id]
			w.Node = s.name
			if !when.IsZero() {
				w.StartsBy = &when
			}
		case passed != nil:
			wait(c, "waiting behind an earlier run: it would fit on %s, which is being kept for that run", passed.name)
		default:
			s := slices.MaxFunc(possible, func(x, y *slot) int { return cmp.Compare(reach(c.need, b.free[x.id]), reach(c.need, b.free[y.id])) })
			wait(c, "waiting for capacity: needs %s. The closest is %s, with %s free", c.need, s.name, b.free[s.id])
		}
	}
}

func shareOf(u *usage, total size) float64 {
	if u == nil {
		return 0
	}
	return u.share(total)
}

func fuller(freeA size, a *slot, freeB size, b *slot) bool {
	left := func(free, offer size) float64 {
		return float64(free.cpus)/float64(max(1, offer.cpus)) + float64(free.mem)/float64(max(1, offer.mem))
	}
	return cmp.Or(cmp.Compare(left(freeA, a.offer), left(freeB, b.offer)), cmp.Compare(a.name, b.name)) < 0
}

// reach is how much of need is free, as a fraction of the scarcer kind.
func reach(need, free size) float64 {
	return min(float64(free.cpus)/float64(max(1, need.cpus)), float64(free.mem)/float64(max(1, need.mem)))
}

// hold picks the node where c can start soonest, going by time limits. If
// none can promise a time, it picks the one closest to having room. Nothing
// new goes there, so it only gets closer.
func hold(c claim, possible []*slot, free map[string]size, onNode map[string][]claim) (best *slot, when time.Time, left size) {
	for _, s := range possible {
		runs := slices.Clone(onNode[s.id])
		slices.SortFunc(runs, func(a, b claim) int { return a.ends.Compare(b.ends) })
		room, at := free[s.id], time.Time{}
		for _, r := range runs {
			if r.ends.IsZero() {
				continue // It may never end.
			}
			room, at = room.plus(r.need), r.ends
			if c.need.fits(room) {
				break
			}
		}
		if !c.need.fits(room) {
			at, room = time.Time{}, c.need // Unknown, with nothing to spare.
		}
		sooner := best == nil
		switch {
		case best == nil:
		case at.IsZero() != when.IsZero():
			sooner = when.IsZero()
		case at.IsZero():
			sooner = reach(c.need, free[s.id]) > reach(c.need, free[best.id])
		default:
			sooner = at.Before(when)
		}
		if sooner {
			best, when, left = s, at, room.minus(c.need)
		}
	}
	return best, when, left
}

func overQuota(c claim, used *usage, q limits) string {
	if used == nil {
		used = &usage{}
	}
	say := func(format string, args ...any) string {
		return fmt.Sprintf("waiting for project %s, which is at its limit: ", c.project) + fmt.Sprintf(format, args...)
	}
	switch {
	case q.runs > 0 && used.runs+1 > q.runs:
		return say("%d of %d runs at once", used.runs, q.runs)
	case q.cpus > 0 && used.cpus+c.need.cpus > q.cpus:
		return say("%g of %s in use, and this needs %g", float64(used.cpus)/1000, cpuText(q.cpus), float64(c.need.cpus)/1000)
	case q.mem > 0 && used.mem+c.need.mem > q.mem:
		return say("%s of %s of memory in use, and this needs %s", api.Bytes(used.mem).Human(), api.Bytes(q.mem).Human(), api.Bytes(c.need.mem).Human())
	}
	return ""
}

// impossible explains why no open node could take c, even when empty.
func (b *board) impossible(c claim) string {
	open, big := 0, 0
	for _, s := range b.slots {
		if s.closed == "" {
			open++
			if c.need.fits(s.offer) {
				big++
			}
		}
	}
	switch {
	case len(b.slots) == 0:
		return "waiting for a node to join the pool"
	case open == 0:
		return "waiting for a node: none is taking new work right now"
	case big == 0:
		return fmt.Sprintf("waiting for a larger node: needs %s, and no available node offers that much", c.need)
	}
	return "waiting for a node whose owner allows the image " + c.image
}

// verdicts says, node by node, why c is not running there.
func (b *board) verdicts(c claim) []api.Verdict {
	out := []api.Verdict{}
	for _, s := range b.slots {
		why := ""
		switch free := b.free[s.id]; {
		case s.closed != "":
			why = s.closed
		case !c.need.fits(s.offer):
			why = "too small: offers " + s.offer.String()
		case !s.allows(c.image):
			why = "its owner does not allow this image"
		case !c.need.fits(free):
			why = free.String() + " free"
		case s.id == b.held:
			why = "kept for an earlier run"
		default:
			why = "has room"
		}
		out = append(out, api.Verdict{Node: s.name, Why: why})
	}
	return out
}
