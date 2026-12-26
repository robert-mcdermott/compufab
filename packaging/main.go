// This program makes the Debian packages, on any system that has Go:
//
//	go run ./packaging 0.1.0
//
// They end up in dist, one for each kind of processor. A version that is to
// come before another, such as a test version, has a tilde: 0.1.0~rc1.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"embed"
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
)

//go:embed *.service *.conf postinst prerm postrm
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
	if len(args) != 1 || !regexp.MustCompile(`^[0-9][0-9A-Za-z.+~]*$`).MatchString(args[0]) {
		return errors.New("expected a version, such as: go run ./packaging 0.1.0")
	}
	version, at := args[0], time.Now()
	if out, err := exec.Command("git", "log", "-1", "--format=%ct").Output(); err == nil { // So that the same source makes the same package.
		if s, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil {
			at = time.Unix(s, 0)
		}
	}
	legal, err := licenses()
	if err != nil {
		return err
	}
	if err := os.MkdirAll("dist", 0o755); err != nil {
		return err
	}
	for _, arch := range []string{"amd64", "arm64"} {
		program := filepath.Join("dist", "cfab-linux-"+arch)
		c := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w -X main.version="+version, "-o", program, "./cmd/cfab")
		c.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			return err
		}
		binary, err := os.ReadFile(program)
		if err != nil {
			return err
		}
		contents := []entry{
			{"etc/cfab/agent.conf", 0o644, packed("agent.conf")},
			{"etc/cfab/server.conf", 0o644, packed("server.conf")},
			{"usr/bin/cfab", 0o755, binary},
			{"usr/lib/systemd/system/cfab-agent.service", 0o644, packed("cfab-agent.service")},
			{"usr/lib/systemd/system/cfab-server.service", 0o644, packed("cfab-server.service")},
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
		{name: "control.tar.gz", data: archive(control, at)},
		{name: "data.tar.gz", data: archive(contents, at)},
	} {
		fmt.Fprintf(out, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", f.name, at.Unix(), 0, 0, "100644", len(f.data))
		out.Write(f.data)
		if len(f.data)%2 == 1 {
			out.WriteByte('\n')
		}
	}
	return out.Bytes()
}

// archive holds the files and the directories they are in, all owned by root.
func archive(list []entry, at time.Time) []byte {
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
		for d := path.Dir(f.name); !seen[d]; d = path.Dir(d) {
			seen[d], dirs = true, append(dirs, d)
			if d == "." {
				break
			}
		}
		for _, d := range slices.Backward(dirs) {
			add(tar.Header{Typeflag: tar.TypeDir, Name: strings.TrimSuffix("./"+d+"/", "./"), Mode: 0o755}, nil)
		}
		add(tar.Header{Typeflag: tar.TypeReg, Name: "./" + f.name, Mode: f.mode}, f.data)
	}
	if err := errors.Join(t.Close(), z.Close()); err != nil {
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
