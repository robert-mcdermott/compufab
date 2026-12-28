// This program makes the files of a release, on any system that has Go:
//
//	go run ./packaging 0.1.0
//
// They end up in dist/v0.1.0. A version that is to come before another, such
// as a test version, looks like this: 0.1.0-rc.1.
//
// It can also make Debian packages, which are not part of a release for now:
//
//	go run ./packaging deb 0.1.0
//
// They end up in dist. There, a test version has a tilde: 0.1.0~rc1.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"compufab/internal/install"
)

//go:embed install.sh postinst prerm postrm
var files embed.FS

const control = `Package: compufab
Version: %s
Architecture: %s
Maintainer: The CompuFab project <https://github.com/robert-mcdermott/compufab>
Installed-Size: %d
Depends: passwd
Suggests: docker-ce | docker.io | podman
Section: admin
Priority: optional
Homepage: https://github.com/robert-mcdermott/compufab
Description: pools the CPU, memory, disk and GPUs of ordinary computers
 People submit jobs and open web applications from one portal, without needing
 to know which machine does the work. This package has the server, the agent
 for each machine of the pool, and the command line. Nothing runs until the
 machine is made a server or joins a pool.
`

func main() {
	if err := build(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "packaging:", err)
		os.Exit(1)
	}
}

func build(args []string) error {
	switch {
	case len(args) == 1 && install.Released(args[0]):
		return release(args[0])
	case len(args) == 2 && args[0] == "deb" && regexp.MustCompile(`^[0-9][0-9A-Za-z.+~]*$`).MatchString(args[1]):
		return packages(args[1])
	}
	return errors.New("expected a version, such as: go run ./packaging 0.1.0")
}

// release makes an archive for each kind of machine, the script that installs
// one, and the list of checksums.
func release(version string) error {
	at, legal, err := source()
	if err != nil {
		return err
	}
	dir := filepath.Join("dist", "v"+version)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	script := bytes.Replace(packed("install.sh"), []byte("\nrelease= #"), []byte("\nrelease="+version+" #"), 1)
	if bytes.Equal(script, packed("install.sh")) {
		return errors.New("install.sh has no place for the version")
	}
	list := []entry{{"install.sh", 0o755, script}}
	for _, system := range []string{"linux", "darwin"} {
		for _, arch := range []string{"amd64", "arm64"} {
			binary, err := compile(version, system, arch)
			if err != nil {
				return err
			}
			contents := []entry{{"cfab", 0o755, binary}, {"LICENSES.txt", 0o644, legal}}
			list = append(list, entry{install.Archive(version, system, arch), 0o644, archive(contents, at, "")})
		}
	}
	binary, err := compile(version, "windows", "amd64") // For the command line only.
	if err != nil {
		return err
	}
	list = append(list, entry{"cfab_" + version + "_windows_amd64.zip", 0o644, zipped([]entry{{"cfab.exe", 0o755, binary}, {"LICENSES.txt", 0o644, legal}}, at)})
	var sums bytes.Buffer
	for _, f := range list {
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(f.data), f.name)
	}
	for _, f := range append(list, entry{install.Sums, 0o644, sums.Bytes()}) {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.data, os.FileMode(f.mode)); err != nil {
			return err
		}
	}
	fmt.Print(dir, "\n", sums.String())
	return nil
}

// source tells when the source was last changed, so that the same source makes
// the same files, and the licenses of what is in it.
func source() (at time.Time, legal []byte, err error) {
	at = time.Now()
	if out, err := exec.Command("git", "log", "-1", "--format=%ct").Output(); err == nil { // So that the same source makes the same package.
		if s, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil {
			at = time.Unix(s, 0)
		}
	}
	legal, err = licenses()
	return at, legal, err
}

func compile(version, system, arch string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "cfab-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	args := []string{"-ldflags", "-s -w -X main.version=" + version}
	var helper []byte
	if system == "darwin" { // Its agent needs a Linux program for apps. See internal/agent/helper.
		if helper, err = goBuild(filepath.Join(dir, "relay"), "linux", arch, "./internal/agent/relay", "-ldflags", "-s -w"); err != nil {
			return nil, err
		}
		helper = packedUp(helper)
		// The overlay adds it to what the compiler sees, without changing the source.
		here, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		added, overlay := filepath.Join(dir, "relay.gz"), filepath.Join(dir, "overlay.json")
		list, err := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(here, "internal/agent/helper/relay.gz"): added}})
		if err := errors.Join(err, os.WriteFile(added, helper, 0o644), os.WriteFile(overlay, list, 0o644)); err != nil {
			return nil, err
		}
		args = append(args, "-overlay", overlay)
	}
	program, err := goBuild(filepath.Join(dir, "cfab"), system, arch, "./cmd/cfab", args...)
	if err == nil && !bytes.Contains(program, helper) {
		err = errors.New("the program for " + system + " lacks its helper for apps")
	}
	return program, err
}

func goBuild(program, system, arch, source string, args ...string) ([]byte, error) {
	c := exec.Command("go", append(append([]string{"build", "-trimpath", "-o", program}, args...), source)...)
	c.Env = append(os.Environ(), "GOOS="+system, "GOARCH="+arch, "CGO_ENABLED=0")
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(program)
}

func packedUp(data []byte) []byte {
	var out bytes.Buffer
	z, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
	z.Write(data) // Writing to memory does not fail.
	z.Close()
	return out.Bytes()
}

func packages(version string) error {
	at, legal, err := source()
	if err != nil {
		return err
	}
	if err := os.MkdirAll("dist", 0o755); err != nil {
		return err
	}
	for _, arch := range []string{"amd64", "arm64"} {
		binary, err := compile(version, "linux", arch)
		if err != nil {
			return err
		}
		contents := []entry{
			{"etc/cfab/agent.conf", 0o644, install.File("agent.conf")},
			{"etc/cfab/server.conf", 0o644, install.File("server.conf")},
			{"usr/bin/cfab", 0o755, binary},
			{"usr/lib/systemd/system/cfab-agent.service", 0o644, install.File("cfab-agent.service")},
			{"usr/lib/systemd/system/cfab-server.service", 0o644, install.File("cfab-server.service")},
			{"usr/share/doc/compufab/copyright", 0o644, legal},
		}
		size := 0
		for _, f := range contents {
			size += (len(f.data) + 1023) / 1024
		}
		about := []entry{
			{"control", 0o644, fmt.Appendf(nil, control, version, arch, size)},
			{"conffiles", 0o644, []byte("/etc/cfab/agent.conf\n/etc/cfab/server.conf\n")},
			{"postinst", 0o755, packed("postinst")},
			{"prerm", 0o755, packed("prerm")},
			{"postrm", 0o755, packed("postrm")},
		}
		name := filepath.Join("dist", fmt.Sprintf("compufab_%s_%s.deb", version, arch))
		if err := os.WriteFile(name, deb(about, contents, at), 0o644); err != nil {
			return err
		}
		fmt.Println(name)
	}
	return nil
}

type entry struct {
	name string
	mode int64
	data []byte
}

func packed(name string) []byte {
	b, err := files.ReadFile(name)
	if err != nil {
		panic(err) // It is part of this program.
	}
	return b
}

// deb is a package in the format that deb(5) describes: an "ar" archive of a
// version number and two compressed tar archives.
func deb(control, contents []entry, at time.Time) []byte {
	out := bytes.NewBufferString("!<arch>\n")
	for _, f := range []entry{
		{name: "debian-binary", data: []byte("2.0\n")},
		{name: "control.tar.gz", data: archive(control, at, "./")},
		{name: "data.tar.gz", data: archive(contents, at, "./")},
	} {
		fmt.Fprintf(out, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", f.name, at.Unix(), 0, 0, "100644", len(f.data))
		out.Write(f.data)
		if len(f.data)%2 == 1 {
			out.WriteByte('\n')
		}
	}
	return out.Bytes()
}

// archive holds the files, all owned by root. With a prefix, which packages
// need, it also has the directories they are in.
func archive(list []entry, at time.Time, prefix string) []byte {
	var out bytes.Buffer
	z, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
	t := tar.NewWriter(z)
	add := func(h tar.Header, data []byte) {
		h.ModTime, h.Uname, h.Gname, h.Format, h.Size = at, "root", "root", tar.FormatGNU, int64(len(data))
		err := t.WriteHeader(&h)
		if err == nil {
			_, err = t.Write(data)
		}
		if err != nil {
			panic(err) // Writing to memory does not fail.
		}
	}
	seen := map[string]bool{}
	for _, f := range list {
		var dirs []string
		for d := path.Dir(f.name); prefix != "" && !seen[d]; d = path.Dir(d) {
			seen[d], dirs = true, append(dirs, d)
			if d == "." {
				break
			}
		}
		for _, d := range slices.Backward(dirs) {
			add(tar.Header{Typeflag: tar.TypeDir, Name: strings.TrimSuffix(prefix+d+"/", "./"), Mode: 0o755}, nil)
		}
		add(tar.Header{Typeflag: tar.TypeReg, Name: prefix + f.name, Mode: f.mode}, f.data)
	}
	if err := errors.Join(t.Close(), z.Close()); err != nil {
		panic(err)
	}
	return out.Bytes()
}

func zipped(list []entry, at time.Time) []byte {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range list {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: at.UTC()})
		if err == nil {
			_, err = w.Write(f.data)
		}
		if err != nil {
			panic(err) // Writing to memory does not fail.
		}
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

// licenses are those of CompuFab and of everything that is built into it.
func licenses() ([]byte, error) {
	list, err := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}", "./cmd/cfab").Output()
	if err != nil {
		return nil, fmt.Errorf("listing what is built in: %w", err)
	}
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimSpace(string(list)), "\n")
	slices.Sort(parts)
	parts = append([]string{"CompuFab\t.", "Go\t" + strings.TrimSpace(string(root))}, slices.Compact(parts)...)
	var out bytes.Buffer
	for _, p := range parts {
		name, dir, _ := strings.Cut(p, "\t")
		found, err := filepath.Glob(filepath.Join(dir, "LICENSE*"))
		if err != nil || len(found) == 0 {
			return nil, fmt.Errorf("no license found for %s in %q", name, dir)
		}
		for _, f := range found {
			b, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&out, "==== %s: %s\n\n%s\n\n", name, filepath.Base(f), bytes.TrimSpace(b))
		}
	}
	return out.Bytes(), nil
}
