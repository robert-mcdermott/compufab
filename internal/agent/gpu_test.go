package agent

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
)

// As a DGX Spark answers, whose GPU works in the machine's memory, while its
// desktop and one container use the GPU.
const sparkAnswer = `<?xml version="1.0" ?>
<!DOCTYPE nvidia_smi_log SYSTEM "nvsmi_device_v13.dtd">
<nvidia_smi_log>
	<driver_version>580.196.07</driver_version>
	<attached_gpus>1</attached_gpus>
	<gpu id="0000000F:01:00.0">
		<product_name>NVIDIA GB10</product_name>
		<addressing_mode>ATS</addressing_mode>
		<mig_mode><current_mig>N/A</current_mig><pending_mig>N/A</pending_mig></mig_mode>
		<uuid>GPU-00000000-1111-2222-3333-444444444444</uuid>
		<gpu_recovery_action>None</gpu_recovery_action>
		<fb_memory_usage><total>N/A</total><reserved>N/A</reserved><used>N/A</used><free>N/A</free></fb_memory_usage>
		<compute_mode>Default</compute_mode>
		<utilization><gpu_util>96 %</gpu_util><memory_util>0 %</memory_util></utilization>
		<remapped_rows>N/A</remapped_rows>
		<processes>
			<process_info><pid>3440</pid><type>G</type><process_name>/usr/lib/xorg/Xorg</process_name><used_memory>66 MiB</used_memory></process_info>
			<process_info><pid>2046052</pid><type>C</type><process_name>python</process_name><used_memory>1194 MiB</used_memory></process_info>
		</processes>
	</gpu>
</nvidia_smi_log>`

// card describes a GPU with memory of its own. Extra goes in as it is.
func card(uuid, model, extra string) string {
	return `<gpu id="x"><product_name>NVIDIA ` + model + `</product_name><uuid>` + uuid + `</uuid>
		<fb_memory_usage><total>46068 MiB</total><used>1024 MiB</used></fb_memory_usage>
		<utilization><gpu_util>7 %</gpu_util></utilization>` + extra + `</gpu>`
}

func answer(cards ...string) string {
	return "<nvidia_smi_log>" + strings.Join(cards, "") + "</nvidia_smi_log>"
}

func TestParseSMI(t *testing.T) {
	got, err := parseSMI([]byte(sparkAnswer))
	if err != nil {
		t.Fatal(err)
	}
	if want := []gpuState{{GPU: api.GPU{ID: "GPU-00000000-1111-2222-3333-444444444444", Model: "GB10", SharesMemory: true}, bus: "0000000F:01:00.0", percent: 96,
		procs: map[int]api.Bytes{3440: 66 << 20, 2046052: 1194 << 20}}}; !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	got, err = parseSMI([]byte(answer(card("GPU-1", "L40S", ""),
		card("GPU-2", "A100-SXM4-80GB", "<mig_mode><current_mig>Enabled</current_mig></mig_mode>"),
		card("GPU-3", "L40S", "<remapped_rows><remapped_row_pending>No</remapped_row_pending><remapped_row_failure>Yes</remapped_row_failure></remapped_rows>"),
		card("GPU-4", "L40S", "<gpu_recovery_action>Reset</gpu_recovery_action>"),
		card("GPU-5", "L40S", "<compute_mode>Prohibited</compute_mode>"),
		`<gpu id="x"><product_name>NVIDIA L40S</product_name><uuid>GPU-6</uuid><fb_memory_usage><total>Unknown Error</total></fb_memory_usage></gpu>`)))
	if err != nil {
		t.Fatal(err)
	}
	if g := got[0]; g.Model != "L40S" || g.Memory != 46068<<20 || g.SharesMemory || g.Problem != "" || g.percent != 7 || g.used != 1<<30 {
		t.Errorf("%+v", g)
	}
	for i, want := range []string{"", "MIG", "memory is failing", "reset", "compute mode", "cannot read"} {
		if g := got[i]; !strings.Contains(g.Problem, want) || (want == "") != (g.Problem == "") || g.SharesMemory {
			t.Errorf("%d: %+v", i, g)
		}
	}
	if got, err := parseSMI([]byte("NVIDIA-SMI has failed")); err == nil && len(got) > 0 {
		t.Error(got)
	}
}

func devices(names ...string) (out []container.Device) {
	for _, n := range names {
		out = append(out, container.Device{ID: n})
	}
	return out
}

func TestCDINames(t *testing.T) {
	real := cdiFiles
	defer func() { cdiFiles = real }()
	cdiFiles = func([]string) string {
		return "kind: nvidia.com/gpu\ndevices:\n    - name: \"0\"\n    - name: GPU-b\n    - name: all\n"
	}
	gpus := []gpuState{{GPU: api.GPU{ID: "GPU-a"}}, {GPU: api.GPU{ID: "GPU-b"}}}
	dirs := []string{"/etc/cdi", "/var/run/cdi"}
	for _, x := range []struct {
		name string
		info container.Info
		want map[string]string
		why  string
	}{
		{"Docker says", container.Info{ServerVersion: "29.6.2", CDISpecDirs: dirs, DiscoveredDevices: devices("nvidia.com/gpu=0", "nvidia.com/gpu=GPU-a", "vendor.example/x=1")},
			map[string]string{"GPU-a": "nvidia.com/gpu=GPU-a"}, ""},
		{"numbers only", container.Info{ServerVersion: "29.6.2", CDISpecDirs: dirs, DiscoveredDevices: devices("nvidia.com/gpu=0", "nvidia.com/gpu=1")},
			map[string]string{"GPU-a": "nvidia.com/gpu=0", "GPU-b": "nvidia.com/gpu=1"}, ""},
		{"Docker with nothing", container.Info{ServerVersion: "29.6.2", CDISpecDirs: dirs}, nil, "Container Toolkit"},
		{"Docker before it said", container.Info{ServerVersion: "27.5.1", CDISpecDirs: dirs}, map[string]string{"GPU-a": "nvidia.com/gpu=0", "GPU-b": "nvidia.com/gpu=GPU-b"}, ""},
		{"Docker with it off", container.Info{ServerVersion: "27.5.1"}, nil, "28.2"},
		{"Podman", container.Info{ServerVersion: "5.6.0", BuildahVersion: "1.41.3"}, map[string]string{"GPU-a": "nvidia.com/gpu=0", "GPU-b": "nvidia.com/gpu=GPU-b"}, ""},
		{"old Podman", container.Info{ServerVersion: "5.3.2", BuildahVersion: "1.38.1"}, nil, "5.4"},
	} {
		got, why := cdiNames(x.info, gpus)
		if !reflect.DeepEqual(got, x.want) || !strings.Contains(why, x.why) || (why == "") != (x.why == "") {
			t.Errorf("%s: %v %q", x.name, got, why)
		}
	}
}

func TestGPUInventory(t *testing.T) {
	real := hasNvidia
	defer func() { hasNvidia = real }()
	hasNvidia = func() bool { return false }
	var out string
	var fails error
	w := &gpuWatch{query: func(context.Context, ...string) ([]byte, error) { return []byte(out), fails }, grace: time.Hour}
	look := func(info container.Info) ([]api.GPU, string) {
		w.at = time.Time{} // As if the last answer was old.
		return w.inventory(t.Context(), info)
	}
	info := container.Info{ServerVersion: "29.0", CDISpecDirs: []string{"x"}, DiscoveredDevices: devices("nvidia.com/gpu=GPU-1")}

	fails = ErrNoDriver
	if gpus, why := look(info); gpus != nil || why != "" {
		t.Error("a machine without GPUs:", gpus, why)
	}
	hasNvidia = func() bool { return true }
	if gpus, why := look(info); gpus != nil || !strings.Contains(why, "not its driver") {
		t.Error("without a driver:", gpus, why)
	}
	out, fails = answer(card("GPU-1", "L40S", ""), card("GPU-2", "L40S", "")), nil
	gpus, why := look(info)
	if len(gpus) != 2 || why != "" || !gpus[0].Usable() || !strings.Contains(gpus[1].Problem, "does not know it") || w.name("GPU-1") != "nvidia.com/gpu=GPU-1" {
		t.Errorf("%+v %q", gpus, why)
	}
	if gpus, why := look(container.Info{ServerVersion: "20.10"}); gpus != nil || !strings.Contains(why, "28.2") {
		t.Error("with an old Docker:", gpus, why)
	}
	look(info)
	out, fails = "NVIDIA-SMI has failed because it could not talk to the driver.\nMore.", &exec.ExitError{}
	if gpus, why := look(info); len(gpus) != 2 || why != "" {
		t.Error("a short failure should not count:", gpus, why)
	}
	w.grace = 0
	if gpus, why := look(info); gpus != nil || !strings.HasSuffix(why, "could not talk to the driver.") {
		t.Error("a lasting one should:", gpus, why)
	}
	// It describes the good ones even if it reports trouble.
	out = answer(card("GPU-1", "L40S", ""))
	if gpus, why := look(info); len(gpus) != 1 || why != "" {
		t.Error(gpus, why)
	}
}

// A driver that hangs is asked only once, and nobody waits for it for long.
func TestDriverHangs(t *testing.T) {
	asked, release := make(chan bool, 10), make(chan bool)
	w := &gpuWatch{query: func(context.Context, ...string) ([]byte, error) {
		asked <- true
		<-release
		return []byte(answer(card("GPU-1", "L40S", ""))), nil
	}}
	for range 3 {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		if _, err := w.read(ctx, 0); err == nil {
			t.Error("no error")
		}
		cancel()
	}
	if len(asked) != 2 { // Its two questions, at the same time.
		t.Error("asked", len(asked), "times")
	}
	close(release)
	if got, err := w.read(t.Context(), time.Hour); err != nil || len(got) != 1 {
		t.Error(got, err)
	}
}

func TestNvidiaSMIWithoutDriver(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := NvidiaSMI(t.Context(), askAll...); !errors.Is(err, ErrNoDriver) {
		t.Error(err)
	}
}

func TestGPUOffer(t *testing.T) {
	dir := t.TempDir()
	all := []api.GPU{{ID: "GPU-aaaa1111-0"}, {ID: "GPU-bbbb2222-0"}, {ID: "GPU-cccc3333-0", Problem: "broken"}}
	for _, x := range []struct {
		offer []string
		kept  []bool
		count int
	}{
		{nil, []bool{false, false, false}, 2}, {[]string{}, []bool{true, true, true}, 0},
		{[]string{"GPU-bbbb"}, []bool{true, false, true}, 1}, {[]string{"GPU-aaaa1111-0", "GPU-cccc"}, []bool{false, true, false}, 1},
	} {
		if err := (Offer{GPUs: x.offer}).Save(dir); err != nil {
			t.Fatal(err)
		}
		o, err := LoadOffer(dir)
		if err != nil || (o.GPUs == nil) != (x.offer == nil) {
			t.Fatal(o, err)
		}
		var kept []bool
		for _, g := range o.offered(all) {
			kept = append(kept, g.Kept)
		}
		if n := o.on(api.NodeInfo{GPUs: all}, 0, nil).GPUs; !slices.Equal(kept, x.kept) || n != x.count {
			t.Errorf("%v: %v, %d", x.offer, kept, n)
		}
	}
	if all[0].Kept {
		t.Error("changed what it was given")
	}
	for _, bad := range []string{"0", "GPU-", "all", "GPU-xyz1"} {
		if err := (Offer{GPUs: []string{bad}}).Save(dir); err == nil {
			t.Error("accepted", bad)
		}
	}
}

// The agent checks the GPUs that the server picked, since the owner's word must
// not depend on the server.
func TestGPUTrouble(t *testing.T) {
	node := api.NodeInfo{GPUs: []api.GPU{{ID: "GPU-1"}, {ID: "GPU-2", Kept: true}, {ID: "GPU-3", Problem: "broken"}, {ID: "GPU-4"}, {ID: "GPU-5"}}}
	runs := map[string]*run{}
	for id, state := range map[string]api.State{"GPU-4": api.Running, "GPU-5": api.Succeeded} {
		runs[id] = &run{rec: record{RunStatus: api.RunStatus{State: state}, Spec: api.Assignment{Devices: []api.GPU{{ID: id}}}}}
	}
	for id, ok := range map[string]bool{"GPU-1": true, "GPU-2": false, "GPU-3": false, "GPU-4": false, "GPU-5": true, "GPU-9": false} {
		err := gpuTrouble(api.Assignment{Devices: []api.GPU{{ID: id}}}, node, runs)
		if _, no := err.(*decline); no == ok {
			t.Error(id, err)
		}
	}
}

func TestParseAverages(t *testing.T) {
	got := parseAverages([]byte(`
==============NVSMI LOG==============

Timestamp                                              : Fri Dec 25 23:12:04 2026
Driver Version                                         : 580.00
Attached GPUs                                          : 4
GPU 00000000:01:00.0
    Utilization
        GPU                                            : 100 %
        Memory                                         : 21 %
    GPU Utilization Samples
        Duration                                       : 13.99 sec
        Number of Samples                              : 71
        Max                                            : 99 %
        Min                                            : 0 %
        Avg                                            : 39 %
    Memory Utilization Samples
        Duration                                       : 14.00 sec
        Number of Samples                              : 71
        Avg                                            : 8 %

GPU 00000000:81:00.0
    GPU Utilization Samples
        Duration                                       : 231.03 sec
        Avg                                            : 16 %
GPU 00000000:C1:00.0
    GPU Utilization Samples
        Duration                                       : 18446744073709.22 sec
        Avg                                            : 5 %
GPU 00000000:C2:00.0
    GPU Utilization Samples
        Duration                                       : Not Found
        Avg                                            : Not Found
`))
	if x := got["00000000:01:00.0"]; x != (busy{39, 13990 * time.Millisecond}) {
		t.Error(x)
	}
	if x := got["00000000:81:00.0"]; x != (busy{16, 231030 * time.Millisecond}) {
		t.Error(x)
	}
	if got["00000000:C1:00.0"].during != 0 || got["00000000:C2:00.0"].during != 0 {
		t.Error("it made something of numbers that make no sense")
	}
	if len(parseAverages([]byte("<nvidia_smi_log><gpu></gpu></nvidia_smi_log>"))) != 0 {
		t.Error("it found something in an answer of another kind")
	}
}

// Work in bursts must not look like none at all, or like more than it is.
func TestRecently(t *testing.T) {
	var lately recently
	now := time.Now()
	for i, x := range []struct {
		after         time.Duration
		percent, want int
	}{
		{0, 100, 100},
		{2 * time.Second, 0, 50},
		{2 * time.Second, 0, 33},
		{2 * time.Second, 100, 50},
		{55 * time.Second, 0, 25}, // The first is more than a minute ago.
		{2 * time.Minute, 7, 7},
	} {
		now = now.Add(x.after)
		if got := lately.add(now, x.percent); got != x.want {
			t.Fatalf("%d: %d%%, not %d%%", i, got, x.want)
		}
	}
}

func TestNextLook(t *testing.T) {
	pause := time.Second
	for i, x := range []struct{ took, want time.Duration }{
		{3 * time.Second, 2 * time.Second}, // Asleep, and the run has only begun.
		{100 * time.Millisecond, 2 * time.Second},
		{300 * time.Millisecond, 3 * time.Second},
		{3 * time.Second, 6 * time.Second}, // Asleep again.
		{3 * time.Second, 12 * time.Second},
		{3 * time.Second, 15 * time.Second},
		{3 * time.Second, 15 * time.Second},
		{50 * time.Millisecond, 2 * time.Second},
	} {
		if pause = nextLook(pause, x.took); pause != x.want {
			t.Fatalf("%d: %v, not %v", i, pause, x.want)
		}
	}
}
