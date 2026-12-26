package api

import (
	"encoding/json"
	"testing"
	"time"
)

func TestOfferAllows(t *testing.T) {
	for _, x := range []struct {
		image string
		allow []string
		want  bool
	}{
		{"anything", nil, true},
		{"registry.example.org/a", []string{"registry.example.org/*"}, true},
		{"registry.example.org/team/a:1", []string{"registry.example.org/*"}, true},
		{"registry.example.org.evil.net/a", []string{"registry.example.org/*"}, false},
		{"evil.net/registry.example.org/a", []string{"registry.example.org/*"}, false},
		{"alpine", []string{"alpine"}, true},
		{"alpine:3", []string{"alpine", "busybox*"}, false},
		{"busybox:1", []string{"alpine", "busybox*"}, true},
		{"ubuntu.evil.net/x", []string{"ubuntu*"}, false},
		{"python:5000/evil/x", []string{"python:*"}, false},
		{"localhost/x", []string{"local*"}, false},
		{"nvidia/cuda", []string{"nvidia/*"}, true},
		{"nvidia.evil.net/cuda", []string{"nvidia*/*"}, false},
		{"evil.net/a.example.org/x", []string{"*.example.org/*"}, false},
		{"a.example.org/team/x", []string{"*.example.org/*"}, true},
		{"registry.example.org/a", []string{"*"}, true},
		{"registry.example.org/lab/cuda:1", []string{"*/cuda*"}, true},
	} {
		if got := (Offer{Images: x.allow}).Allows(x.image); got != x.want {
			t.Errorf("%s with %v: %v", x.image, x.allow, got)
		}
	}
}

func TestAssignmentID(t *testing.T) {
	for run, attempt := range map[string]int{"abcdefghij": 1, "a2c4e6g8i0": 2, "zzzzzzzzzz": 31} {
		if r, n, ok := ParseAssignment(AssignmentID(run, attempt)); r != run || n != attempt || !ok {
			t.Error(run, attempt, r, n, ok)
		}
	}
	for _, bad := range []string{"", "-", "abcdefghij-", "abcdefghij-0", "abcdefghij-1", "abcdefghij-02", "abcdefghij-+2", "abcdefghij--2", "abcdefghij-2-3",
		"../../etc/x", "ABCDEFGHIJ", "abcdefghij-99999999999999999999", "abc/defghi"} {
		if _, _, ok := ParseAssignment(bad); ok {
			t.Errorf("accepts %q", bad)
		}
	}
}

func TestDuration(t *testing.T) {
	for in, out := range map[string]string{"2h": "2h", "120m": "2h", "90m": "1h30m", "45s": "45s", "1h0m5s": "1h0m5s", "20m": "20m", "1500ms": "1.5s"} {
		var d Duration
		if err := json.Unmarshal([]byte(`"`+in+`"`), &d); err != nil || d.String() != out {
			t.Error(in, d, err)
		}
		if again, err := time.ParseDuration(d.String()); err != nil || Duration(again) != d {
			t.Error("does not survive a round trip:", in)
		}
	}
	for _, bad := range []string{`"soon"`, `5`, `""`, `{}`} {
		if json.Unmarshal([]byte(bad), new(Duration)) == nil {
			t.Error("accepts", bad)
		}
	}
}
