package agent

import (
	"bytes"
	"compress/gzip"
	"embed"
	"errors"
	"io"
	"sync"
)

// On a Mac, containers run Linux in a virtual machine, where cfab itself cannot
// run. So this has a small Linux program for the same kind of processor.
//
//go:generate sh -c "CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o helper/relay ./relay && gzip -9nf helper/relay"
//go:embed helper
var helper embed.FS

var ownHelper = sync.OnceValues(func() ([]byte, error) {
	packed, err := helper.ReadFile("helper/relay.gz")
	if err != nil {
		return nil, errors.New("its cfab was built without the helper for apps; run go generate ./internal/agent, and build it again")
	}
	z, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(z)
})
