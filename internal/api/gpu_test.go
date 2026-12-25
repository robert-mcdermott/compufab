package api

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestGPUModels(t *testing.T) {
	for _, x := range []struct {
		has, want string
		ok        bool
	}{
		{"A100-SXM4-80GB", "A100", true}, {"A100-SXM4-80GB", "a100-sxm4", true}, {"A100-SXM4-80GB", "NVIDIA A100", true},
		{"GeForce RTX 4090", "RTX 4090", true}, {"GeForce RTX 4090", "4090", true}, {"GeForce RTX 4090", "RTX 409", false},
		{"L40S", "L4", false}, {"L40S", "l40s", true}, {"L4", "L40S", false}, {"GB10", "", true}, {"RTX A6000", "A6000 RTX", false},
	} {
		if got := (GPU{Model: x.has}).IsModel(x.want); got != x.ok {
			t.Errorf("is %q a %q: %v", x.has, x.want, got)
		}
	}
	const mib, gib = 1 << 20, 1 << 30
	for _, x := range []struct {
		gpu  GPU
		want Bytes
		ok   bool
	}{
		// What the drivers of real cards report, and what the cards are sold as.
		{GPU{Memory: 46068 * mib}, 48 * gib, true}, {GPU{Memory: 24564 * mib}, 24 * gib, true}, {GPU{Memory: 23034 * mib}, 24 * gib, true},
		{GPU{Memory: 40536 * mib}, 40 * gib, true}, {GPU{Memory: 40536 * mib}, 48 * gib, false}, {GPU{Memory: 24564 * mib}, 32 * gib, false},
		{GPU{SharesMemory: true}, 100 * gib, true}, {GPU{Memory: 1 * gib}, 0, true},
	} {
		if got := x.gpu.Suits("", x.want); got != x.ok {
			t.Errorf("%s for %s: %v", x.gpu.Memory.Human(), x.want.Human(), got)
		}
	}
}

func TestGPURequests(t *testing.T) {
	for body, field := range map[string]string{
		`{"image":"i","gpus":2,"gpu_model":"A100","gpu_memory":"40GiB"}`: "",
		`{"image":"i","gpus":-1}`:                                       "gpus",
		`{"image":"i","gpus":65}`:                                       "gpus",
		`{"image":"i","gpu_model":"A100"}`:                              "gpu_model",
		`{"image":"i","gpu_memory":"1GiB"}`:                             "gpu_memory",
		`{"image":"i","gpus":1,"gpu_model":" - "}`:                      "gpu_model",
		`{"image":"i","gpus":1,"env":{"NVIDIA_VISIBLE_DEVICES":"all"}}`: "env",
	} {
		var s RunSpec
		if err := json.Unmarshal([]byte(body), &s); err != nil {
			t.Fatal(err)
		}
		var bad *FieldError
		if err := s.Normalize(); errors.As(err, &bad) != (field != "") || bad != nil && bad.Field != field {
			t.Errorf("%s: %v", body, err)
		}
	}
	s := RunSpec{Memory: 4, GPUs: 2, GPUMemory: 3, GPUModel: "A100"}
	if own, shared := s.MemoryOn([]GPU{{Memory: 9}}), s.MemoryOn([]GPU{{SharesMemory: true}}); own != 4 || shared != 10 {
		t.Error(own, shared)
	}
	if got := (RunSpec{GPUs: 2, GPUMemory: 40 << 30, GPUModel: "A100"}).GPURequest(); got != "2 GPUs of model A100 with 40 GiB each" {
		t.Error(got)
	}
}
