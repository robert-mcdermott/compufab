package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
)

// This file finds the machine's GPUs and measures what runs do with them.

// NvidiaSMI asks NVIDIA's driver about its GPUs. It uses the driver's own
// program, because using the driver's library would need a cfab with shared
// libraries.
func NvidiaSMI(ctx context.Context, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, "nvidia-smi", args...).Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, ErrNoDriver
	}
	return out, err
}

// ErrNoDriver is NvidiaSMI's answer on a machine without NVIDIA's driver.
var ErrNoDriver = errors.New("no NVIDIA driver")

// What to ask the driver: everything as XML, and what is not in there, how busy
// the GPUs were on average.
var (
	askAll     = []string{"-q", "-x"}
	askAverage = []string{"-q", "-d", "UTILIZATION"}
)

// gpuState is one GPU at one moment.
type gpuState struct {
	api.GPU
	bus     string
	percent int
	average busy
	used    api.Bytes         // Of its own memory.
	procs   map[int]api.Bytes // What each process uses on it, by process ID.
}

// busy is how busy a GPU was in a certain time until now, from what the driver
// noted several times a second.
type busy struct {
	percent int
	during  time.Duration // 0 if the driver does not say.
}

// parseAverages reads the driver's answer to askAverage. It has a part for each
// GPU, which begins with its place on the bus.
func parseAverages(data []byte) map[string]busy {
	out := map[string]busy{}
	var bus, part string
	for line := range strings.Lines(string(data)) {
		line = strings.TrimRight(line, "\r\n")
		name, value, isValue := strings.Cut(line, " : ")
		switch name, b := strings.TrimSpace(name), out[bus]; {
		case strings.HasPrefix(line, "GPU "):
			bus, part = strings.TrimSpace(line[len("GPU "):]), ""
		case !isValue:
			part = name
		case part != "GPU Utilization Samples":
		case name == "Duration":
			if s, err := strconv.ParseFloat(strings.TrimSuffix(value, " sec"), 64); err == nil && s > 0 && s < 1e6 { // Some drivers count wrong.
				b.during = time.Duration(s * float64(time.Second))
				out[bus] = b
			}
		case name == "Avg":
			var err error
			if b.percent, err = strconv.Atoi(strings.TrimSuffix(value, " %")); err != nil {
				b.during = 0
			}
			out[bus] = b
		}
	}
	return out
}

func parseSMI(data []byte) ([]gpuState, error) {
	var log struct {
		GPUs []struct {
			Bus       string `xml:"id,attr"`
			Name      string `xml:"product_name"`
			UUID      string `xml:"uuid"`
			MIG       string `xml:"mig_mode>current_mig"`
			Recovery  string `xml:"gpu_recovery_action"`
			Failed    string `xml:"remapped_rows>remapped_row_failure"`
			Mode      string `xml:"compute_mode"`
			Total     string `xml:"fb_memory_usage>total"`
			Used      string `xml:"fb_memory_usage>used"`
			Percent   string `xml:"utilization>gpu_util"`
			Processes []struct {
				PID  int    `xml:"pid"`
				Used string `xml:"used_memory"`
			} `xml:"processes>process_info"`
		} `xml:"gpu"`
	}
	if err := xml.Unmarshal(data, &log); err != nil {
		return nil, fmt.Errorf("nvidia-smi gave an answer that makes no sense: %w", err)
	}
	size := func(s string) (api.Bytes, bool) {
		b, err := api.ParseBytes(s)
		return b, err == nil
	}
	// A value that a GPU does not have. One that merely cannot be read is
	// called something else, such as "Unknown Error".
	none := func(s string) bool {
		s = strings.Trim(s, "[]")
		return s == "" || s == "N/A" || s == "Not Supported"
	}
	var out []gpuState
	for _, x := range log.GPUs {
		g := gpuState{GPU: api.GPU{ID: x.UUID, Model: strings.TrimPrefix(x.Name, "NVIDIA ")}, bus: x.Bus, procs: map[int]api.Bytes{}}
		memory, known := size(x.Total)
		g.Memory, g.SharesMemory = memory, none(x.Total)
		switch {
		case !strings.HasPrefix(x.UUID, "GPU-"), !known && !g.SharesMemory:
			g.Problem = "its driver cannot read its state"
		case !none(x.Recovery) && x.Recovery != "None":
			g.Problem = "its driver says that it needs this first: " + strings.ToLower(x.Recovery)
		case x.Failed == "Yes":
			g.Problem = "its memory is failing"
		case x.MIG == "Enabled":
			g.Problem = "it is divided into parts (MIG), which is not supported yet"
		case x.Mode == "Prohibited":
			g.Problem = "its compute mode does not allow work"
		}
		g.percent, _ = strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(x.Percent, "%")))
		g.used, _ = size(x.Used)
		for _, p := range x.Processes {
			used, _ := size(p.Used)
			g.procs[p.PID] += used
		}
		out = append(out, g)
	}
	return out, nil
}

// gpuWatch asks the driver on behalf of everyone here. A driver can hang, so
// it never asks again before it has an answer.
type gpuWatch struct {
	query func(context.Context, ...string) ([]byte, error)

	mu     sync.Mutex
	asking chan struct{} // Closed once the question under way is answered.
	at     time.Time     // When the last answer came, and how long it took.
	took   time.Duration
	last   []gpuState
	err    error

	found   []api.GPU         // The last inventory that went well.
	failing time.Time         // Since when it has not.
	cdi     map[string]string // What the container runtime calls each GPU.
	grace   time.Duration     // How long the driver may fail before that counts.
}

// read returns the state of the GPUs, not older than maxAge.
func (w *gpuWatch) read(ctx context.Context, maxAge time.Duration) ([]gpuState, error) {
	w.mu.Lock()
	if !w.at.IsZero() && time.Since(w.at) <= maxAge {
		defer w.mu.Unlock()
		return w.last, w.err
	}
	if w.asking == nil {
		w.asking = make(chan struct{})
		go w.ask()
	}
	asking := w.asking
	w.mu.Unlock()
	select {
	case <-asking:
	case <-ctx.Done():
		return nil, errors.New("nvidia-smi takes too long")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last, w.err
}

func (w *gpuWatch) ask() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	began := time.Now()
	var averages []byte
	var both sync.WaitGroup
	both.Go(func() { averages, _ = w.query(ctx, askAverage...) }) // Not afterwards, since GPUs that sleep would have to wake up twice.
	data, err := w.query(ctx, askAll...)
	both.Wait()
	var state []gpuState
	if err == nil || len(data) > 0 && !errors.Is(err, ErrNoDriver) {
		// It may report trouble with one GPU and still describe all of them.
		if found, bad := parseSMI(data); bad == nil && len(found) > 0 {
			state, err = found, nil
			for bus, b := range parseAverages(averages) {
				if i := slices.IndexFunc(state, func(g gpuState) bool { return g.bus == bus }); i >= 0 {
					state[i].average = b
				}
			}
		} else if err == nil {
			err = bad
		} else if line, _, _ := bytes.Cut(bytes.TrimSpace(data), []byte("\n")); line != nil && line[0] != '<' {
			err = errors.New(string(line[:min(len(line), 200)]))
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last, w.err, w.at, w.took = state, err, time.Now(), time.Since(began)
	close(w.asking)
	w.asking = nil
}

// inventory lists the machine's GPUs. If it has some but none can be offered,
// it says why.
func (w *gpuWatch) inventory(ctx context.Context, info container.Info) (gpus []api.GPU, why string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	w.mu.Lock()
	age := max(30*time.Second, 20*w.took) // Asking wakes GPUs up that are asleep, which can take seconds.
	if w.err != nil {
		age = 0
	}
	w.mu.Unlock()
	state, err := w.read(ctx, age)
	w.mu.Lock()
	defer w.mu.Unlock()
	if errors.Is(err, ErrNoDriver) {
		if w.found = nil; hasNvidia() {
			return nil, "it has an NVIDIA GPU, but not its driver"
		}
		return nil, ""
	} else if err != nil {
		if w.failing.IsZero() {
			w.failing = time.Now()
		}
		if len(w.found) > 0 && time.Since(w.failing) < w.grace {
			return w.found, "" // It may only be busy.
		}
		return nil, "its NVIDIA driver does not answer: " + err.Error()
	}
	names, why := cdiNames(info, state)
	for _, g := range state {
		if g.Problem == "" && names[g.ID] == "" && why == "" {
			g.Problem = "the container runtime does not know it; the NVIDIA Container Toolkit has to describe it anew"
		}
		gpus = append(gpus, g.GPU)
	}
	if why != "" {
		gpus = nil
	}
	w.found, w.failing, w.cdi = gpus, time.Time{}, names
	return gpus, why
}

// name is what the container runtime calls a GPU.
func (w *gpuWatch) name(id string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cdi[id]
}

// hasNvidia looks for NVIDIA's display controllers among the machine's
// devices.
var hasNvidia = func() bool {
	found, _ := filepath.Glob("/sys/bus/pci/devices/*/vendor")
	return slices.ContainsFunc(found, func(f string) bool {
		vendor, _ := os.ReadFile(f)
		class, _ := os.ReadFile(filepath.Join(filepath.Dir(f), "class"))
		return strings.TrimSpace(string(vendor)) == "0x10de" && strings.HasPrefix(string(class), "0x03")
	})
}

const cdiKind = "nvidia.com/gpu"

// cdiNames finds out what the container runtime calls each GPU. The NVIDIA
// Container Toolkit describes them in files for the Container Device
// Interface. Its older versions name them by number only.
func cdiNames(info container.Info, gpus []gpuState) (names map[string]string, why string) {
	switch {
	case info.Podman() && !info.AtLeast(5, 4): // It would leave them out without a word.
		return nil, "its Podman is too old to give GPUs to runs; it needs version 5.4 or newer"
	case !info.Podman() && len(info.CDISpecDirs) == 0:
		return nil, `its Docker cannot give GPUs to runs; it needs version 28.2 or newer, or the feature "cdi" switched on`
	}
	var known func(name string) bool
	if info.AtLeast(28, 2) && !info.Podman() {
		known = func(name string) bool {
			return slices.ContainsFunc(info.DiscoveredDevices, func(d container.Device) bool { return d.ID == cdiKind+"="+name })
		}
	} else {
		text := cdiFiles(info.CDISpecDirs)
		known = func(name string) bool {
			return slices.ContainsFunc([]string{"name: " + name + "\n", `name: "` + name + `"`, `"name": "` + name + `"`, `"name":"` + name + `"`},
				func(s string) bool { return strings.Contains(text, s) })
		}
	}
	names = map[string]string{}
	for i, g := range gpus {
		for _, name := range []string{g.ID, strconv.Itoa(i)} {
			if known(name) {
				names[g.ID] = cdiKind + "=" + name
				break
			}
		}
	}
	if len(names) == 0 {
		return nil, "the container runtime does not know its GPUs; the NVIDIA Container Toolkit has to be installed and describe them"
	}
	return names, ""
}

// cdiFiles returns the descriptions of NVIDIA's GPUs in dirs, as they are.
var cdiFiles = func(dirs []string) string {
	if len(dirs) == 0 {
		dirs = []string{"/etc/cdi", "/var/run/cdi"}
	}
	var all strings.Builder
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, f := range files {
			if data, err := os.ReadFile(f); err == nil && bytes.Contains(data, []byte(cdiKind)) {
				all.Write(append(data, '\n'))
			}
		}
	}
	return all.String()
}

// FindGPUs lists the GPUs that the driver of this machine knows, and marks
// those that the owner keeps.
func (o Offer) FindGPUs(ctx context.Context) []api.GPU {
	data, _ := NvidiaSMI(ctx, askAll...)
	found, _ := parseSMI(data)
	var out []api.GPU
	for _, g := range found {
		out = append(out, g.GPU)
	}
	return o.offered(out)
}

// CgroupOf returns the control groups of a process. Their names contain the ID
// of its container.
var CgroupOf = func(pid int) string {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	return string(data)
}

const gpuEvery = 2 * time.Second

// recently is what was seen in the last minute. A GPU often works in bursts, so
// a single look says little.
type recently []gpuLook

type gpuLook struct {
	at      time.Time
	percent int
}

// add returns the average, with one more look.
func (l *recently) add(now time.Time, percent int) int {
	*l = append(slices.DeleteFunc(*l, func(x gpuLook) bool { return now.Sub(x.at) >= time.Minute }), gpuLook{now, percent})
	sum := 0
	for _, x := range *l {
		sum += x.percent
	}
	return int(float64(sum)/float64(len(*l)) + 0.5)
}

// watchGPUs measures what a run does with its GPUs. Where they work in the
// machine's memory, the container's limit does not cover what is used on them.
// There it adds up both, and returns how much that is once it is too much.
func (m *Manager) watchGPUs(ctx context.Context, r *run) (used api.Bytes, over bool) {
	spec, name := m.get(r).Spec, containerName(r.id)
	limit := spec.MemoryOn(spec.Devices)
	shared := slices.ContainsFunc(spec.Devices, func(g api.GPU) bool { return g.SharesMemory })
	var box string // The container's own ID.
	var lately recently
	guessed := false // Whether the last look had to do without the driver's average.
	began := time.Now()
	last, saved, pause := began, began, time.Second
	for {
		select {
		case <-time.After(pause/2 + rand.N(pause)): // At an even pace, it could meet the same phase of the run's own rhythm again and again.
		case <-ctx.Done():
			m.mu.Lock()
			defer m.mu.Unlock()
			m.keepGPUs(r)
			return 0, false
		}
		if box == "" {
			if st, err := m.rt.Inspect(ctx, name); err == nil {
				box = st.ID
			}
		}
		state, err := m.gpus.read(ctx, gpuEvery/4)
		if err == nil && ctx.Err() == nil {
			var use api.GPUUse
			guess := false
			for _, g := range state {
				if !slices.ContainsFunc(spec.Devices, func(d api.GPU) bool { return d.ID == g.ID }) {
					continue
				}
				mine, others := api.Bytes(0), len(g.procs) > 0 // Such as the desktop.
				for pid, n := range g.procs {
					if group := CgroupOf(pid); group == "" {
						others = false // An agent in a container cannot tell whose it is.
					} else if box != "" && strings.Contains(group, box) {
						mine, others = mine+n, false
					}
				}
				// Asking the driver is itself a load of a few percent, and it still
				// reports that of an earlier run for a while.
				unused := !g.SharesMemory && len(g.procs) == 0 && g.used < 64<<20
				if !others && !unused {
					// The driver's average is much better than how busy the GPU is at this
					// very moment, but at first it is also about whoever had it before.
					if b := g.average; b.during > 0 && b.during < time.Since(began) {
						use.Percent += b.percent
					} else {
						use.Percent += g.percent
						guess = true
					}
				}
				if use.Memory += mine; !g.SharesMemory {
					use.Memory += g.used - mine
				}
			}
			use.Percent /= max(1, len(spec.Devices))
			if shared {
				_, mem, err := m.rt.Use(ctx, name)
				if total := use.Memory + api.Bytes(mem); err == nil && total > limit {
					used, over = total, true
				}
			}
			now := time.Now()
			save := over || now.Sub(saved) > time.Minute
			if guessed && !guess { // This average is about the same time as the guesses, and better.
				lately = nil
			}
			guessed = guess
			seen := use.Percent
			use.Percent = lately.add(now, seen)
			m.noteGPUs(r, use, seen, now.Sub(last), save)
			if save {
				saved = now
			}
			if over {
				return used, true
			}
		}
		last = time.Now()
		m.gpus.mu.Lock()
		pause = nextLook(pause, m.gpus.took)
		m.gpus.mu.Unlock()
	}
}

// nextLook is how long to wait before asking the driver again, given the last
// pause and how long it took to answer. It takes seconds only while nothing uses
// the GPUs and they are asleep. Asking wakes them, so that happens less and less
// often, but soon enough at first to see a run begin.
func nextLook(pause, took time.Duration) time.Duration {
	if took < time.Second {
		return max(gpuEvery, 10*took)
	}
	return min(max(gpuEvery, 2*pause), 15*time.Second)
}

// noteGPUs keeps a measurement, and adds how busy the GPUs were just now to the
// average of the whole run. It goes out with the next report. Saving it now and
// then is enough, since it only matters once the run has ended.
func (m *Manager) noteGPUs(r *run, use api.GPUUse, seen int, lasted time.Duration, save bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.rec.State.Final() {
		return // It has ended in the meantime.
	}
	r.rec.GPUTime += lasted.Seconds()
	r.rec.GPUBusy += lasted.Seconds() * float64(seen)
	use.Average = int(r.rec.GPUBusy/max(r.rec.GPUTime, 1e-9) + 0.5)
	use.MostMemory = use.Memory
	if before := r.rec.GPU; before != nil {
		use.MostMemory = max(use.Memory, before.MostMemory)
	}
	r.rec.GPU = &use
	if save {
		m.keepGPUs(r)
	}
}

// keepGPUs saves what was measured. A run that has ended was saved with it, and
// may be forgotten by now.
func (m *Manager) keepGPUs(r *run) {
	if r.rec.State.Final() {
		return
	}
	if err := m.save(r.rec); err != nil {
		m.log.Warn("saving a run", "run", r.id, "error", err)
	}
}

// offered marks the GPUs that the owner keeps.
func (o Offer) offered(all []api.GPU) []api.GPU {
	all = slices.Clone(all)
	for i := range all {
		all[i].Kept = o.GPUs != nil && !slices.ContainsFunc(o.GPUs, func(id string) bool { return strings.HasPrefix(all[i].ID, id) })
	}
	return all
}

func countUsable(gpus []api.GPU) (n int) {
	for _, g := range gpus {
		if g.Usable() {
			n++
		}
	}
	return n
}

// gpuTrouble checks the GPUs that the server gives to a run.
func gpuTrouble(spec api.Assignment, node api.NodeInfo, runs map[string]*run) error {
	for _, d := range spec.Devices {
		i := slices.IndexFunc(node.GPUs, func(g api.GPU) bool { return g.ID == d.ID })
		if i < 0 {
			return &decline{cmp.Or(node.NoGPUs, "the machine does not have the GPU "+d.ID)}
		} else if !node.GPUs[i].Usable() {
			return &decline{"the machine does not offer the GPU " + d.ID}
		}
		for _, r := range runs {
			if !r.rec.State.Final() && slices.ContainsFunc(r.rec.Spec.Devices, func(x api.GPU) bool { return x.ID == d.ID }) {
				return &decline{"another run has the GPU " + d.ID}
			}
		}
	}
	return nil
}
