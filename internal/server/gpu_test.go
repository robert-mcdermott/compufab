package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"compufab/internal/agent"
	"compufab/internal/api"
)

// gpuProcesses says which container has which process.
var gpuProcesses sync.Map

// fakeGPUs stand in for NVIDIA's driver.
type fakeGPUs struct {
	mu   sync.Mutex
	list []*fakeGPU
}

type fakeGPU struct {
	id, model, total string // The driver's words for its memory, which are "N/A" where it has none.
	percent, used    int    // Megabytes.
	average, during  string // How busy it was on average, and for how long. Drivers need not say.
	procs            map[int]int
}

func (f *fakeGPUs) smi(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.list) == 0 {
		return nil, agent.ErrNoDriver
	}
	var b strings.Builder
	if slices.Contains(args, "UTILIZATION") {
		for i, g := range f.list {
			if g.during != "" {
				fmt.Fprintf(&b, "GPU 0:%d\n    GPU Utilization Samples\n        Duration : %s sec\n        Avg : %s %%\n", i, g.during, g.average)
			}
		}
		return []byte(b.String()), nil
	}
	b.WriteString("<nvidia_smi_log>")
	for i, g := range f.list {
		fmt.Fprintf(&b, `<gpu id="0:%d"><product_name>NVIDIA %s</product_name><uuid>%s</uuid><fb_memory_usage><total>%s</total><used>%d MiB</used></fb_memory_usage>
			<utilization><gpu_util>%d %%</gpu_util></utilization><processes>`, i, g.model, g.id, g.total, g.used, g.percent)
		for pid, used := range g.procs {
			fmt.Fprintf(&b, `<process_info><pid>%d</pid><used_memory>%d MiB</used_memory></process_info>`, pid, used)
		}
		b.WriteString("</processes></gpu>")
	}
	b.WriteString("</nvidia_smi_log>")
	return []byte(b.String()), nil
}

func (f *fakeGPUs) set(i int, change func(*fakeGPU)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f.list[i])
}

// plug gives a machine GPUs. It has to happen before its agent starts.
func (m *machine) plug(gpus ...*fakeGPU) {
	m.gpus.list = gpus
	for i := range gpus {
		m.rt.devices = append(m.rt.devices, fmt.Sprintf("nvidia.com/gpu=%d", i))
	}
}

func withGPUs(n int, spec api.RunSpec) api.RunSpec { spec.GPUs = n; return spec }

// This is what GPUs are for: someone works in a notebook with one, the next
// request waits and is told why, and it starts once the notebook is closed.
func TestGPUNotebook(t *testing.T) {
	w := newWorld(t, withPorts(2))
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "GB10", total: "N/A"})
	w.up()
	other := w.add("node-2")
	tmpl := webApp(api.Template{GPUs: 1, GPUMemory: 1 << 30})
	w.must("PUT", "/templates/gpu", tmpl, 200, nil)
	a := w.launch(api.Launch{Template: "gpu", Memory: 1 << 30})
	r := w.until(a.ID, api.Running)
	if r.Node != "node-1" || len(r.GPUs) != 1 || r.GPUs[0].ID != "GPU-aaaa-1" || r.GPUs[0].Model != "GB10" {
		t.Fatalf("%+v", r)
	}
	cfg, _ := w.rt.config(a.ID)
	if !slices.Equal(cfg.Devices, []string{"nvidia.com/gpu=0"}) || !slices.Contains(cfg.Env, "NVIDIA_VISIBLE_DEVICES=void") || cfg.Memory != 1<<30 {
		t.Fatalf("%+v", cfg)
	}
	n := w.nodeNamed("node-1")
	if n.Info.Offer.GPUs != 1 || n.Reserved.GPUs != 1 || !n.Info.GPUs[0].InUse || n.Reserved.Memory != 2<<30 { // Its GPU uses the machine's.
		t.Fatalf("%+v", n)
	}
	var p api.Pool
	w.must("GET", "/pool", nil, 200, &p)
	if p.Offered.GPUs != 1 || p.Reserved.GPUs != 1 || p.Free.GPUs != 0 {
		t.Fatalf("%+v", p)
	}

	b := w.launch(api.Launch{Template: "gpu"})
	if got := w.get(b.ID); got.State != api.Queued || got.Reason != "first in line for a GPU: node-1 is being kept for this run, and its GB10 is in use" || len(got.GPUs) != 0 {
		t.Fatalf("%+v", got)
	}
	none := 0
	c := w.launch(api.Launch{Template: "gpu", GPUs: &none}) // Nothing keeps this one waiting.
	if got := w.until(c.ID, api.Running); got.Node != "node-2" || got.Spec.GPUMemory != 0 {
		t.Fatalf("%+v", got)
	}
	if cfg, _ := other.rt.config(c.ID); len(cfg.Devices) != 0 || !slices.Contains(cfg.Env, "NVIDIA_VISIBLE_DEVICES=void") {
		t.Fatalf("%+v", cfg)
	}
	w.must("POST", "/runs/"+a.ID+"/stop", nil, 202, nil)
	if got := w.until(b.ID, api.Running); got.GPUs[0].ID != "GPU-aaaa-1" {
		t.Fatalf("%+v", got)
	}
}

func TestGPUUse(t *testing.T) {
	w := newWorld(t)
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "L40S", total: "46068 MiB", percent: 80, used: 2048}, &fakeGPU{id: "GPU-bbbb-1", model: "L40S", total: "46068 MiB", percent: 40, used: 1024})
	w.up()
	r := w.submit(withGPUs(2, script("wait:go")))
	w.eventually("GPU use", func() bool { u := w.get(r.ID).GPUUse; return u != nil && u.Percent == 60 && u.Memory == 3<<30 })
	w.gpus.set(0, func(g *fakeGPU) { g.percent, g.used = 0, 1024 })
	w.eventually("lower use", func() bool { u := w.get(r.ID).GPUUse; return u != nil && u.Percent < 60 && u.Percent > 20 }) // It is the average of a minute.
	w.gpus.set(1, func(g *fakeGPU) { g.percent, g.used = 2, 3 })                                                            // As an unused one looks.
	w.eventually("no use", func() bool { u := w.get(r.ID).GPUUse; return u != nil && u.Memory == 1027<<20 })
	w.stopAgent() // What it has measured is kept, but the last minute begins anew.
	w.startAgent()
	w.eventually("no use lately", func() bool { u := w.get(r.ID).GPUUse; return u != nil && u.Percent == 0 && u.Average > 0 })
	w.rt.release("go")
	got := w.until(r.ID, api.Succeeded)
	if u := got.GPUUse; u == nil || u.Percent != 0 || u.Memory != 0 || u.MostMemory != 3<<30 || u.Average < 1 || u.Average > 60 || len(got.GPUs) != 2 {
		t.Fatalf("%+v %+v", got, got.GPUUse)
	}
}

// The driver's own average counts, but not one that reaches back to the time
// before the run.
func TestGPUWorksInBursts(t *testing.T) {
	w := newWorld(t)
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "L40S", total: "46068 MiB", used: 2048, average: "40", during: "0.10"},
		&fakeGPU{id: "GPU-bbbb-1", model: "L40S", total: "46068 MiB", used: 2048, average: "90", during: "3600.00"})
	w.up()
	one, two := w.submit(withGPUs(1, script("wait:go"))), w.submit(withGPUs(1, script("wait:go")))
	for _, id := range []string{one.ID, two.ID} {
		w.eventually("GPU use", func() bool { return w.get(id).GPUUse != nil })
		r := w.get(id)
		want := map[string]int{"GPU-aaaa-1": 40, "GPU-bbbb-1": 0}[r.GPUs[0].ID]
		if r.GPUUse.Percent != want || r.GPUUse.Average != want {
			t.Errorf("%+v %+v", r.GPUs, r.GPUUse)
		}
	}
	w.rt.release("go")
}

// Where a GPU works in the machine's memory, no container limit covers what is
// used on it. So the agent watches it.
func TestGPUSharesMemory(t *testing.T) {
	w := newWorld(t)
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "GB10", total: "N/A", percent: 90, procs: map[int]int{101: 5000}}) // The desktop's, for example.
	w.up()
	spec := withGPUs(1, script("wait:never"))
	spec.Memory, spec.GPUMemory = 1<<30, 2<<30
	r := w.submit(spec)
	w.eventually("a measurement", func() bool { return w.get(r.ID).GPUUse != nil })
	if u := w.get(r.ID).GPUUse; u.Percent != 0 || u.Average != 0 || u.Memory != 0 {
		t.Fatalf("what others do on the GPU was counted: %+v", u)
	}
	gpuProcesses.Store(102, "id-cfab-"+r.ID)
	use := func(gpu int, rest int64) {
		w.gpus.set(0, func(g *fakeGPU) { g.procs[102] = gpu })
		w.rt.mu.Lock()
		w.rt.mem[r.ID] = rest
		w.rt.mu.Unlock()
	}
	use(2500, 100<<20) // More than was asked for on the GPU, but not in all.
	w.eventually("GPU use", func() bool {
		u := w.get(r.ID).GPUUse
		return u != nil && u.Memory == 2500<<20 && u.Percent > 0 && u.Percent <= 90
	})
	if got := w.get(r.ID); got.State != api.Running {
		t.Fatalf("%+v", got)
	}
	use(2500, 600<<20)
	if got := w.until(r.ID, api.Failed); got.Reason != "used 3 GiB of memory, with what it took on the GPU (limit 3 GiB)" {
		t.Fatalf("%q", got.Reason)
	}
}

func TestGPURequests(t *testing.T) {
	w := newWorld(t)
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "L40S", total: "46068 MiB"}, &fakeGPU{id: "GPU-bbbb-1", model: "A100-SXM4-80GB", total: "81559 MiB"})
	w.join()
	w.offer(agent.Offer{GPUs: []string{"GPU-aaaa"}})
	w.startAgent()
	w.ready("node-1")
	if n := w.nodeNamed("node-1"); len(n.Info.GPUs) != 2 || !n.Info.GPUs[1].Kept || n.Info.Offer.GPUs != 1 {
		t.Fatalf("%+v", n)
	}
	refused := func(spec api.RunSpec, want string) {
		t.Helper()
		spec.Image = "img"
		if status, b := w.call("POST", "/projects/default/runs", spec); status != 400 || !strings.Contains(string(b), want) {
			t.Errorf("%d %s, not %q", status, b, want)
		}
	}
	refused(api.RunSpec{GPUs: 2}, "no machine in the pool offers 2 GPUs. There is only: L40S with 45 GiB")
	refused(api.RunSpec{GPUs: 1, GPUModel: "A100"}, "no machine in the pool offers 1 GPU of model A100. There is only: L40S with 45 GiB")
	refused(api.RunSpec{GPUs: 1, GPUMemory: 80 << 30}, "1 GPU with 80 GiB")
	refused(api.RunSpec{GPUs: 1, CPUs: 64}, "offers that much")
	refused(api.RunSpec{GPUModel: "A100"}, `"field":"gpu_model"`)
	w.must("PUT", "/projects/default/quota", `{"gpus":-1}`, 400, nil)

	a := w.submit(withGPUs(1, script("wait:never")))
	w.until(a.ID, api.Running)
	w.must("PUT", "/projects/default/quota", `{"gpus":1}`, 204, nil)
	refused(api.RunSpec{GPUs: 3}, "the project may use only 1 at once")
	b := w.submit(withGPUs(1, script("say:done")))
	if b.Reason != "waiting for project default, which is at its limit: 1 of 1 GPU in use, and this needs 1" {
		t.Error(b.Reason)
	}
	var ps []api.Project
	if w.must("GET", "/projects", nil, 200, &ps); ps[0].Used.GPUs != 1 || ps[0].Quota.GPUs != 1 {
		t.Errorf("%+v", ps[0])
	}
	// The owner can offer another instead. The run keeps the one it has.
	w.must("PUT", "/projects/default/quota", `{}`, 204, nil)
	w.offer(agent.Offer{GPUs: []string{"GPU-bbbb"}})
	if got := w.until(b.ID, api.Succeeded); got.GPUs[0].Model != "A100-SXM4-80GB" || w.get(a.ID).State != api.Running {
		t.Errorf("%+v", got)
	}
	var p api.Pool
	if w.must("GET", "/pool", nil, 200, &p); p.Offered.GPUs != 1 || p.Reserved.GPUs != 1 || p.Free.GPUs != 1 {
		t.Errorf("%+v", p)
	}
	w.stopServer() // It still knows who has which.
	w.startServer()
	w.ready("node-1")
	if got := w.get(a.ID); len(got.GPUs) != 1 || got.GPUs[0].ID != "GPU-aaaa-1" {
		t.Errorf("%+v", got)
	}
}

func TestNoGPUs(t *testing.T) {
	w := newWorld(t)
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "L40S", total: "46068 MiB"})
	w.rt.devices = nil
	w.up()
	if n := w.nodeNamed("node-1"); len(n.Info.GPUs) != 0 || !strings.Contains(n.Info.NoGPUs, "Container Toolkit") {
		t.Fatalf("%+v", n)
	}
	status, b := w.call("POST", "/projects/default/runs", api.RunSpec{Image: "img", GPUs: 1})
	if status != 400 || !strings.Contains(string(b), "no machine in the pool offers a GPU; node-1 cannot offer its GPUs: the container runtime does not know") {
		t.Error(status, string(b))
	}
}

// A workspace is made where there is most room, which may be a machine without
// GPUs. Whoever then wants one has to learn how to get it.
func TestWorkspaceAwayFromGPUs(t *testing.T) {
	w := newWorld(t)
	w.machine.join()
	w.machine.offer(agent.Offer{CPUs: 2, Memory: 2 << 30})
	w.plug(&fakeGPU{id: "GPU-aaaa-1", model: "L40S", total: "46068 MiB"})
	w.startAgent()
	w.ready("node-1")
	w.add("node-2")
	spec := script("say:x")
	spec.Image, spec.Workspace = "img", "main"
	if r := w.until(w.submit(spec).ID, api.Succeeded); r.Node != "node-2" {
		t.Fatalf("on %s", r.Node)
	}
	for gpus, want := range map[int]string{
		1: "the machine node-2 has the workspace main, but has no GPU. With another workspace it can run elsewhere",
		2: "the machine node-2 has the workspace main, but has no GPU", // Nor does another machine have two.
	} {
		var e api.Error
		status, b := w.call("POST", "/projects/default/runs", withGPUs(gpus, spec))
		if json.Unmarshal(b, &e); status != 400 || e.Message != want {
			t.Errorf("%d: %d %s", gpus, status, b)
		}
	}
}
