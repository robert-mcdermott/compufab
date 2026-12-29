package main

import (
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/install"
)

// The examples tell one story: Ann trains a model and has a notebook open, on
// machines that do not exist.

func at(clock string) time.Time {
	t, err := time.Parse(time.DateTime, "2026-03-02 "+clock)
	if err != nil {
		panic(err)
	}
	return t
}

func ptr[T any](v T) *T { return &v }

const (
	runID    = "k3v7q2m5x4"
	appID    = "p4d5w6n2r7"
	waitID   = "t6c4j7f3s2"
	uploadID = "m8x2h5r9d3"
	exampleA = "GPU-0b6f3c52-8f0e-4b7a-9d53-2f6a1c7e9a10"
	exampleB = "GPU-7d21e9b4-35c6-4e1f-8a92-c4b05d6f3e21"
)

var (
	gpu = api.GPU{ID: exampleA, Model: "NVIDIA RTX A6000", Memory: 48 << 30, InUse: true}

	newRun = api.RunSpec{Name: "train", Image: "docker.io/library/python:3.12-slim-bookworm",
		Command: []string{"python", "/workspace/train.py"}, Env: map[string]string{"EPOCHS": "20"},
		CPUs: 4, Memory: 16 << 30, GPUs: 1, TimeLimit: api.Duration(8 * time.Hour), Workspace: "main"}

	running = api.Run{ID: runID, Project: "default", User: "ann", State: api.Running, Node: "lab-1", Attempt: 1,
		Spec: func() api.RunSpec {
			s := newRun
			if err := s.Normalize(); err != nil {
				panic(err)
			}
			return s
		}(),
		GPUs: []api.GPU{{ID: exampleA, Model: gpu.Model, Memory: gpu.Memory}}, GPUUse: &gpuUse, Use: &use,
		CreatedAt: at("09:15:02"), AssignedAt: ptr(at("09:15:02")), StartedAt: ptr(at("09:15:09"))}
	use    = api.Use{CPUs: 3.6, Memory: 9 << 30}
	gpuUse = api.GPUUse{Percent: 94, Average: 91, Memory: 31 << 30, MostMemory: 33 << 30}

	queued = func() api.Run {
		r := running
		r.ID, r.State, r.Node, r.Attempt, r.GPUs, r.GPUUse, r.Use, r.AssignedAt, r.StartedAt = waitID, api.Queued, "", 0, nil, nil, nil, nil, nil
		r.Waiting, r.Reason = &waiting, waiting.Summary
		return r
	}()
	waiting = api.Waiting{Summary: "first in line for a GPU: lab-1 is being kept for this run, and both of its GPUs are in use", Position: 1,
		Node: "lab-1", StartsBy: ptr(at("17:15:24")), Nodes: []api.Verdict{{Node: "lab-2", Why: "has no GPU"}}}

	stopping = func() api.Run { r := running; r.State = api.Stopping; return r }()
	locked   = func() api.Run { r := running; r.LockedBy = "ann"; return r }()
	done     = func() api.Run {
		r := running
		r.State, r.Use, r.ExitCode, r.FinishedAt, r.Outputs = api.Succeeded, nil, ptr(0), ptr(at("11:42:37")), &outputs
		return r
	}()
	outputs = api.Outputs{State: "ready", Files: 2, Size: 96 << 20, Until: ptr(at("11:42:39").AddDate(0, 0, 90))}

	outputList = api.OutputList{Files: []api.OutputFile{
		{Path: "model/weights.bin", Size: 100597760, Modified: at("11:42:31")},
		{Path: "scores.csv", Size: 65536, Modified: at("11:42:35")},
	}}

	upload   = api.Upload{ID: uploadID, Files: 2, Size: 70144, ExpiresAt: at("09:14:40").AddDate(0, 0, 1)}
	sent     = api.Sent{Files: 2, Size: 70144, Until: outputs.Until}
	sentList = api.OutputList{Files: []api.OutputFile{
		{Path: "data/labels.csv", Size: 65536, Modified: at("08:31:02")},
		{Path: "train.py", Size: 4608, Modified: at("09:12:55")},
	}}

	launch = api.Launch{Template: "jupyterlab", CPUs: 2, Memory: 4 << 30, Workspace: "main"}
	app    = api.App{Template: "jupyterlab", Version: 1, Port: 8888, Ready: "/api", Open: "/lab", Directory: "/workspace", IdleAfter: api.Duration(2 * time.Hour),
		Background: []string{"/lab/api/workspaces"}}
	appStatus = api.AppStatus{Ready: true, ReadyAt: ptr(at("09:31:20"))}
	appRun    = api.Run{ID: appID, Project: "default", User: "ann", State: api.Running, Node: "lab-2", Attempt: 1, App: &appStatus,
		Spec: api.RunSpec{Name: "JupyterLab", Image: "quay.io/jupyter/base-notebook:lab-4.7.0", CPUs: 2, Memory: 4 << 30, Disk: 5 << 30,
			OnNodeLoss: "wait", Outputs: "/outputs", Workspace: "main", WorkspacePath: "/workspace", App: &app},
		CreatedAt: at("09:31:11"), AssignedAt: ptr(at("09:31:11")), StartedAt: ptr(at("09:31:16"))}

	newTemplate = api.Template{Name: "files", Title: "File list", Description: "Shows the files in a workspace, to look at or download.",
		Image:   "docker.io/library/python:3.12-slim-bookworm",
		Command: []string{"python", "-m", "http.server", "8000", "--bind", "127.0.0.1", "--directory", "/workspace"},
		CPUs:    0.5, Memory: 256 << 20, Port: 8000, Workspace: "/workspace", IdleAfter: api.Duration(time.Hour)}
	template = func() api.Template {
		t := newTemplate
		if err := t.Normalize(); err != nil {
			panic(err)
		}
		t.Version, t.CreatedBy, t.CreatedAt = 1, "root", ptr(at("08:02:44"))
		return t
	}()

	newTeamApp    = api.NewTeamApp{Name: "wiki", Project: "default", Template: "wiki", TeamAppSettings: teamSettings, Secrets: map[string]string{"ADMIN_PASSWORD": "EXAMPLE"}}
	teamSettings  = api.TeamAppSettings{Title: "Team wiki", Memory: 1 << 30, Env: map[string]string{"THEME": "dark"}}
	teamAppChange = api.TeamAppChange{Version: ptr(0)}
	teamApp       = api.TeamApp{Name: "wiki", Title: "Team wiki", Description: "Pages that everyone in the project can edit.", Project: "default", State: api.TeamRunning, CanOpen: true, ReadyAt: ptr(at("08:20:09")), Manage: &teamDetails}
	teamDetails   = api.TeamAppDetails{Template: "wiki", Version: 2, Latest: 2, Previous: 1, Settings: teamSettings, Secrets: []string{"ADMIN_PASSWORD"}, Run: "w5e3k7i2q6", Node: "lab-2", FilesOn: "lab-2", FilesSize: 340 << 20,
		CreatedBy: "root", CreatedAt: at("08:04:31"), Spec: api.RunSpec{Name: "Team wiki", Image: "ghcr.io/acme/wiki:2.1", Env: teamSettings.Env, CPUs: 1, Memory: 1 << 30, Disk: 10 << 30, OnNodeLoss: "rerun", Outputs: "/outputs",
			Workspace: "wiki", WorkspacePath: "/data", App: &api.App{Template: "wiki", Version: 2, Port: 8080, Ready: "/healthz", Open: "/", Directory: "/data"}}}
	stoppedTeamApp = func() api.TeamApp {
		a, d := teamApp, teamDetails
		d.Node = ""
		a.State, a.ReadyAt, a.Manage = api.TeamStopped, nil, &d
		return a
	}()

	workspace = api.Workspace{Name: "main", Nodes: []string{"lab-1"}, Runs: []string{runID}, Size: 12 << 30,
		Created: ptr(at("08:47:30")), LastUsed: ptr(at("09:15:02"))}
	shared = api.Workspace{Name: "shared/lab", Shared: true, Nodes: []string{"lab-1", "lab-2"}}

	pool = api.Pool{Nodes: 3, Ready: 2, Offered: api.Amount{CPUs: 48, Memory: 192 << 30, Disk: 800 << 30, GPUs: 2},
		Reserved: api.Amount{CPUs: 6, Memory: 20 << 30, Disk: 22 << 30, GPUs: 1},
		Free:     api.Amount{CPUs: 42, Memory: 172 << 30, Disk: 778 << 30, GPUs: 1},
		Largest:  api.Amount{CPUs: 28, Memory: 112 << 30, Disk: 583 << 30, GPUs: 1}, LargestNode: "lab-1"}
	node = api.Node{ID: "n4x7c2v3b5", Name: "lab-1", State: api.NodeReady,
		Info: api.NodeInfo{CPUs: 64, Memory: 256 << 30, OS: "linux", Arch: "amd64", Runtime: "Ubuntu 24.04.3 LTS / 28.3.2", Agent: "0.4.0", Level: 1,
			Offer: api.Offer{Amount: api.Amount{CPUs: 32, Memory: 128 << 30, Disk: 600 << 30, GPUs: 2}, Shares: []string{"lab"}},
			GPUs:  []api.GPU{gpu, {ID: exampleB, Model: gpu.Model, Memory: gpu.Memory}}},
		Reserved: api.Amount{CPUs: 4, Memory: 16 << 30, Disk: 17 << 30, GPUs: 1}, Holds: []api.Hold{hold}, ActiveRuns: 1,
		Workspaces: 1, WorkspaceDisk: 12 << 30, LastSeenAt: ptr(at("10:20:00"))}
	lending = api.Lending{Hours: []string{"18:00-08:00", "sat,sun"}, AtEnd: "finish", Until: ptr(at("08:00:00"))}
	hold    = api.Hold{Run: runID, Name: "train", User: "ann", Mine: true, State: api.Running,
		Amount: api.Amount{CPUs: 4, Memory: 16 << 30, Disk: 5 << 30, GPUs: 1}, Devices: []string{exampleA}, Use: &use, GPUPercent: ptr(94)}
	loadHistory = api.LoadHistory{Now: loadAt("10:20:00", 6, 20<<30, 1, 3.8, 9728<<20, 0.94), Every: api.Duration(10 * time.Minute),
		Points: []api.Load{loadAt("09:50:00", 6, 20<<30, 1, 3.7, 9<<30, 0.91), loadAt("10:00:00", 6, 20<<30, 1, 3.8, 9<<30, 0.93)}}
	event = api.Event{At: at("09:15:09"), What: "started", Node: "lab-1", Run: runID, Name: "train", User: "ann"}

	user       = api.User{Name: "ann", Role: "member", Password: true, Projects: []string{"default", "imaging"}, Created: ptr(at("08:40:12"))}
	me         = api.Me{User: user}
	identity   = api.Identity{UID: 5012, GID: 5000, Groups: []int{5100}}
	userChange = api.UserChange{Disabled: ptr(true)}
	signInCode = api.SignInCode{User: "ann", Code: "EXAMPLE", ExpiresAt: at("08:40:12").AddDate(0, 0, 3)}
	token      = api.Token{ID: "m2x4k5c7w3", Name: "nightly report", CreatedAt: at("08:50:00"), ExpiresAt: at("08:50:00").AddDate(0, 0, 90),
		LastUsed: ptr(at("10:00:01"))}
	newToken = func() api.Token { t := token; t.Token, t.LastUsed = "cfab_EXAMPLE", nil; return t }()

	project = api.Project{Name: "imaging", Quota: api.Quota{CPUs: 32, Memory: 128 << 30, GPUs: 1}, Used: api.Quota{CPUs: 8, Memory: 32 << 30, Runs: 2},
		Queued: 1, Members: []string{"ann", "ben"}}
	newProject = api.Project{Name: "imaging", Quota: project.Quota, Members: []string{}}

	joinToken        = api.JoinToken{Token: "cfj_EXAMPLE", ExpiresAt: at("11:20:00")}
	serverInfo       = api.ServerInfo{Version: "0.4.0", MaxUpload: 1 << 30, Fingerprint: strings.Repeat("3f8a51c7", 8), Install: install.Command("0.4.0")}
	storage          = api.Storage{Keep: api.Keep{LogDays: 365, OutputDays: 90}, Logs: 310 << 20, Outputs: 48 << 30, Sent: 2 << 30, Free: ptr(api.Bytes(412 << 30))}
	imageLogin       = api.ImageLogin{Registry: "ghcr.io/acme", User: "acme-bot", Projects: []string{"imaging"}, ChangedBy: "root", ChangedAt: at("08:05:10"), UsedAt: ptr(at("09:15:03"))}
	imageLoginChange = api.ImageLoginChange{User: "acme-bot", Password: "EXAMPLE", Projects: []string{"imaging"}}
	metricsToken     = api.MetricsToken{Token: "cfab_metrics_EXAMPLE", CA: "-----BEGIN CERTIFICATE-----\n…\n-----END CERTIFICATE-----\n", ServerName: "cfab-server.internal"}
	auditEntry       = api.AuditEntry{Seq: 1204, At: at("09:15:02"), User: "ann", Action: "run.submit", Target: runID,
		Detail: "docker.io/library/python:3.12-slim-bookworm in project default", From: "192.0.2.17"}
)

func loadAt(clock string, cpus float64, memory api.Bytes, gpus, usedCPUs float64, usedMemory api.Bytes, usedGPUs float64) api.Load {
	return api.Load{At: at(clock), Offered: api.Share{CPUs: 48, Memory: 192 << 30, GPUs: 2}, Reserved: api.Share{CPUs: cpus, Memory: memory, GPUs: gpus},
		Used: api.Share{CPUs: usedCPUs, Memory: usedMemory, GPUs: usedGPUs}}
}
