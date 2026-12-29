package server

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"compufab/internal/api"
)

// This file applies the scheduler's decisions and deals with nodes that go
// away.

// survey lists every node with its present state, and every run that holds
// capacity.
func (s *Server) survey() ([]api.Node, []run, error) {
	nodes, err := s.store.nodes()
	if err != nil {
		return nil, nil, err
	}
	held, err := s.store.runs(`WHERE r.` + placed + ` ORDER BY r.seq`)
	if err != nil {
		return nil, nil, err
	}
	at := map[string]int{}
	for i := range nodes {
		n := &nodes[i]
		at[n.ID] = i
		n.Draining = n.State == api.NodeDraining
		x := s.session(n.ID)
		var info *api.NodeInfo
		if x != nil {
			info = x.info()
		}
		if info != nil {
			n.Info = *info
			n.Info.GPUs = slices.Clone(info.GPUs) // It gets marks below.
			if more := x.strange.Load(); more != nil {
				held = append(held, *more...)
			}
			if k := x.kept.Load(); k != nil {
				n.WorkspaceDisk, n.Reserved.Disk = k.total, k.total
			}
		}
		switch {
		case info == nil:
			n.State, n.Reason = api.NodeOffline, "not connected"
		case n.Info.Problem != "":
			n.State, n.Reason = api.NodeProblem, n.Info.Problem
		case n.Info.Offer.Paused:
			n.State, n.Reason = api.NodePaused, pausedWhy(n.Info.Offer)
		case n.Draining:
			n.Reason = "taking no new work"
		default:
			n.State = api.NodeReady
		}
	}
	for _, r := range held {
		if i, ok := at[r.nodeID]; ok {
			n := &nodes[i]
			n.ActiveRuns++
			n.Reserved.CPUs = float64(n.Reserved.MilliCPUs()+r.Spec.MilliCPUs()) / 1000
			n.Reserved.Memory += r.Spec.MemoryOn(r.GPUs)
			n.Reserved.Disk += max(0, r.Spec.Disk-s.keeps(n.ID, r.workspaceID)) // What it may add.
			n.Reserved.GPUs += len(r.GPUs)
			for i := range n.Info.GPUs {
				g := &n.Info.GPUs[i]
				g.InUse = g.InUse || has(r.GPUs, g.ID)
			}
		}
	}
	return nodes, held, nil
}

// pausedWhy is why a node's owner lets no new work in. A time is as the clocks
// at that machine show it, since the reader's are not known here.
func pausedWhy(o api.Offer) string {
	if o.Lending == nil || o.Lending.From == nil {
		return "paused by its owner"
	}
	from, where := *o.Lending.From, ""
	_, there := from.Zone()
	if _, here := from.Local().Zone(); here != there {
		where = ", its local time"
	}
	return "its owner lends it again on " + from.Format("Monday at 15:04") + where
}

// slotOf is a node as the scheduler sees it. What its workspaces hold is not
// there for runs, even when these are gone.
func slotOf(n api.Node) slot {
	o := n.Info.Offer
	disk, kept := int64(plenty), int64(0)
	if o.Disk > 0 {
		kept = int64(n.WorkspaceDisk)
		disk = int64(o.Disk) - kept
	}
	usable := slices.DeleteFunc(slices.Clone(n.Info.GPUs), func(g api.GPU) bool { return !g.Usable() })
	var back time.Time
	if o.Lending != nil && o.Lending.From != nil && n.State == api.NodePaused {
		back = *o.Lending.From
	}
	return slot{id: n.ID, name: n.Name, back: back, images: o.Images, shares: o.Shares, closed: n.Reason, old: n.Info.Level < 1, noFiles: n.Info.Level < 2, noLogins: n.Info.Level < 3, noApps: n.Info.NoApps, hours: o.Lending != nil,
		gpus: n.Info.GPUs, noGPUs: n.Info.NoGPUs, kept: kept,
		offer: room{size{o.MilliCPUs(), int64(o.Memory), disk, int64(len(usable))}, usable}}
}

func sizeOf(s api.RunSpec) size {
	return size{s.MilliCPUs(), int64(s.Memory), int64(s.Disk), int64(s.GPUs)}
}

func claimOf(r run, now time.Time) claim {
	c := claim{id: r.ID, project: r.Project, user: r.User, image: r.Spec.Image, app: r.Spec.App != nil, files: r.Spec.Upload != "",
		need: sizeOf(r.Spec), model: r.Spec.GPUModel, each: r.Spec.GPUMemory, limit: time.Duration(r.Spec.TimeLimit)}
	if r.team != "" {
		c.team, c.user = true, ""
	}
	if share, ok := strings.CutPrefix(r.Spec.Workspace, api.SharedPrefix); ok {
		c.share = share
	} else {
		c.workspace, c.workspaceName, c.pin = r.workspaceID, r.Spec.Workspace, r.workspaceNode
	}
	if r.State != api.Queued {
		c.node, c.devices = r.nodeID, r.GPUs
		if c.limit > 0 {
			began := now
			if r.StartedAt != nil {
				began = *r.StartedAt
			}
			if c.ends = began.Add(c.limit + 15*time.Second); c.ends.Before(now) { // It gets a moment to exit.
				c.ends = now.Add(15 * time.Second)
			}
		}
	}
	return c
}

// claimOf also looks up what the run's workspace holds at this moment.
func (s *Server) claimOf(r run, now time.Time) claim {
	c := claimOf(r, now)
	c.login = s.loginFor(r.Project, r.Spec.Image) != nil
	if c.workspace != "" {
		c.there = int64(s.keeps(c.pin, c.workspace))
	}
	return c
}

// place starts whatever can start. It is safe to call at any time.
func (s *Server) place() {
	s.placing.Lock()
	defer s.placing.Unlock()
	if err := s.tryPlace(); err != nil && s.ctx.Err() == nil {
		s.log.Error("placing runs", "error", err)
	}
}

func (s *Server) tryPlace() error {
	nodes, held, err := s.survey()
	if err != nil {
		return err
	}
	queue, err := s.store.runs(`WHERE r.state = 'queued' ORDER BY r.seq`)
	if err != nil {
		return err
	}
	quotas, err := s.store.quotas()
	if err != nil {
		return err
	}
	now := time.Now()
	var slots []slot
	for _, n := range nodes {
		slots = append(slots, slotOf(n))
	}
	var active, waiting []claim
	inQueue := map[string]run{}
	for _, r := range held {
		active = append(active, s.claimOf(r, now))
	}
	for _, r := range queue {
		inQueue[r.ID] = r
		waiting = append(waiting, s.claimOf(r, now))
	}
	b := schedule(now, slots, active, waiting, quotas)
	for _, p := range b.starts {
		if err := s.store.assign(p.run, p.node, p.gpus); errors.Is(err, errNotFound) {
			continue // It was cancelled a moment ago, or the node was removed.
		} else if err != nil {
			return err
		}
		s.tally.placed(inQueue[p.run], time.Now())
		s.log.Info("assigned", "run", p.run, "node", p.node)
		if x := s.session(p.node); x != nil {
			x.nudge()
		}
	}
	s.board.Store(b)
	return nil
}

// impossibleNow explains why no node in the pool could ever run x, or returns
// "" if one could. Nodes that are away or closed count, since they may come
// back.
func (s *Server) impossibleNow(x run, quota api.Quota) (string, error) {
	c := claimOf(x, time.Now())
	c.login = s.loginFor(x.Project, x.Spec.Image) != nil
	if quota.CPUs > 0 && x.Spec.CPUs > quota.CPUs || quota.Memory > 0 && x.Spec.Memory > quota.Memory {
		return fmt.Sprintf("this needs %s, more than the project may ever use at once", c.need), nil
	}
	if quota.GPUs > 0 && x.Spec.GPUs > quota.GPUs {
		return fmt.Sprintf("this needs %s, and the project may use only %d at once", api.GPUText(x.Spec.GPUs), quota.GPUs), nil
	}
	nodes, err := s.store.nodes()
	if err != nil || len(nodes) == 0 {
		return "", err
	}
	var there []api.GPU // Those that the owners offer.
	var noGPUs []string // Why some cannot be offered.
	suited := false     // Whether some node has the GPUs.
	need, largest := c.need, size{}
	var no *mismatch // From a node that is large enough.
	for _, n := range nodes {
		if x := s.session(n.ID); x != nil && x.info() != nil {
			n.Info = *x.info()
		}
		sl := slotOf(n)
		if n.Info.CPUs == 0 { // It has not told us yet.
			return "", nil
		}
		// A GPU that is in trouble may come back too.
		sl.offer.devices = slices.DeleteFunc(slices.Clone(n.Info.GPUs), func(g api.GPU) bool { return g.Kept })
		there = append(there, sl.offer.devices...)
		if n.Info.NoGPUs != "" {
			noGPUs = append(noGPUs, n.Name+" cannot offer its GPUs: "+n.Info.NoGPUs)
		}
		why, needs := sl.refuses(&c), c.takes(sl.offer.devices)
		if c.pin == n.ID {
			if why == nil && needs.fits(sl.offer.size) {
				return "", nil
			}
			need, offer := needs.against(sl.offer.size)
			text := fmt.Sprintf("this needs %s, and %s, which has the workspace %s, offers only %s", need, n.Name, c.workspaceName, offer)
			if why != nil {
				text = fmt.Sprintf("the machine %s has the workspace %s, but %s", n.Name, c.workspaceName, why.here)
			}
			x.workspaceNode = ""
			if other, err := s.impossibleNow(x, quota); err != nil || other != "" {
				return text, err
			}
			return text + ". With another workspace it can run elsewhere", nil
		}
		if why != nil && why.gpus {
			continue
		}
		if suited = true; needs.fits(sl.offer.size) {
			if no = why; why == nil {
				return "", nil
			}
		}
		if sl.offer.cpus > largest.cpus || sl.offer.cpus == largest.cpus && sl.offer.disk > largest.disk {
			largest, need = sl.offer.size, needs
		}
	}
	if !suited && len(there) == 0 {
		return strings.Join(append([]string{"no machine in the pool offers a GPU"}, noGPUs...), "; "), nil
	} else if !suited {
		return fmt.Sprintf("no machine in the pool offers %s. There is only: %s", c.gpuText(), models(there)), nil
	}
	if no != nil {
		text := "no machine that is large enough " + no.needed
		if no.why != "" {
			text += ". " + no.why
		}
		return text, nil
	}
	needText, most := need.against(largest)
	return fmt.Sprintf("this needs %s, and no machine in the pool offers that much. The largest offers %s", needText, most), nil
}

// goneSince returns when a node was last connected, or nil if it is now. The
// clock starts anew when the server starts, because the server itself may
// have been the one that was away.
func (s *Server) goneSince(nodeID string) *time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x := s.sessions[nodeID]; x != nil && x.info() != nil {
		return nil
	}
	if at, ok := s.gone[nodeID]; ok {
		return &at
	}
	return &s.began
}

// watchNodes gives up on nodes that stay away, for the runs that allow it.
func (s *Server) watchNodes() {
	for {
		select {
		case <-time.After(s.lostAfter / 20):
		case <-s.ctx.Done():
			return
		}
		held, err := s.store.runs(`WHERE r.` + placed)
		if err != nil {
			s.log.Error("looking for lost nodes", "error", err)
			continue
		}
		lost := map[string]string{}
		for _, r := range held {
			if at := s.goneSince(r.nodeID); at != nil && time.Since(*at) > s.lostAfter && r.mayRerun() {
				lost[r.nodeID] = r.Node
			}
		}
		for id, name := range lost {
			s.log.Warn("giving up on a node; starting its rerunnable work elsewhere", "node", id)
			n, err := s.store.requeueNode(id, "node "+name+" did not come back")
			if err != nil {
				s.log.Error("requeueing", "node", id, "error", err)
			}
			s.tally.again(n)
		}
		if len(lost) > 0 {
			s.place()
		}
	}
}

// view adds what depends on the present moment.
func (s *Server) view(x run) api.Run {
	switch {
	case x.State == api.Queued:
		x.Node, x.GPUs, x.GPUUse = "", nil, nil
		before := x.Reason
		x.Waiting = &api.Waiting{Summary: "waiting to be scheduled"}
		if b := s.board.Load(); b != nil && b.waiting[x.ID] != nil {
			w := *b.waiting[x.ID]
			x.Waiting = &w
		}
		x.Reason = x.Waiting.Summary
		if before != "" {
			x.Reason = before + ", so it will start again: " + x.Reason
		} else if x.losses > 0 {
			x.Reason = "its node was lost, so it will start again: " + x.Reason
		}
	case x.State.Final():
		if x.Sent != nil {
			x.Sent.DeletedAt = x.outputsGone
		}
		if x.State == api.Cancelled && x.Reason == "" {
			x.Reason = x.stopReason
		}
		if !x.outputsDone {
			x.Outputs = &api.Outputs{State: "pending"}
			if !s.online(x.nodeID) {
				x.Outputs.Note = "its node is not connected"
			}
			break
		}
		keep, since := s.keep.Load(), cmp.Or(x.savedAt, x.FinishedAt)
		if x.LogDeletedAt == nil && x.logsDone && x.Attempt > 0 {
			x.LogUntil = deadline(since, keep.LogDays)
		}
		if o := x.Outputs; o != nil && x.outputsGone != nil {
			o.State, o.DeletedAt = "deleted", x.outputsGone
		} else if o != nil && o.Files > 0 {
			o.Until = deadline(since, keep.OutputDays)
		}
		if x.Sent != nil && x.outputsGone == nil {
			x.Sent.Until = deadline(since, keep.OutputDays)
		}
	default:
		if y := s.session(x.nodeID); y != nil {
			st := y.status(api.AssignmentID(x.ID, x.Attempt))
			x.GPUUse, x.Use = st.GPU, st.Use
			if n := y.info(); n != nil && n.Offer.Lending != nil {
				x.StopsAt = n.Offer.Lending.StopsAt
			}
		}
		at := s.goneSince(x.nodeID)
		switch {
		case at != nil:
			x.State, x.Reason = api.Unreachable, "its node is not connected; the run may still be going"
			if x.mayRerun() {
				x.Reason += fmt.Sprintf(". It will start again elsewhere if the node stays away until %s", at.Add(s.lostAfter).UTC().Format("15:04 MST"))
			}
		case x.stopRequested:
			x.State, x.Reason, x.StopsAt = api.Stopping, x.stopReason, nil
		case x.Spec.App != nil && x.State == api.Running:
			x.App = &api.AppStatus{Ready: x.readyAt != nil, ReadyAt: x.readyAt}
			if at := s.stopsAt(x); at != nil && time.Until(*at) < warning(time.Duration(x.Spec.App.IdleAfter)) {
				x.App.StopsAt = at
			}
		}
	}
	return x.Run
}

// explain adds the node-by-node reasons to a queued run.
func (s *Server) explain(x run) api.Run {
	v := s.view(x)
	if b := s.board.Load(); v.Waiting != nil && b != nil {
		v.Waiting.Nodes = b.verdicts(s.claimOf(x, time.Now()))
	}
	return v
}

func sameInfo(a, b *api.NodeInfo) bool { return a != nil && b != nil && reflect.DeepEqual(*a, *b) }

// pool sums up what the ready nodes have.
func (s *Server) pool() (api.Pool, error) {
	nodes, _, err := s.survey()
	if err != nil {
		return api.Pool{}, err
	}
	p := api.Pool{Nodes: len(nodes)}
	disk := true // Whether every node has measured its own.
	var offered, reserved, largest size
	freeGPUs := int64(0)
	for _, n := range nodes {
		if n.State != api.NodeReady {
			continue
		}
		p.Ready++
		offer, used := slotOf(n).offer.size, size{n.Reserved.MilliCPUs(), int64(n.Reserved.Memory), int64(n.Reserved.Disk), int64(n.Reserved.GPUs)}
		if n.Info.Offer.Disk == 0 {
			offer.disk, disk = 0, false
		} else {
			offer.disk = int64(n.Info.Offer.Disk) // Workspaces are part of what is used.
		}
		offered, reserved = offered.plus(offer), reserved.plus(used)
		free := offer.minus(used)
		free.gpus = 0 // A run may still hold one that is not on offer any more.
		for _, g := range n.Info.GPUs {
			if g.Usable() && !g.InUse {
				free.gpus++
			}
		}
		freeGPUs += free.gpus
		if free.cpus > largest.cpus || free.cpus == largest.cpus && free.mem > largest.mem {
			largest, p.LargestNode = free, n.Name
		}
	}
	amount := func(a size) api.Amount {
		out := api.Amount{CPUs: float64(max(0, a.cpus)) / 1000, Memory: api.Bytes(max(0, a.mem)), Disk: api.Bytes(max(0, a.disk)), GPUs: int(a.gpus)}
		if !disk {
			out.Disk = 0
		}
		return out
	}
	p.Offered, p.Reserved, p.Free, p.Largest = amount(offered), amount(reserved), amount(offered.minus(reserved)), amount(largest)
	p.Free.GPUs = int(freeGPUs)
	return p, s.store.db.QueryRow(`SELECT count(*) FROM runs WHERE state = 'queued'`).Scan(&p.Queued)
}
