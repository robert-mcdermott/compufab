package api

import (
	"fmt"
	"slices"
	"strings"
)

// GPU is one graphics processor of a machine. Runs get whole ones.
type GPU struct {
	ID     string `json:"id"` // As its driver names it: "GPU-" and a UUID.
	Model  string `json:"model"`
	Memory Bytes  `json:"memory,omitempty"` // Its own, or 0 if it has none.
	// SharesMemory means that it works in the machine's memory. What runs use
	// on it is then no longer there for others.
	SharesMemory bool   `json:"shares_memory,omitempty"`
	Kept         bool   `json:"kept,omitempty"`    // Its owner does not offer it.
	Problem      string `json:"problem,omitempty"` // Why it cannot be used, if so.
	InUse        bool   `json:"in_use,omitempty"`  // A run holds it. Only the server knows.
}

// String names the GPU for people.
func (g GPU) String() string {
	if g.SharesMemory {
		return g.Model + ", uses the machine's memory"
	} else if g.Memory > 0 {
		return g.Model + " with " + g.Memory.Human()
	}
	return g.Model
}

// Usable reports whether runs may have it.
func (g GPU) Usable() bool { return !g.Kept && g.Problem == "" }

// GPUUse is how much a run makes of the GPUs it holds.
type GPUUse struct {
	Percent    int   `json:"percent"` // How busy they were in the last minute, and on average so far.
	Average    int   `json:"average"`
	Memory     Bytes `json:"memory"` // On all of them together, now and at most so far.
	MostMemory Bytes `json:"most_memory"`
}

const maxGPUs = 64

func (s *RunSpec) checkGPUs() error {
	switch {
	case s.GPUs < 0 || s.GPUs > maxGPUs:
		return &FieldError{"gpus", fmt.Sprintf("must be between 0 and %d", maxGPUs)}
	case s.GPUs == 0 && s.GPUModel != "":
		return &FieldError{"gpu_model", "needs gpus to be at least 1"}
	case s.GPUs == 0 && s.GPUMemory != 0:
		return &FieldError{"gpu_memory", "needs gpus to be at least 1"}
	case s.GPUModel != "" && len(modelWords(s.GPUModel)) == 0 || len(s.GPUModel) > 100:
		return &FieldError{"gpu_model", `must be a model such as "A100"`}
	}
	return nil
}

// MemoryOn is how much of a machine's memory the run holds there. If its GPUs
// have none of their own, what it asks for on them is taken from there too.
func (s RunSpec) MemoryOn(gpus []GPU) Bytes {
	if slices.ContainsFunc(gpus, func(g GPU) bool { return g.SharesMemory }) {
		return s.Memory + Bytes(s.GPUs)*s.GPUMemory
	}
	return s.Memory
}

// IsModel reports whether a GPU is of the model that someone asks for. Whole
// words count, so "A100" finds an "A100-SXM4-80GB", but "L4" no "L40S".
func (g GPU) IsModel(want string) bool {
	has, words := modelWords(g.Model), modelWords(want)
	for ; len(has) >= len(words); has = has[1:] {
		if slices.Equal(has[:len(words)], words) {
			return true
		}
	}
	return false
}

func modelWords(s string) []string {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r == ' ' || r == '-' || r == '_' })
	if len(words) > 0 && words[0] == "nvidia" {
		words = words[1:]
	}
	return words
}

// GPUText is a number of GPUs in words.
func GPUText(n int) string {
	if n == 1 {
		return "1 GPU"
	}
	return fmt.Sprintf("%d GPUs", n)
}

// GPURequest describes the GPUs that a run asks for, or is empty if it asks
// for none.
func (s RunSpec) GPURequest() string {
	if s.GPUs == 0 {
		return ""
	}
	out := GPUText(s.GPUs)
	if s.GPUModel != "" {
		out += " of model " + s.GPUModel
	}
	if s.GPUMemory > 0 {
		out += " with " + s.GPUMemory.Human()
		if s.GPUs > 1 {
			out += " each"
		}
	}
	return out
}

// Suits reports whether someone who asks for a model and an amount of memory
// can use g. Cards have a little less than what they are sold as, so one with
// 24 GB counts as having 24 GiB.
func (g GPU) Suits(model string, memory Bytes) bool {
	const sold = float64(1<<30) / 1e9
	return g.IsModel(model) && (g.SharesMemory || float64(g.Memory)*sold >= float64(memory))
}
