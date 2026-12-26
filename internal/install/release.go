package install

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Releases is where they are. Every release has an archive for each kind of
// machine, the script that installs one, and a list of checksums:
//
//	download/v0.1.0/cfab_0.1.0_linux_amd64.tar.gz
//	download/v0.1.0/install.sh
//	download/v0.1.0/SHA256SUMS
//	latest/download/                  the same files of the latest release
//
// A copy with the same directories works too, also one that is not on the
// web, with an address such as file:///srv/compufab.
const Releases = "https://github.com/robert-mcdermott/compufab/releases"

// Sums is the list of checksums. The names of the files in it tell which
// release it belongs to.
const Sums = "SHA256SUMS"

// Archive is the name of the file for one kind of machine.
func Archive(version, system, arch string) string {
	return fmt.Sprintf("cfab_%s_%s_%s.tar.gz", version, system, arch)
}

// Command installs this version for everyone on a Linux machine. It is empty
// for a version that is not a release.
func Command(version string) string {
	if !Released(version) {
		return ""
	}
	return "curl -fsSL " + Releases + "/download/v" + version + "/install.sh | sudo sh"
}

var released = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$`)

// Released tells whether this can be the version of a release. Programs that
// people build themselves have none.
func Released(version string) bool { return released.MatchString(version) }

// Compare is negative if a is the older release. 0.2.0-rc.1 comes before 0.2.0.
func Compare(a, b string) int {
	a, preA, _ := strings.Cut(a, "-")
	b, preB, _ := strings.Cut(b, "-")
	if c := compareParts(a, b); c != 0 || preA == preB {
		return c
	}
	if preA == "" || preB == "" {
		return cmp.Compare(len(preB), len(preA)) // The one without is the finished one.
	}
	return compareParts(preA, preB)
}

func compareParts(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		m, err1 := strconv.Atoi(x[i])
		n, err2 := strconv.Atoi(y[i])
		c := cmp.Compare(x[i], y[i])
		switch {
		case err1 == nil && err2 == nil:
			c = cmp.Compare(m, n)
		case err1 == nil:
			c = -1 // Numbers come before words.
		case err2 == nil:
			c = 1
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(x), len(y))
}

// Source gets releases.
type Source struct {
	base string
	http *http.Client
}

// From uses the given address, or the usual one if it is empty.
func From(base string) *Source {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 30 * time.Second
	t.RegisterProtocol("file", http.NewFileTransport(http.Dir("/")))
	return &Source{strings.TrimRight(cmp.Or(base, Releases), "/"), &http.Client{Transport: t, Timeout: 15 * time.Minute,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 10 || r.URL.Scheme != "https" && r.URL.Scheme != via[0].URL.Scheme {
				return errors.New("the address leads somewhere unsafe")
			}
			return nil
		}}}
}

// Release is one that is there for this kind of machine.
type Release struct {
	Version string
	file    string
	sum     string
}

var errMissing = errors.New("not found")

// Find looks for a release, or for the latest one if version is empty.
func (s *Source) Find(ctx context.Context, version string) (r Release, err error) {
	address := s.base + "/latest/download/" + Sums
	if version != "" {
		if !Released(version) {
			return r, fmt.Errorf("%q is not the version of a release; they look like 0.1.0", version)
		}
		address = s.base + "/download/v" + version + "/" + Sums
	}
	list, err := s.get(ctx, address, 1<<20)
	if errors.Is(err, errMissing) {
		if version == "" {
			return r, fmt.Errorf("there is no release at %s", s.base)
		}
		return r, fmt.Errorf("there is no release %s at %s", version, s.base)
	} else if err != nil {
		return r, err
	}
	for l := bufio.NewScanner(bytes.NewReader(list)); l.Scan(); {
		sum, file, _ := strings.Cut(l.Text(), "  ")
		v, ok := strings.CutPrefix(file, "cfab_")
		v, _, _ = strings.Cut(v, "_")
		if ok && Released(v) && len(sum) == 2*sha256.Size && file == Archive(v, runtime.GOOS, runtime.GOARCH) && (version == "" || version == v) {
			return Release{v, file, sum}, nil
		}
	}
	return r, fmt.Errorf("the release at %s has no program for %s on %s", address, runtime.GOOS, runtime.GOARCH)
}

// program downloads the release, checks it, and returns the program in it.
func (s *Source) program(ctx context.Context, r Release) ([]byte, error) {
	b, err := s.get(ctx, s.base+"/download/v"+r.Version+"/"+r.file, 1<<28)
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != r.sum {
		return nil, fmt.Errorf("%s arrived damaged: its checksum is wrong. Nothing was changed", r.file)
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if err != nil {
			return nil, fmt.Errorf("looking for the program in %s: %w", r.file, err)
		}
		if h.Name == "cfab" && h.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(t, 1<<30))
		}
	}
}

func (s *Source) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	q, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	a, err := s.http.Do(q)
	if err != nil {
		return nil, err
	}
	defer a.Body.Close()
	switch {
	case a.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%s: %w", address, errMissing)
	case a.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%s answers: %s", address, a.Status)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s is too large", address)
	}
	return b, err
}

// Switch replaces the program in dir with another release. That one sets up
// its own services and says what it does, because it knows best what it needs.
func (s *Source) Switch(ctx context.Context, r Release, dir string, out, errs io.Writer) error {
	b, err := s.program(ctx, r)
	if err != nil {
		return err
	}
	next, err := temporary(dir, b, 0o755)
	if err != nil {
		return err
	}
	defer os.Remove(next)
	said, err := exec.CommandContext(ctx, next, "version").CombinedOutput()
	if err != nil || strings.TrimSpace(string(said)) != "cfab "+r.Version {
		return fmt.Errorf("the new program does not work here (%v): %s. Nothing was changed", err, bytes.TrimSpace(said))
	}
	c := exec.CommandContext(ctx, next, "install", "--dir", filepath.Clean(dir))
	c.Stdout, c.Stderr = out, errs
	if err := c.Run(); err != nil {
		return fmt.Errorf("cfab %s could not finish: %w", r.Version, err)
	}
	return nil
}
