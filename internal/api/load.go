package api

import "time"

// This file has what people see of how the pool is used.

// Use is what a run takes of its machine at this moment. What it does with
// GPUs is measured apart. See GPUUse.
type Use struct {
	CPUs   float64 `json:"cpus"`
	Memory Bytes   `json:"memory"`
}

// Hold is what one run has reserved on a machine. Whose it is stays out,
// unless the person who asks may see the run.
type Hold struct {
	Run  string `json:"run,omitempty"`
	Name string `json:"name,omitempty"`
	User string `json:"user,omitempty"`
	Mine bool   `json:"mine,omitempty"`

	TeamApp string `json:"team_app,omitempty"` // The app of a team that it belongs to, if so.

	State State `json:"state"`
	Amount
	Devices []string `json:"devices,omitempty"` // The IDs of its GPUs.

	Use        *Use `json:"use,omitempty"`         // Once measured.
	GPUPercent *int `json:"gpu_percent,omitempty"` // How busy its GPUs are, on average over all of them.
}

// Share is some capacity, on average over a stretch of time.
type Share struct {
	CPUs   float64 `json:"cpus"`
	Memory Bytes   `json:"memory"`
	GPUs   float64 `json:"gpus"`
}

// Load is what the ready machines offered, what of that was reserved, and what
// the runs really used.
type Load struct {
	At       time.Time `json:"at"`
	Offered  Share     `json:"offered"`
	Reserved Share     `json:"reserved"`
	Used     Share     `json:"used"`
}

// LoadHistory is the load now, and over the last day. A stretch is missing if
// the server did not run then.
type LoadHistory struct {
	Now    Load     `json:"now"`
	Every  Duration `json:"every"` // How long each stretch is.
	Points []Load   `json:"points"`
}

// Event is something that happened to a run or a machine lately.
type Event struct {
	At   time.Time `json:"at"`
	What string    `json:"what"` // "started", or how a run ended; "joined", "drained", "resumed", "removed" or "lost" for a machine.
	Node string    `json:"node,omitempty"`

	Run       string     `json:"run,omitempty"`
	Name      string     `json:"name,omitempty"`
	User      string     `json:"user,omitempty"`
	TeamApp   string     `json:"team_app,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"` // Of a run that ended.
}
