package server

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"compufab/internal/agent"
	"compufab/internal/api"
	"compufab/internal/container"
)

// TestDemo is not a test. It fills a server with an invented pool, for the
// pictures on the website, and serves it until there is a file called "stop".
// The server, its agents and the portal are the real ones. Only the machines,
// their containers and the people are made up. See website/README.md.
func TestDemo(t *testing.T) {
	dir := os.Getenv("CFAB_DEMO")
	if dir == "" {
		t.Skip("CFAB_DEMO does not name a directory")
	}
	w := newWorld(t, withPorts(8), func(w *world) {
		w.opts.Version, w.opts.Hosts = os.Getenv("CFAB_DEMO_VERSION"), []string{"fab.example.org"}
	})
	d := &demo{world: w, admin: w.token, tokens: map[string]string{}, parts: map[string]*part{}, ids: map[string]string{}}
	d.fill()
	links := map[string]string{}
	for name := range d.tokens {
		var c api.SignInCode
		w.must("POST", "/users/"+name+"/code", nil, 201, &c)
		links[name] = c.Code
	}
	d.exec(`DELETE FROM audit WHERE action LIKE 'sign-in-code%'`)
	b, _ := json.Marshal(map[string]any{"server": "https://" + w.addr, "codes": links, "runs": d.ids})
	if err := os.WriteFile(filepath.Join(dir, "demo.json.new"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "demo.json.new"), filepath.Join(dir, "demo.json")); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return
		}
	}
}

type demo struct {
	*world
	admin  string
	tokens map[string]string // Of each person.
	parts  map[string]*part  // By person and name.
	ids    map[string]string // Of runs, by name.
}

// part is what one run plays.
type part struct {
	who, project, name string
	app                string // A template, if it is an app.
	image, command     string
	cpus               float64
	memory, disk       int // GiB.
	gpus               int
	model              string
	ago, took          time.Duration // When it started, and how long it ran if it has ended.
	limit              time.Duration
	code               int
	usedCPUs           float64
	usedMemory         float64 // GiB.
	busy               []int   // Percent, of each GPU.
	says               []string
	leaves             [][2]string // Files and their sizes.
}

const python = "docker.io/library/python:3.12-slim-bookworm"

func (d *demo) fill() {
	w := d.world
	for name, projects := range map[string][]string{"maya": {"imaging", "teaching"}, "jonas": {"imaging"}, "priya": {"imaging", "teaching"}, "tomas": {"genomics"}, "lena": {"genomics", "teaching"}} {
		for _, p := range projects {
			w.call("POST", "/projects", map[string]any{"name": p})
		}
		w.token = d.admin
		w.become(name, projects...)
		d.tokens[name], w.token = w.token, d.admin
	}
	d.tokens["admin"] = d.admin
	w.must("PUT", "/projects/imaging/members/admin", nil, 204, nil)
	w.must("PUT", "/projects/imaging/quota", api.Quota{CPUs: 96, Memory: 512 << 30, GPUs: 8}, 204, nil)
	w.must("PUT", "/projects/genomics/quota", api.Quota{CPUs: 33, Memory: 256 << 30, GPUs: 2}, 204, nil)
	w.must("PUT", "/projects/teaching/quota", api.Quota{CPUs: 24, Memory: 64 << 30, GPUs: 1, Runs: 30}, 204, nil)
	w.must("PUT", "/storage/keep", api.Keep{LogDays: 90, OutputDays: 30}, 204, nil)
	w.must("PUT", "/templates/files", api.Template{Title: "File list", Description: "Shows the files in a workspace, to look at or download.", Image: python,
		Command: []string{"python", "-m", "http.server", "8000", "--bind", "127.0.0.1", "--directory", "/workspace"},
		Port:    8000, Workspace: "/workspace", CPUs: 0.5, Memory: 256 << 20, Disk: 5 << 30, IdleAfter: api.Duration(time.Hour)}, 200, nil)

	wiki := api.Template{Title: "Wiki", Description: "Pages that everyone in a team can read and write.", Image: "registry.example.org/tools/wiki:2.4", Port: 3000, Workspace: "/data", CPUs: 1, Memory: 2 << 30, Disk: 20 << 30}
	w.must("PUT", "/templates/wiki", wiki, 200, nil)

	for at, l := range map[string]api.ImageLoginChange{
		"registry.example.org/genomics": {User: "puller", Projects: []string{"genomics", "teaching"}},
		"registry.example.org/imaging":  {User: "puller", Projects: []string{"imaging"}},
		"docker.io":                     {User: "example", Everyone: true},
	} {
		l.Password = "demo"
		w.must("PUT", "/registries/"+at, l, 204, nil)
	}
	d.exec(`UPDATE image_logins SET used_at = ? - length(registry) * 1700000 WHERE registry LIKE 'registry%'`, millis(time.Now()))

	desk := d.host("desk-12", 16, 64, "x86_64", agent.Offer{CPUs: 8, Memory: 32 << 30, Disk: 200 << 30, GPUs: []string{}}, "GeForce RTX 4090", "24564 MiB", 1)
	d.play(desk, &part{who: "priya", project: "imaging", name: "render-figures", image: python, command: "python render.py --all", cpus: 4, memory: 8, ago: 17 * time.Minute, usedCPUs: 3.4, usedMemory: 5.1})
	d.play(desk, &part{who: "lena", project: "teaching", name: "JupyterLab", app: "jupyterlab", cpus: 1, memory: 2, ago: 72 * time.Minute, usedCPUs: 0.1, usedMemory: 0.8})
	bench := d.host("bench-3", 32, 128, "x86_64", agent.Offer{Disk: 900 << 30}, "", "", 0)
	for _, p := range d.past() {
		d.play(bench, p)
	}
	d.play(bench, &part{who: "lena", project: "genomics", name: "align-reads-07", image: "registry.example.org/genomics/aligner:2.4", command: "align --threads 16 batch-07", cpus: 16, memory: 48,
		ago: 2*time.Hour + 6*time.Minute, usedCPUs: 15.2, usedMemory: 39})
	d.play(bench, &part{who: "jonas", project: "imaging", name: "dose-response", image: python, command: "python simulate.py --steps 40000", cpus: 6, memory: 16, ago: 41 * time.Minute, usedCPUs: 5.7, usedMemory: 7.3})
	d.addTeam(api.NewTeamApp{Name: "wiki", Project: "imaging", Template: "wiki", TeamAppSettings: api.TeamAppSettings{Title: "Team wiki", Env: map[string]string{"SITE_NAME": "Imaging"}}, Secrets: map[string]string{"ADMIN_PASSWORD": "demo"}})
	d.addTeam(api.NewTeamApp{Name: "handouts", Project: "teaching", Template: "files", TeamAppSettings: api.TeamAppSettings{Title: "Course handouts"}})
	for name, size := range map[string]int64{"wiki": 344 << 20, "handouts": 71 << 20} {
		run := d.teamIs(name, api.TeamRunning).Manage.Run
		a, err := d.srv.store.teamApp(name)
		if err != nil {
			d.t.Fatal(err)
		}
		for _, m := range []*machine{desk, bench} { // Only the one that has it notices.
			m.rt.grow(volumeOf(a.workspaceID), size)
			m.burn(run, 0.1, 2*size)
		}
	}
	wiki.Image = "registry.example.org/tools/wiki:2.5"
	w.must("PUT", "/templates/wiki", wiki, 200, nil)
	arm := d.host("arm-1", 20, 119, "aarch64", agent.Offer{Disk: 1500 << 30}, "GB10", "N/A", 1)
	d.play(arm, &part{who: "maya", project: "imaging", name: "Explore scans", app: "jupyterlab-gpu", cpus: 4, memory: 48, gpus: 1, model: "GB10", ago: 53 * time.Minute, usedCPUs: 1.3, usedMemory: 21, busy: []int{38}})
	big := d.host("gpu-1", 64, 512, "x86_64", agent.Offer{CPUs: 56, Memory: 448 << 30, Disk: 6000 << 30}, "RTX A6000", "49140 MiB", 4)
	d.play(big, &part{who: "maya", project: "imaging", name: "train-unet-fold3", image: "registry.example.org/imaging/train:1.8", command: "python train.py --fold 3 --epochs 60", cpus: 16, memory: 96, disk: 80, gpus: 2, model: "RTX A6000",
		ago: 3*time.Hour + 12*time.Minute, limit: 8 * time.Hour, usedCPUs: 11.8, usedMemory: 71, busy: []int{96, 93}, says: training()})
	d.play(big, &part{who: "priya", project: "imaging", name: "segment-slides", image: "registry.example.org/imaging/segment:0.9", command: "python segment.py /data/slides", cpus: 12, memory: 64, gpus: 1, model: "RTX A6000",
		ago: 86 * time.Minute, limit: 4 * time.Hour, usedCPUs: 7.4, usedMemory: 38, busy: []int{74}})
	d.play(big, &part{who: "jonas", project: "imaging", name: "JupyterLab with a GPU", app: "jupyterlab-gpu", cpus: 8, memory: 64, gpus: 1, model: "RTX A6000", ago: 2*time.Hour + 33*time.Minute, usedCPUs: 0.2, usedMemory: 9, busy: []int{4}})
	other := d.host("gpu-2", 48, 384, "x86_64", agent.Offer{Disk: 3000 << 30}, "L40S", "46068 MiB", 2)
	d.play(other, &part{who: "tomas", project: "genomics", name: "finetune-classifier", image: "registry.example.org/genomics/train:3.1", command: "python finetune.py", cpus: 16, memory: 128, gpus: 1, model: "L40S",
		ago: 5*time.Hour + 20*time.Minute, usedCPUs: 9.1, usedMemory: 64, busy: []int{89}})
	d.host("desk-15", 12, 32, "x86_64", agent.Offer{Hours: later(), Disk: 100 << 30}, "", "", 0)

	d.queue(&part{who: "maya", project: "imaging", name: "train-unet-fold4", image: "registry.example.org/imaging/train:1.8", command: "python train.py --fold 4 --epochs 60", cpus: 16, memory: 96, disk: 80, gpus: 2, model: "RTX A6000", limit: 8 * time.Hour})
	d.queue(&part{who: "lena", project: "genomics", name: "align-reads-08", image: "registry.example.org/genomics/aligner:2.4", command: "align --threads 16 batch-08", cpus: 16, memory: 48})

	d.backdate()
	time.Sleep(6 * time.Second) // The averages of what is used are over some time.
}

func (d *demo) past() []*part {
	h, m := time.Hour, time.Minute
	return []*part{
		{who: "tomas", project: "genomics", name: "count-variants", image: python, command: "python count.py", cpus: 4, memory: 8, ago: 7 * h, took: 38 * m},
		{who: "maya", project: "imaging", name: "train-unet-fold1", image: "registry.example.org/imaging/train:1.8", command: "python train.py --fold 1 --epochs 60", cpus: 8, memory: 32, ago: 13 * h, took: 6*h + 4*m, says: training(), leaves: [][2]string{{"model.pt", "24117248"}, {"metrics.csv", "4182"}}},
		{who: "priya", project: "teaching", name: "check-exercises", image: python, command: "python check.py", cpus: 1, memory: 2, ago: 5 * h, took: 2 * m, code: 1,
			says: []string{"exercise 1: ok", "exercise 2: ok", "Traceback (most recent call last):", `  File "/workspace/check.py", line 41, in <module>`, "    expected = json.load(open(path))", "FileNotFoundError: [Errno 2] No such file or directory: 'answers/3.json'"}},
		{who: "lena", project: "genomics", name: "align-reads-06", image: "registry.example.org/genomics/aligner:2.4", command: "align --threads 16 batch-06", cpus: 16, memory: 48, ago: 4*h + 40*m, took: 2*h + 21*m},
		{who: "jonas", project: "imaging", name: "resize-scans", image: python, command: "python resize.py --to 512", cpus: 4, memory: 8, ago: 3*h + 30*m, took: 24 * m},
		{who: "maya", project: "imaging", name: "evaluate-fold1", image: "registry.example.org/imaging/train:1.8", command: "python evaluate.py --fold 1", cpus: 4, memory: 16, ago: 96 * m, took: 11 * m,
			says:   []string{"loading model.pt", "412 scans in the test set", "", "class        dice   recall  precision", "background   0.994   0.996      0.992", "tissue       0.931   0.944      0.919", "lesion       0.867   0.851      0.884", "", "mean dice    0.931", "wrote /outputs/report.html"},
			leaves: [][2]string{{"report.html", "184320"}, {"confusion.png", "52118"}, {"scores.csv", "28410"}}},
	}
}

func training() (lines []string) {
	lines = []string{"2 GPUs: NVIDIA RTX A6000, NVIDIA RTX A6000", "1,648 scans for training, 206 for validation", ""}
	for e := 1; e <= 31; e++ {
		loss := 0.11 + 0.62*math.Exp(-float64(e)/7)
		lines = append(lines, fmt.Sprintf("epoch %2d/60   loss %.4f   val_loss %.4f   dice %.3f   6m 08s", e, loss, loss*1.09+0.004*math.Sin(float64(e)*2.1), 0.94-0.5*math.Exp(-float64(e)/8)))
	}
	return lines
}

// host adds a machine. Its owner's offer counts from the start.
func (d *demo) host(name string, cpus, memory int, arch string, o agent.Offer, gpu, each string, gpus int) *machine {
	m := d.machineNamed(name)
	if name == "desk-12" {
		m = d.world.machine // The one every world has.
		m.name = name
	}
	m.rt.info = &container.Info{NCPU: cpus, MemTotal: int64(memory) << 30, OSType: "linux", Architecture: arch, ServerVersion: "29.1.3", OperatingSystem: "Ubuntu 24.04.3 LTS", CDISpecDirs: []string{"/etc/cdi"}}
	for i := range gpus {
		m.gpus.list = append(m.gpus.list, &fakeGPU{id: fmt.Sprintf("GPU-%s-%d", name, i), model: gpu, total: each, procs: map[int]int{}})
		m.rt.info.DiscoveredDevices = append(m.rt.info.DiscoveredDevices, container.Device{ID: fmt.Sprintf("nvidia.com/gpu=%d", i)})
	}
	m.rt.scene = func(cfg container.Config) (script []string, begin, end time.Time) {
		r, err := d.srv.store.run(strings.TrimPrefix(cfg.Name, "cfab-"))
		p := d.parts[r.User+"/"+r.Spec.Name]
		if err != nil || p == nil {
			return []string{"serve"}, time.Now(), end // Something the camera started.
		}
		begin = time.Now().Add(-p.ago)
		if p.app != "" {
			return []string{"serve"}, begin, end
		}
		for _, line := range p.says {
			script = append(script, "say:"+line)
		}
		for _, f := range p.leaves {
			size, _ := strconv.Atoi(f[1])
			script = append(script, "write:"+f[0]+"="+strings.Repeat("0", size))
		}
		if p.took == 0 {
			return append(script, "wait:never"), begin, end
		}
		return append(script, "exit:"+strconv.Itoa(p.code)), begin, begin.Add(p.took)
	}
	m.rt.images = map[string]bool{python: true}
	for _, t := range builtIn {
		m.rt.images[t.Image] = true
	}
	for _, x := range []string{"tools/wiki:2.4", "tools/wiki:2.5", "imaging/train:1.8", "imaging/segment:0.9", "genomics/aligner:2.4", "genomics/train:3.1"} {
		m.rt.images["registry.example.org/"+x] = true
	}
	m.join()
	m.offer(o)
	m.startAgent()
	if o.Hours != nil {
		d.nodeState(name, api.NodePaused)
	} else {
		d.ready(name)
	}
	return m
}

// later is a night that begins soon.
func later() []string {
	from := time.Now().Add(4 * time.Hour)
	return []string{from.Format("15:00-") + from.Add(14*time.Hour).Format("15:00")}
}

func (d *demo) queue(p *part) string {
	d.t.Helper()
	d.parts[p.who+"/"+p.name] = p
	d.token = d.tokens[p.who]
	defer func() { d.token = d.admin }()
	var r api.Run
	if p.app != "" {
		d.must("POST", "/projects/"+p.project+"/apps", api.Launch{Template: p.app, Name: p.name, Workspace: "main", CPUs: p.cpus, Memory: api.Bytes(p.memory) << 30, GPUs: &p.gpus, GPUModel: &p.model}, 201, &r)
	} else {
		d.must("POST", "/projects/"+p.project+"/runs", api.RunSpec{Name: p.name, Image: p.image, Command: []string{"sh", "-c", p.command}, CPUs: p.cpus, Memory: api.Bytes(p.memory) << 30,
			Disk: api.Bytes(max(p.disk, 20)) << 30, GPUs: p.gpus, GPUModel: p.model, TimeLimit: api.Duration(p.limit), Outputs: "/outputs"}, 201, &r)
	}
	d.ids[p.name] = r.ID
	return r.ID
}

func (d *demo) play(m *machine, p *part) {
	d.t.Helper()
	id := d.queue(p)
	want := api.Running
	if p.took > 0 {
		if want = api.Succeeded; p.code != 0 {
			want = api.Failed
		}
	}
	d.until(id, want)
	if p.took > 0 {
		d.eventually("its files", func() bool {
			r := d.get(id)
			return len(p.leaves) == 0 || r.Outputs != nil && r.Outputs.State == "ready"
		})
		return
	}
	if r := d.get(id); r.Node != m.name {
		d.t.Fatalf("%s is on %s, not on %s", p.name, r.Node, m.name)
	}
	m.burn(id, p.usedCPUs, int64(p.usedMemory*(1<<30)))
	cfg, _ := m.rt.config(id)
	for i, name := range cfg.Devices {
		at, _ := strconv.Atoi(strings.TrimPrefix(name, "nvidia.com/gpu="))
		m.gpus.set(at, func(g *fakeGPU) { g.percent, g.used = p.busy[i], 18000 })
	}
}

func (d *demo) exec(query string, args ...any) {
	d.t.Helper()
	if _, err := d.srv.store.db.Exec(query, args...); err != nil {
		d.t.Fatal(err)
	}
}

// backdate makes a day out of the last few seconds.
func (d *demo) backdate() {
	now, exec := time.Now(), d.exec
	for _, p := range d.parts {
		began := now.Add(-p.ago)
		if p.ago == 0 {
			exec(`UPDATE runs SET created_at = ? WHERE id = ?`, millis(now.Add(-26*time.Minute)), d.ids[p.name])
			continue
		}
		exec(`UPDATE runs SET created_at = ?, assigned_at = ? WHERE id = ?`, millis(began.Add(-9*time.Second)), millis(began.Add(-4*time.Second)), d.ids[p.name])
	}
	exec(`UPDATE runs SET created_at = created_at - 777600000, assigned_at = assigned_at - 777600000, started_at = started_at - 777600000, ready_at = ready_at - 777600000 WHERE team_app IS NOT NULL`)
	exec(`UPDATE team_apps SET created_at = created_at - 777600000`)
	exec(`DELETE FROM audit WHERE user = '(server)' OR action = 'join-token.create'`)
	exec(`UPDATE audit SET at = ? + seq * 420000, address = CASE address WHEN '' THEN '' ELSE '192.0.2.' || (20 + length(user) * 7) END`, millis(now.Add(-60*time.Hour)))
	exec(`UPDATE audit SET at = COALESCE((SELECT created_at FROM runs WHERE runs.id = audit.target), at)`)
	exec(`CREATE TEMP TABLE sorted AS SELECT at, user, action, target, detail, address FROM audit ORDER BY at`) // The page goes by their number.
	exec(`DELETE FROM audit`)
	exec(`INSERT INTO audit (at, user, action, target, detail, address) SELECT * FROM sorted`)
	exec(`UPDATE users SET password = 'none'`)
	exec(`UPDATE workspaces SET created_at = created_at - 1900000000`)
	for at := now.Add(-24 * time.Hour); at.Before(now.Add(-loadEvery)); at = at.Add(loadEvery) {
		h := now.Sub(at).Hours()
		busy := 0.62 + 0.24*math.Cos(h/24*2*math.Pi) + 0.05*math.Sin(h*3.1) // Less at night.
		step := func(x, of float64) float64 { return math.Min(of, math.Round(x*of)) }
		gpus := step(busy+0.12+0.06*math.Sin(h*1.7), 7)
		l := api.Load{At: at, Offered: api.Share{CPUs: 164, Memory: 1030 << 30, GPUs: 7},
			Reserved: api.Share{CPUs: step(busy, 82) * 1.5, Memory: api.Bytes(busy * 0.72 * float64(1030<<30)), GPUs: gpus}}
		l.Used = api.Share{CPUs: l.Reserved.CPUs * (0.63 + 0.08*math.Sin(h*2.3)), Memory: api.Bytes(float64(l.Reserved.Memory) * (0.58 + 0.04*math.Cos(h*1.9))), GPUs: gpus * (0.66 + 0.12*math.Sin(h*0.9))}
		if err := d.srv.store.addLoad(l); err != nil {
			d.t.Fatal(err)
		}
	}
}
