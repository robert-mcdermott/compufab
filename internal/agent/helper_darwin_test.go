package agent

import (
	"bytes"
	"debug/elf"
	"os"
	"runtime"
	"testing"
)

// The helper must run in any Linux container of a Mac: for the same processor,
// and without needing libraries.
func TestHelperForMacs(t *testing.T) {
	if _, err := os.Stat("helper/relay.gz"); err != nil {
		t.Skip("not built; see helper/README.md")
	}
	data, err := Helper()
	if err != nil {
		t.Fatal(err)
	}
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]elf.Machine{"arm64": elf.EM_AARCH64, "amd64": elf.EM_X86_64}[runtime.GOARCH]; f.Machine != want {
		t.Error(f.Machine, want)
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			t.Error("it needs libraries")
		}
	}
}
