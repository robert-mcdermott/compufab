package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
	"compufab/internal/pki"
)

// This file knows how much the workspaces on this machine hold. They count
// towards the disk space its owner offers, also while no run uses them.
//
// The runtime can only measure all volumes at once, which can take long. So
// runs share one measurement, and nothing is measured while nothing changes.

type volumes struct {
	busy  chan struct{} // Holds one token.
	last  map[string]int64
	began time.Time // When the last measurement did.
	until time.Time // How long it is good enough for running containers.

	look chan struct{} // Asks for a new one.

	// The lock of Manager covers these.
	kept   map[string]api.Bytes // What each workspace holds. Nil if that was never measured.
	unsure map[string]time.Time // Those that a run could write to until then, so kept is only the most it can be.
}

func (m *Manager) keptPath() string { return filepath.Join(filepath.Dir(m.dir), "workspaces.json") }

// loadKept starts with what was measured before the agent restarted.
// Otherwise runs that wait for disk space would start at that moment.
func (m *Manager) loadKept() {
	m.volumes = volumes{busy: make(chan struct{}, 1), look: make(chan struct{}, 1), unsure: map[string]time.Time{}}
	if data, err := os.ReadFile(m.keptPath()); err == nil {
		json.Unmarshal(data, &m.volumes.kept) // Without it, only the first moments are less exact.
	}
	m.measureSoon()
}

// setKept needs the lock.
func (m *Manager) setKept(kept map[string]api.Bytes) {
	if m.volumes.kept != nil && maps.Equal(kept, m.volumes.kept) {
		return
	}
	m.volumes.kept = kept
	data, err := json.Marshal(kept)
	if err == nil {
		err = pki.WriteFile(m.keptPath(), data)
	}
	if err != nil {
		m.log.Warn("saving the sizes of workspaces", "error", err)
	}
	m.announce()
}

// released notes that a run is done with a workspace. Until that has been
// measured, it counts as large as the run was allowed to make it. It needs the
// lock.
func (m *Manager) released(spec api.Assignment) {
	kept := maps.Clone(m.volumes.kept)
	if kept == nil {
		kept = map[string]api.Bytes{}
	}
	kept[spec.Volume] = max(kept[spec.Volume], spec.Disk)
	m.volumes.unsure[spec.Volume] = time.Now()
	m.setKept(kept)
	m.measureSoon()
}

func (m *Manager) measureSoon() {
	select {
	case m.volumes.look <- struct{}{}:
	default:
	}
}

// watchVolumes measures whenever something has changed.
func (m *Manager) watchVolumes() {
	for {
		select {
		case <-m.volumes.look:
		case <-m.ctx.Done():
			return
		}
		now := time.Now()
		for wait := time.Second; ; wait = min(2*wait, time.Minute) {
			_, err := m.volumeSizes(m.ctx, now)
			if err == nil || m.ctx.Err() != nil {
				break
			}
			m.log.Warn("measuring workspaces, will try again", "error", err)
			select {
			case <-time.After(wait):
			case <-m.ctx.Done():
			}
		}
	}
}

// volumeSizes is what all volumes hold, as measured after a moment or, if that
// is zero, a short while ago.
func (m *Manager) volumeSizes(ctx context.Context, after time.Time) (map[string]int64, error) {
	v := &m.volumes
	select {
	case v.busy <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-v.busy }()
	if after.IsZero() && time.Now().Before(v.until) || !after.IsZero() && v.began.After(after) {
		return v.last, nil
	}
	began := time.Now()
	got, err := m.rt.VolumeSizes(ctx)
	if err != nil {
		return nil, err
	}
	ours, err := m.rt.Volumes(ctx, nodeLabel+"="+m.nodeID) // Others may use the same engine.
	if err != nil {
		return nil, err
	}
	v.last, v.began, v.until = got, began, time.Now().Add(max(measureEvery/2, 20*time.Since(began)))

	m.mu.Lock()
	defer m.mu.Unlock()
	kept := map[string]api.Bytes{}
	for _, name := range ours {
		if n := got[name]; n > 0 {
			kept[name] = api.Bytes((n + 1<<20 - 1) >> 20 << 20) // Small changes are not worth a report.
		}
	}
	for name, at := range v.unsure {
		if began.After(at) {
			delete(v.unsure, name)
		} else {
			kept[name] = max(kept[name], v.kept[name])
		}
	}
	m.setKept(kept)
	return got, nil
}

// diskKept is what all workspaces hold, and whether that has been measured
// since they last changed.
func (m *Manager) diskKept() (n api.Bytes, sure bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.volumes.kept {
		n += x
	}
	return n, m.volumes.kept != nil && len(m.volumes.unsure) == 0
}

// diskWith is what all workspaces hold and unfinished runs may still write,
// with one more run, and how much of it that one adds. It needs the lock.
func (m *Manager) diskWith(spec *api.Assignment) (all, more api.Bytes) {
	adds := func(s *api.Assignment) api.Bytes { return max(0, s.Disk-m.volumes.kept[s.Volume]) }
	for _, x := range m.volumes.kept {
		all += x
	}
	for _, r := range m.runs {
		if !r.rec.State.Final() {
			all += adds(&r.rec.Spec)
		}
	}
	more = adds(spec)
	return all + more, more
}

// RemoveVolume deletes a workspace from this machine.
func (m *Manager) RemoveVolume(ctx context.Context, name string) error {
	if !volumeName.MatchString(name) {
		return errors.New("bad volume name")
	}
	err := m.rt.RemoveVolume(ctx, name)
	if container.Conflict(err) {
		return errBusy
	} else if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.volumes.kept[name]; ok {
		kept := maps.Clone(m.volumes.kept)
		delete(kept, name)
		m.setKept(kept)
	}
	delete(m.volumes.unsure, name)
	m.measureSoon() // One that has already begun may have seen it.
	return nil
}
