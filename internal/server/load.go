package server

import (
	"cmp"
	"database/sql"
	"net/http"
	"path"
	"slices"
	"time"

	"compufab/internal/api"
)

// This file shows who holds what, and keeps track of how the pool is used.

// listNodes shows every machine and what is reserved there. Everybody may see
// how much that is, but not whose runs they are.
func (s *Server) listNodes(w http.ResponseWriter, r *http.Request, u user) error {
	nodes, held, err := s.survey()
	if err != nil {
		return err
	}
	at := map[string]*api.Node{}
	for i := range nodes {
		at[nodes[i].ID] = &nodes[i]
	}
	for _, x := range held {
		if n := at[x.nodeID]; n != nil {
			h := s.holdOf(x)
			if h.Mine = x.User == u.Name && x.team == ""; !h.Mine && u.Role != api.Admin {
				h.Run, h.Name, h.User, h.TeamApp = "", "", "", ""
			}
			if x.stranger { // There is nothing more to show.
				h.Run = ""
			}
			n.Holds = append(n.Holds, h)
		}
	}
	return send(w, 200, nodes)
}

func nameOf(x run) string { return cmp.Or(x.Spec.Name, path.Base(x.Spec.Image)) }

func (s *Server) holdOf(x run) api.Hold {
	h := api.Hold{Run: x.ID, Name: nameOf(x), User: x.User, State: s.view(x).State,
		Amount: api.Amount{CPUs: x.Spec.CPUs, Memory: x.Spec.MemoryOn(x.GPUs), Disk: x.Spec.Disk, GPUs: len(x.GPUs)}}
	if x.team != "" {
		h.User, h.TeamApp = "", x.team
	}
	shared := false
	for _, g := range x.GPUs {
		h.Devices, shared = append(h.Devices, g.ID), shared || g.SharesMemory
	}
	y := s.session(x.nodeID)
	if y == nil {
		return h
	}
	st := y.status(api.AssignmentID(x.ID, x.Attempt))
	if st.Use != nil {
		use := *st.Use
		if shared && st.GPU != nil { // It is reserved there too.
			use.Memory += st.GPU.Memory
		}
		h.Use = &use
	}
	if st.GPU != nil {
		h.GPUPercent = &st.GPU.Percent
	}
	return h
}

// load is how the pool is used now. Like the pool itself, it counts only
// machines that are ready.
func (s *Server) load(now time.Time) (api.Load, error) {
	sum := api.Load{At: now.UTC()}
	nodes, held, err := s.survey()
	if err != nil {
		return sum, err
	}
	loads := s.loadsOf(nodes, held)
	for _, n := range nodes { // In the same order each time, since fractions do not add up exactly.
		l := loads[n.ID]
		for to, x := range map[*api.Share]api.Share{&sum.Offered: l.Offered, &sum.Reserved: l.Reserved, &sum.Used: l.Used} {
			to.CPUs += x.CPUs
			to.Memory += x.Memory
			to.GPUs += x.GPUs
		}
	}
	return sum, nil
}

// loadsOf is the same for each machine that is ready, by its ID.
func (s *Server) loadsOf(nodes []api.Node, held []run) map[string]api.Load {
	loads := map[string]api.Load{}
	for _, n := range nodes {
		if n.State == api.NodeReady {
			offer := slotOf(n).offer
			loads[n.ID] = api.Load{Offered: api.Share{CPUs: float64(offer.cpus) / 1000, Memory: api.Bytes(offer.mem), GPUs: float64(offer.gpus)}}
		}
	}
	for _, x := range held {
		l, ready := loads[x.nodeID]
		if !ready {
			continue
		}
		h := s.holdOf(x)
		l.Reserved.CPUs += h.CPUs
		l.Reserved.Memory += h.Memory
		l.Reserved.GPUs += float64(h.GPUs)
		if h.Use != nil { // It can go over for a moment, which would only confuse.
			l.Used.CPUs += min(h.Use.CPUs, h.CPUs)
			l.Used.Memory += min(h.Use.Memory, h.Memory)
		}
		if h.GPUPercent != nil {
			l.Used.GPUs += float64(*h.GPUPercent*h.GPUs) / 100
		}
		loads[x.nodeID] = l
	}
	return loads
}

// The history has one entry for each stretch of this length, and goes back this
// far. An entry is the average of what was seen once a minute.
const (
	loadEvery = 10 * time.Minute
	loadKept  = 24 * time.Hour
)

func (s *Server) watchLoad() {
	for {
		select {
		case <-time.After(time.Minute): // Not at once, since machines need a moment to come back after a restart.
		case <-s.ctx.Done():
			return
		}
		l, err := s.load(time.Now())
		if err == nil {
			err = s.store.addLoad(l)
		}
		if err != nil && s.ctx.Err() == nil {
			s.log.Error("keeping track of the load", "error", err)
		}
	}
}

func (s *Server) loadHistory(w http.ResponseWriter, r *http.Request, u user) error {
	now := time.Now()
	l, err := s.load(now)
	if err != nil {
		return err
	}
	points, err := s.store.loads(now.Add(-loadKept))
	if err != nil {
		return err
	}
	return send(w, 200, api.LoadHistory{Now: l, Every: api.Duration(loadEvery), Points: points})
}

// listEvents tells what happened in the last day, newest first. Everybody sees
// what happens to machines, and to the runs that they may see.
func (s *Server) listEvents(w http.ResponseWriter, r *http.Request, u user) error {
	const most = 20
	since := time.Now().Add(-loadKept)
	runs, err := s.store.runs(`WHERE (? OR u.name = ? AND r.team_app IS NULL) AND (r.started_at >= ? OR r.finished_at >= ?)
		ORDER BY max(coalesce(r.started_at, 0), coalesce(r.finished_at, 0)) DESC LIMIT ?`, u.Role == api.Admin, u.Name, millis(since), millis(since), most)
	if err != nil {
		return err
	}
	out, err := s.store.nodeEvents(since, most)
	if err != nil {
		return err
	}
	for _, x := range runs {
		e := api.Event{Run: x.ID, Name: nameOf(x), User: x.User, Node: x.Node, TeamApp: x.team}
		if x.team != "" {
			e.User = ""
		}
		if x.State.Final() && x.FinishedAt != nil {
			end := e
			end.At, end.What, end.StartedAt = *x.FinishedAt, string(x.State), x.StartedAt
			out = append(out, end)
		}
		if x.StartedAt != nil && x.StartedAt.After(since) {
			e.At, e.What = *x.StartedAt, "started"
			out = append(out, e)
		}
	}
	nodes, err := s.store.nodes()
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if at := s.goneSince(n.ID); at != nil && n.LastSeenAt != nil && n.LastSeenAt.After(since) {
			out = append(out, api.Event{At: *n.LastSeenAt, What: "lost", Node: n.Name})
		}
	}
	slices.SortStableFunc(out, func(a, b api.Event) int { return b.At.Compare(a.At) })
	return send(w, 200, out[:min(len(out), most)])
}

// nodeEvents returns what administrators did with machines, newest first.
func (s *Store) nodeEvents(since time.Time, most int) ([]api.Event, error) {
	rows, err := s.db.Query(`SELECT at, action, target FROM audit WHERE at >= ? AND action IN ('node.join', 'node.drain', 'node.resume', 'node.remove')
		ORDER BY at DESC, seq DESC LIMIT ?`, millis(since), most)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.Event{}
	for rows.Next() {
		var e api.Event
		var at int64
		if err := rows.Scan(&at, &e.What, &e.Node); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at).UTC()
		e.What = map[string]string{"node.join": "joined", "node.drain": "drained", "node.resume": "resumed", "node.remove": "removed"}[e.What]
		out = append(out, e)
	}
	return out, rows.Err()
}

// addLoad adds a measurement to its stretch of time, and forgets old ones.
func (s *Store) addLoad(l api.Load) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO load VALUES(?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(at) DO UPDATE SET samples = samples + 1,
			offered_cpus = offered_cpus + excluded.offered_cpus, offered_memory = offered_memory + excluded.offered_memory, offered_gpus = offered_gpus + excluded.offered_gpus,
			reserved_cpus = reserved_cpus + excluded.reserved_cpus, reserved_memory = reserved_memory + excluded.reserved_memory, reserved_gpus = reserved_gpus + excluded.reserved_gpus,
			used_cpus = used_cpus + excluded.used_cpus, used_memory = used_memory + excluded.used_memory, used_gpus = used_gpus + excluded.used_gpus`,
			millis(l.At.Truncate(loadEvery)), l.Offered.CPUs, float64(l.Offered.Memory), l.Offered.GPUs,
			l.Reserved.CPUs, float64(l.Reserved.Memory), l.Reserved.GPUs, l.Used.CPUs, float64(l.Used.Memory), l.Used.GPUs); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM load WHERE at < ?`, millis(l.At.Add(-loadKept-loadEvery)))
		return err
	})
}

// loads returns the history since a moment, oldest first.
func (s *Store) loads(since time.Time) ([]api.Load, error) {
	rows, err := s.db.Query(`SELECT at, offered_cpus/samples, offered_memory/samples, offered_gpus/samples,
		reserved_cpus/samples, reserved_memory/samples, reserved_gpus/samples, used_cpus/samples, used_memory/samples, used_gpus/samples
		FROM load WHERE at >= ? ORDER BY at`, millis(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.Load{}
	for rows.Next() {
		var l api.Load
		var at int64
		var offered, reserved, used float64 // Memory.
		if err := rows.Scan(&at, &l.Offered.CPUs, &offered, &l.Offered.GPUs, &l.Reserved.CPUs, &reserved, &l.Reserved.GPUs, &l.Used.CPUs, &used, &l.Used.GPUs); err != nil {
			return nil, err
		}
		l.At = time.UnixMilli(at).UTC()
		l.Offered.Memory, l.Reserved.Memory, l.Used.Memory = api.Bytes(offered), api.Bytes(reserved), api.Bytes(used)
		out = append(out, l)
	}
	return out, rows.Err()
}
