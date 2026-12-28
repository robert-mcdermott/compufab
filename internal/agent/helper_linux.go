package agent

import (
	"bytes"
	"debug/elf"
	"errors"
	"os"
)

// ownHelper is cfab itself, started as "cfab relay".
func ownHelper() ([]byte, error) {
	data, err := os.ReadFile("/proc/self/exe") // Works even while cfab is being replaced.
	if err != nil {
		return nil, err
	}
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP { // It would need this machine's libraries, which images do not have.
			return nil, errors.New("its cfab was built with cgo; build it with CGO_ENABLED=0 to run apps")
		}
	}
	return data, nil
}
