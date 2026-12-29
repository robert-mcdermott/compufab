package server

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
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
//     runs may use the other nodes, and the held one only for what the first
//     will not need, or if they are sure to be gone in time. That keeps large
//     runs from waiting forever.
//   - The first that waits for a GPU and the first that does not need one both
//     get this, since GPUs can stay taken for days.
//   - Runs without a GPU avoid machines that have some, if they can.
//   - A run whose files are on one machine only goes there.
//   - The app of a team counts for its project, but not for any person.
//   - What workspaces hold is not free, whether or not a run uses them. A run
//     holds only the disk space that it may add to that.

// size is an amount of capacity. Disk decides where a run fits, but not whose
// turn it is.
type size struct{ cpus, mem, disk, gpus int64 } // Thousandths of a CPU, bytes, and whole GPUs.

func (a size) plus(b size) size {
	return size{a.cpus + b.cpus, a.mem + b.mem, a.disk + b.disk, a.gpus + b.gpus}
}

func (a size) minus(b size) size {
	return size{a.cpus - b.cpus, a.mem - b.mem, a.disk - b.disk, a.gpus - b.gpus}
}

// fits leaves GPUs out. For them it matters which ones are free, as claim.fits
// knows.
func (a size) fits(b size) bool {
	return a.cpus <= b.cpus && a.mem <= b.mem && (a.disk <= b.disk || a.disk == 0) // Workspaces can take up more than is offered.
}

func (a size) String() string {
	return fmt.Sprintf("%s and %s", cpuText(a.cpus), api.Bytes(max(0, a.mem)).Human())
}

// against describes what is needed and what there is. It mentions disk only if
// that is what falls short.
func (need size) against(have size) (string, string) {
	if need.disk <= have.disk {
		return need.String(), have.String()
	}
	long := func(a size) string {
		return fmt.Sprintf("%s, %s and %s of disk", cpuText(a.cpus), api.Bytes(max(0, a.mem)).Human(), api.Bytes(max(0, a.disk)).Human())
	}
	return long(need), long(have)
}

// plenty stands for disk space that nobody has measured.
const plenty = 1 << 60

func cpuText(milli int64) string {
	if milli == 1000 {
		return "1 CPU"
	}
	return fmt.Sprintf("%g CPUs", float64(max(0, milli))/1000)
}

// share is the largest of the fractions of total that a takes up.
func (a size) share(total size) float64 {
	of := func(part, all int64) float64 { return float64(part) / float64(max(1, all)) }
	return max(of(a.cpus, total.cpus), of(a.mem, total.mem), of(a.gpus, total.gpus))
}

// room is capacity on one node, with the very GPUs that belong to it.
type room struct {
	size
	devices []api.GPU
}

func has(gpus []api.GPU, id string) bool {
	return slices.ContainsFunc(gpus, func(g api.GPU) bool { return g.ID == id })
}

// only returns those of gpus that are also in others, or that are not.
func only(gpus, others []api.GPU, in bool) []api.GPU {
	return slices.DeleteFunc(slices.Clone(gpus), func(g api.GPU) bool { return has(others, g.ID) != in })
}

// take is what c leaves of r.
func (r room) take(c claim) room {
	return room{r.minus(c.takes(c.devices)), only(r.devices, c.devices, false)}
}

// back is r once c has ended on s.
func (r room) back(c claim, s *slot) room {
	return room{r.plus(c.takes(c.devices)), append(only(r.devices, c.devices, false), only(s.offer.devices, c.devices, true)...)}
}

// and is what r and o have in common.
func (r room) and(o room) room {
	return room{size{min(r.cpus, o.cpus), min(r.mem, o.mem), min(r.disk, o.disk), min(r.gpus, o.gpus)}, only(r.devices, o.devices, true)}
}

// slot is a node as the scheduler sees it.
type slot struct {
	id, name string
	offer    room      // What runs can get, so without what workspaces hold.
	kept     int64     // That, as far as it is known.
	images   []string  // Patterns its owner allows. Empty means any.
	shares   []string  // Shared storages it has.
	closed   string    // Why it takes no new work, or "".
	back     time.Time // When it takes some again, if its owner set hours for that.
	old      bool      // Its agent predates apps, workspaces and disk limits.
	noFiles  bool      // Its agent predates files that are sent with a job.
	noLogins bool      // Its agent predates logins for images.
	noApps   string    // Why it cannot run apps, or "".
	hours    bool      // Its owner lends it only at some.
	gpus     []api.GPU // All it has. The offer names those that runs can get.
	noGPUs   string    // Why it cannot offer those it has, or "".
}

// mismatch is why a node can never take a run, however empty it is.
type mismatch struct {
	here   string // As said about this node: "its owner does not ...".
	needed string // What it lacks: "allows ...", to say that no node does.
	gpus   bool   // It is about GPUs.
	why    string // More about this node, if that helps.
}

func (s *slot) refuses(c *claim) *mismatch {
	switch {
	case c.pin != "" && c.pin != s.id:
		return &mismatch{here: "does not have the workspace " + c.workspaceName, needed: "has the workspace " + c.workspaceName}
	case len(c.suitable(s.offer.devices)) < int(c.need.gpus):
		return &mismatch{here: s.lacks(c), needed: "offers " + c.gpuText(), gpus: true}
	case !api.Offer{Images: s.images}.Allows(c.image):
		return &mismatch{here: "its owner does not allow this image", needed: "allows the image " + c.image}
	case c.share != "" && !slices.Contains(s.shares, c.share):
		return &mismatch{here: "does not have the shared storage " + c.share, needed: "has the shared storage " + c.share}
	case s.old && (c.app || c.share != "" || c.workspace != ""):
		return &mismatch{here: "its agent is too old for this", needed: "has an agent that is new enough"}
	case s.noFiles && c.files:
		return &mismatch{here: "its agent is too old to take files; update it", needed: "has an agent that can take files. Agents need version 0.8 or newer for that"}
	case s.noLogins && c.login:
		return &mismatch{here: "its agent is too old to download private images; update it", needed: "has an agent that can download private images. Agents need version 0.9 or newer for that"}
	case s.hours && c.team:
		return &mismatch{here: "is lent only at some hours, and the app of a team should stay up", needed: "is lent at all hours, as the app of a team needs"}
	case s.noApps != "" && c.app:
		return &mismatch{here: "cannot run apps: " + s.noApps, needed: "can run apps", why: s.name + ": " + s.noApps}
	}
	return nil
}

// filled says why s has too little disk space for a run that needs this much,
// if that is only because of the workspaces there. Otherwise it returns "".
func (s *slot) filled(need size) string {
	empty := s.offer.size
	empty.disk += s.kept
	if need.fits(s.offer.size) || !need.fits(empty) {
		return ""
	}
	return fmt.Sprintf("workspaces take up %s of the %s of disk that it offers, and this needs %s more",
		api.Bytes(s.kept).Human(), api.Bytes(empty.disk).Human(), api.Bytes(need.disk).Human())
}

// lacks says why s can never give c the GPUs it asks for.
func (s *slot) lacks(c *claim) string {
	n := len(c.suitable(s.offer.devices))
	switch {
	case s.noGPUs != "":
		return "cannot offer its GPUs: " + s.noGPUs
	case len(s.gpus) == 0:
		return "has no GPU"
	case n > 0:
		return fmt.Sprintf("offers only %s of that kind", api.GPUText(n))
	case len(s.offer.devices) > 0:
		return "has no GPU of that kind, only " + models(s.offer.devices)
	}
	for _, g := range s.gpus {
		if g.Problem != "" && !g.Kept {
			return "its " + g.Model + " cannot be used: " + g.Problem
		}
	}
	return "its owner does not offer its GPU"
}

// models lists the kinds of GPUs there are.
func models(gpus []api.GPU) string {
	var kinds []string
	for _, g := range gpus {
		kind := g.Model
		if g.Memory > 0 {
			kind += " with " + g.Memory.Human()
		}
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	slices.Sort(kinds)
	return strings.Join(kinds, ", ")
}

// claim is a run that holds or wants capacity.
type claim struct {
	id, project, user string
	image             string
	app               bool
	team              bool   // That belongs to a project, and not to its user.
	files             bool   // Some were sent with it.
	login             bool   // Its image needs one to be downloaded.
	share             string // The shared storage it uses, if any.
	workspace         string // The ID of the workspace it uses, if that is on one machine.
	workspaceName     string
	there             int64         // What it holds already, which is part of the disk space that is asked for.
	pin               string        // The node that has the workspace, once one does.
	node              string        // Set if it already runs somewhere.
	need              size          // As it was asked for.
	model             string        // What each GPU must be, and have at least.
	each              api.Bytes     //
	devices           []api.GPU     // Those it has, if it runs.
	limit             time.Duration // Its time limit, or 0.
	ends              time.Time     // The latest it can end. Zero means unknown.
}

// takes is what c uses up on a machine with these GPUs. Those without memory of
// their own use the machine's.
func (c *claim) takes(gpus []api.GPU) size {
	n := c.need
	n.mem = int64(c.spec().MemoryOn(gpus))
	n.disk = max(0, n.disk-c.there)
	return n
}

// against describes what c asks for, and what a machine has for it. Its own
// files are part of both.
func (c *claim) against(s *slot, have size) (string, string) {
	need := c.takes(s.offer.devices)
	need.disk, have.disk = c.need.disk, have.disk+c.there
	return need.against(have)
}

func (c *claim) spec() api.RunSpec {
	return api.RunSpec{Memory: api.Bytes(c.need.mem), GPUs: int(c.need.gpus), GPUModel: c.model, GPUMemory: c.each}
}

func (c *claim) gpuText() string { return c.spec().GPURequest() }

// suitable returns those GPUs that c could use.
func (c *claim) suitable(gpus []api.GPU) []api.GPU {
	return slices.DeleteFunc(slices.Clone(gpus), func(g api.GPU) bool { return !g.Suits(c.model, c.each) })
}

// fits reports whether there is room for c in r, and which GPUs it would get.
// They are of one model if possible, and the smallest that will do.
func (c *claim) fits(r room) (gpus []api.GPU, ok bool) {
	if n := int(c.need.gpus); n > 0 {
		if gpus = c.suitable(r.devices); len(gpus) < n {
			return nil, false
		}
		slices.SortStableFunc(gpus, func(a, b api.GPU) int { return cmp.Or(cmp.Compare(a.Memory, b.Memory), cmp.Compare(a.Model, b.Model)) })
		first := 0
		for i := range len(gpus) - n + 1 {
			if gpus[i].Model == gpus[i+n-1].Model {
				first = i
				break
			}
		}
		gpus = gpus[first : first+n]
	}
	return gpus, c.takes(gpus).fits(r.size)
}

// busy says which GPUs c is waiting for on s, or "" if that is not what it
// lacks.
func (c *claim) busy(s *slot, free room) string {
	all, now := c.suitable(s.offer.devices), len(c.suitable(free.devices))
	kind := "GPUs"
	if len(all) < len(s.offer.devices) {
		kind = "suitable GPUs"
	}
	switch {
	case now >= int(c.need.gpus):
		return ""
	case len(all) == 1:
		return "its " + all[0].Model + " is in use"
	case now == 0 && len(all) == 2:
		return "both of its " + kind + " are in use"
	case now == 0:
		return fmt.Sprintf("all %d of its %s are in use", len(all), kind)
	}
	is := "are"
	if now == 1 {
		is = "is"
	}
	return fmt.Sprintf("only %d of its %d %s %s free, while this needs %d", now, len(all), kind, is, c.need.gpus)
}

// limits are a project's quota. Zero means no limit.
type limits struct {
	size
	runs int
}

type placement struct {
	run, node string
	gpus      []api.GPU
}

// board is the outcome of one pass: what to start, and why the rest wait.
type board struct {
	starts  []placement
	waiting map[string]*api.Waiting
	order   []string // Waiting runs, first in line first.

	slots []slot
	free  map[string]room
	held  map[string]*hold // Nodes kept for waiting runs.
}

// hold keeps a node for the runs that are first in line.
type hold struct {
	waiting []claim
	until   time.Time // When they will have room. Zero means unknown.
	spare   room      // What they will leave over then.
}

// inTime reports whether c is sure to be gone before the node is needed.
func (h *hold) inTime(c claim, now time.Time) bool {
	return c.limit > 0 && !h.until.IsZero() && !now.Add(c.limit).After(h.until)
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
	b := &board{waiting: map[string]*api.Waiting{}, slots: slots, free: map[string]room{}, held: map[string]*hold{}}
	var total size
	onNode := map[string][]claim{}
	for _, s := range slots {
		b.free[s.id] = s.offer
		if s.closed == "" {
			total = total.plus(s.offer.size)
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
		b.free[c.node] = b.free[c.node].take(c)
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

	pins := map[string]string{} // Where workspaces that are new come to live.
	full := map[string]bool{}   // Projects with a run waiting for their quota.
	holding := map[bool]bool{}  // Whether a node is held for a run that needs a GPU, and for one that does not.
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
		if c.pin == "" {
			c.pin = pins[c.workspace]
		}
		var chosen, passed *slot
		var possible []*slot
		for i := range slots {
			s, free := &slots[i], b.free[slots[i].id]
			if _, ok := c.fits(s.offer); !ok || s.closed != "" || s.refuses(&c) != nil {
				continue
			}
			possible = append(possible, s)
			gpus, ok := c.fits(free)
			if !ok {
				continue
			}
			if h := b.held[s.id]; h != nil && !h.inTime(c, now) {
				if gpus, ok = c.fits(free.and(h.spare)); !ok {
					passed = s
					continue
				}
			}
			if chosen == nil || b.better(c, s, gpus, chosen, c.devices, total) {
				chosen, c.devices = s, gpus
			}
		}
		switch {
		case chosen != nil:
			if h := b.held[chosen.id]; h != nil && !h.inTime(c, now) {
				h.spare = h.spare.take(c)
			}
			c.node = chosen.id
			if c.workspace != "" {
				pins[c.workspace] = chosen.id
			}
			if c.limit > 0 {
				c.ends = now.Add(c.limit)
			}
			use(c)
			b.starts = append(b.starts, placement{c.id, chosen.id, c.devices})
		case len(possible) == 0:
			wait(c, "%s", b.impossible(c))
		case !holding[c.need.gpus > 0]:
			holding[c.need.gpus > 0] = true
			s, h := b.hold(c, possible, onNode)
			if passed != nil { // It has room, but an earlier run needs that.
				wait(c, "%s", behind(passed))
				continue
			}
			if busy := c.busy(s, b.free[s.id]); busy != "" {
				wait(c, "first in line for a GPU: %s is being kept for this run, and %s", s.name, busy)
			} else {
				need, free := c.against(s, b.free[s.id].size)
				wait(c, "first in line for capacity: needs %s. %s is being kept for it and has %s free so far", need, s.name, free)
			}
			w := b.waiting[c.id]
			w.Node = s.name
			if !h.until.IsZero() {
				w.StartsBy = &h.until
			}
		case passed != nil:
			wait(c, "%s", behind(passed))
		default:
			s := slices.MaxFunc(possible, func(x, y *slot) int { return cmp.Compare(c.reach(b.free[x.id]), c.reach(b.free[y.id])) })
			need, free := c.against(s, b.free[s.id].size)
			busy := c.busy(s, b.free[s.id])
			switch {
			case c.pin != "" && busy != "":
				wait(c, "waiting for a GPU: %s has the workspace %s, and %s", s.name, c.workspaceName, busy)
			case c.pin != "":
				wait(c, "waiting for %s, which has the workspace %s: needs %s, and %s is free", s.name, c.workspaceName, need, free)
			case busy != "":
				wait(c, "waiting for a GPU: the closest is %s, but %s", s.name, busy)
			default:
				wait(c, "waiting for capacity: needs %s. The closest is %s, with %s free", need, s.name, free)
			}
		}
	}
}

func behind(s *slot) string {
	return fmt.Sprintf("waiting behind an earlier run: it would fit on %s, which is being kept for that run", s.name)
}

// better reports whether c should go to x rather than to y, given the GPUs it
// would get there.
func (b *board) better(c claim, x *slot, onX []api.GPU, y *slot, onY []api.GPU, total size) bool {
	freeX, freeY := b.free[x.id], b.free[y.id]
	if c.workspace != "" && c.pin == "" {
		// A new workspace stays where it is made, so take the node that is
		// most likely to have room next time.
		if c.need.gpus == 0 {
			total.gpus, freeX.gpus, freeY.gpus = 0, 0, 0
		}
		return freeX.share(total) > freeY.share(total)
	}
	waste := func(s *slot, gpus []api.GPU, free room) (int64, int) {
		if c.need.gpus > 0 {
			return int64(gpus[len(gpus)-1].Memory), len(free.devices)
		}
		return min(1, int64(len(s.offer.devices))), 0
	}
	sizeX, restX := waste(x, onX, freeX)
	sizeY, restY := waste(y, onY, freeY)
	// The fullest that fits, to keep large gaps open elsewhere.
	return cmp.Or(cmp.Compare(sizeX, sizeY), cmp.Compare(restX, restY), fuller(freeX.size, x, freeY.size, y)) < 0
}

func shareOf(u *usage, total size) float64 {
	if u == nil {
		return 0
	}
	return u.share(total)
}

// fuller compares how much is left on two nodes, relative to their size.
func fuller(freeA size, a *slot, freeB size, b *slot) int {
	left := func(free size, offer room) float64 {
		return float64(free.cpus)/float64(max(1, offer.cpus)) + float64(free.mem)/float64(max(1, offer.mem))
	}
	return cmp.Or(cmp.Compare(left(freeA, a.offer), left(freeB, b.offer)), cmp.Compare(a.name, b.name))
}

// reach is how much of what c needs is free, as a fraction of the scarcest kind.
func (c *claim) reach(free room) float64 {
	need := c.takes(free.devices)
	least := 1.0
	for _, x := range [][2]int64{{free.cpus, need.cpus}, {free.mem, need.mem}, {free.disk, need.disk}, {int64(len(c.suitable(free.devices))), need.gpus}} {
		if x[1] > 0 {
			least = min(least, float64(x[0])/float64(x[1]))
		}
	}
	return least
}

// hold keeps the node where c can start soonest, going by time limits. If none
// can promise a time, it is the one closest to having room. Nothing goes there
// that c would have to wait for, so it only gets closer.
func (b *board) hold(c claim, possible []*slot, onNode map[string][]claim) (best *slot, held *hold) {
	reached := 0.0
	for _, s := range possible {
		h := b.held[s.id]
		if h == nil {
			h = &hold{spare: s.offer}
		}
		have := b.free[s.id]
		for _, first := range h.waiting { // They come before c.
			have = have.take(first)
		}
		runs := slices.Clone(onNode[s.id])
		slices.SortStableFunc(runs, func(a, b claim) int { return a.ends.Compare(b.ends) })
		at, then := time.Time{}, have
		gpus, ok := c.fits(have)
		for _, r := range runs {
			if ok {
				break
			}
			if r.ends.IsZero() {
				continue // It may never end.
			}
			then, at = then.back(r, s), r.ends
			gpus, ok = c.fits(then)
		}
		x := &hold{waiting: append(slices.Clone(h.waiting), c)}
		mine := &x.waiting[len(x.waiting)-1]
		if ok {
			mine.devices = gpus
			x.until, x.spare = at, then.take(*mine)
			if len(h.waiting) > 0 && (h.until.IsZero() || at.IsZero() || h.until.Before(at)) {
				x.until = h.until
			}
		} else {
			// Unknown when. What there is enough of already can be shared.
			if mine.devices = c.suitable(have.devices); len(mine.devices) > int(c.need.gpus) {
				mine.devices = mine.devices[:c.need.gpus]
			}
			need := c.takes(s.offer.devices)
			at, x.spare = time.Time{}, room{size{max(0, have.cpus-need.cpus), max(0, have.mem-need.mem), max(0, have.disk-need.disk), 0}, only(have.devices, mine.devices, false)}
		}
		x.spare = x.spare.and(h.spare)
		reach := c.reach(have)
		sooner := best == nil
		switch {
		case best == nil:
		case at.IsZero() != held.until.IsZero():
			sooner = held.until.IsZero()
		case at.IsZero():
			sooner = reach > reached
		default:
			sooner = at.Before(held.until)
		}
		if sooner {
			best, held, reached = s, x, reach
		}
	}
	b.held[best.id] = held
	return best, held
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
	case q.gpus > 0 && used.gpus+c.need.gpus > q.gpus:
		return say("%d of %s in use, and this needs %d", used.gpus, api.GPUText(int(q.gpus)), c.need.gpus)
	}
	return ""
}

// impossible explains why no open node could take c, even when empty. If one
// that is closed for now could, it says when.
func (b *board) impossible(c claim) string {
	why := b.unfit(c)
	if c.pin != "" { // Then it is about that node already.
		return why
	}
	var first *slot
	for i, s := range b.slots {
		if s.back.IsZero() || first != nil && !s.back.Before(first.back) || s.refuses(&c) != nil {
			continue
		}
		if _, ok := c.fits(s.offer); ok {
			first = &b.slots[i]
		}
	}
	if first == nil {
		return why
	}
	return why + ". " + first.name + " could run it, and " + first.closed
}

func (b *board) unfit(c claim) string {
	open, suited := 0, 0
	var there []api.GPU // On the nodes that take work.
	var no *mismatch    // From a node that is large enough.
	full := ""          // About one that would be, without the workspaces there.
	needs := c.need.String()
	for _, s := range b.slots {
		r, need := s.refuses(&c), c.takes(s.offer.devices)
		if c.pin == s.id {
			why, offer := s.closed, ""
			if why == "" && r != nil {
				if why = r.here; r.gpus {
					why += ". With another workspace it can run elsewhere"
				}
			} else if why == "" {
				why = s.filled(need)
			}
			if why == "" {
				needs, offer = c.against(&s, s.offer.size)
				why = fmt.Sprintf("it offers only %s, and this needs %s", offer, needs)
			}
			return fmt.Sprintf("waiting for %s, which has the workspace %s: %s", s.name, c.workspaceName, why)
		}
		if s.closed != "" {
			continue
		}
		open++
		there = append(there, s.offer.devices...)
		if r != nil && r.gpus {
			continue
		}
		if suited++; need.fits(s.offer.size) {
			no = r
		} else if why := s.filled(need); why != "" && r == nil {
			full = s.name + ", where " + why
		} else if need.disk > s.offer.disk || need.mem > c.need.mem {
			needs, _ = need.against(s.offer.size)
		}
	}
	switch {
	case len(b.slots) == 0:
		return "waiting for a node to join the pool"
	case open == 0:
		return "waiting for a node: none is taking new work right now"
	case suited == 0 && len(there) == 0:
		return "waiting for a node that offers " + c.gpuText() + ": none that takes new work has any to offer"
	case suited == 0:
		return "waiting for a node that offers " + c.gpuText() + ". There is only: " + models(there)
	case full != "":
		return "waiting for disk space. The closest is " + full
	case no == nil:
		return fmt.Sprintf("waiting for a larger node: needs %s, and no available node offers that much", needs)
	}
	return "waiting for a node that " + no.needed
}

// verdicts says, node by node, why c is not running there.
func (b *board) verdicts(c claim) []api.Verdict {
	out := []api.Verdict{}
	for _, s := range b.slots {
		why := ""
		no, need := s.refuses(&c), c.takes(s.offer.devices)
		_, offer := c.against(&s, s.offer.size)
		_, free := c.against(&s, b.free[s.id].size)
		busy := c.busy(&s, b.free[s.id])
		switch {
		case no != nil && (no.gpus || c.pin != "" && c.pin != s.id): // Nothing else about it matters.
			why = no.here
		case s.closed != "":
			why = s.closed
		case no == nil && s.filled(need) != "":
			why = s.filled(need)
		case !need.fits(s.offer.size):
			why = "too small: offers " + offer
		case no != nil:
			why = no.here
		case busy != "":
			why = busy
		case !need.fits(b.free[s.id].size):
			why = free + " free"
		case b.held[s.id] != nil:
			why = "kept for an earlier run"
		default:
			why = "has room"
		}
		out = append(out, api.Verdict{Node: s.name, Why: why})
	}
	return out
}
