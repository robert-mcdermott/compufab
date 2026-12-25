package api

import (
	"encoding/json"
	"testing"
)

func TestBytes(t *testing.T) {
	for in, want := range map[string]Bytes{
		"512MiB": 512 << 20, "1.5GiB": 3 << 29, "512m": 512 << 20, "2G": 2 << 30, "1 TiB": 1 << 40, "1000": 1000, "0": 0,
	} {
		got, err := ParseBytes(in)
		if err != nil || got != want {
			t.Errorf("%s: got %d %v", in, got, err)
		}
		var back Bytes
		if b, _ := json.Marshal(got); json.Unmarshal(b, &back) != nil || back != got {
			t.Errorf("%s: does not survive JSON", in)
		}
	}
	for _, in := range []string{"", "2GB", "lots", "-1", "NaN", "Inf", "1e30", "MiB"} {
		if got, err := ParseBytes(in); err == nil {
			t.Errorf("%q: accepted as %d", in, got)
		}
	}
}
