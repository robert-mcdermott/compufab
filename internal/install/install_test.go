package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVersions(t *testing.T) {
	order := []string{"0.1.0-alpha", "0.1.0-rc.1", "0.1.0-rc.2", "0.1.0-rc.10", "0.1.0-rc.10.1", "0.1.0", "0.1.1", "0.2.0", "0.10.0", "1.0.0-1", "1.0.0-a", "1.0.0"}
	for i, a := range order {
		if !Released(a) {
			t.Errorf("%s is a version", a)
		}
		for j, b := range order {
			if got := Compare(a, b); got < 0 != (i < j) || got == 0 != (i == j) {
				t.Errorf("Compare(%s, %s) = %d", a, b, got)
			}
		}
	}
	for _, v := range []string{"", "dev", "v0.1.0", "0.1", "0.1.0.1", "01.1.0", "0.1.0-", "0.1.0-a..b", "0.1.0/../x", "0.1.0 ", "0.1.0\n", "0.1.0~rc1"} {
		if Released(v) || Command(v) != "" {
			t.Errorf("%q is no version of a release", v)
		}
	}
	if got := Command("0.1.0"); got != "curl -fsSL https://github.com/robert-mcdermott/compufab/releases/download/v0.1.0/install.sh | sudo sh" {
		t.Error(got)
	}
}

// packed is an archive with a program that is a small script.
func packed(program string) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for name, data := range map[string]string{"LICENSES.txt": "all of them", "cfab": program} {
		w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg})
		io.WriteString(w, data)
	}
	w.Close()
	z.Close()
	return b.Bytes()
}

// program behaves as cfab does when another version starts it.
func program(version string) string {
	return "#!/bin/sh\ncase $1 in version) echo cfab " + version + " ;; install) echo \"$@\"; cp \"$0\" \"$3/cfab\" ;; esac\n"
}

// releases answers like GitHub: the latest one is a redirect, and so is every file.
func releases(t *testing.T) (files map[string][]byte, address string) {
	files = map[string][]byte{}
	add := func(version, program string) {
		name := Archive(version, runtime.GOOS, runtime.GOARCH)
		b := packed(program)
		files["v"+version+"/"+name] = b
		files["v"+version+"/"+Sums] = fmt.Appendf(nil, "%064d  install.sh\n%064d  %s\n%x  %s\n", 1, 2, Archive(version, "plan9", "mips"), sha256.Sum256(b), name)
	}
	add("0.1.0", program("0.1.0"))
	add("0.2.0", program("0.2.0"))
	add("0.3.0-rc.1", program("0.2.9")) // Not what it says.
	mux := http.NewServeMux()
	mux.HandleFunc("/r/latest/download/{file}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/r/download/v0.2.0/"+r.PathValue("file"), http.StatusFound)
	})
	mux.HandleFunc("/r/download/{version}/{file}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/storage/"+r.PathValue("version")+"/"+r.PathValue("file"), http.StatusFound)
	})
	mux.HandleFunc("/storage/{file...}", func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.PathValue("file")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return files, s.URL + "/r/"
}

func TestUpdate(t *testing.T) {
	files, address := releases(t)
	ctx, dir := context.Background(), t.TempDir()
	old := []byte(program("0.0.9"))
	target := filepath.Join(dir, "cfab")
	if err := os.WriteFile(target, old, 0o755); err != nil {
		t.Fatal(err)
	}
	alone := func() {
		t.Helper()
		if list, _ := os.ReadDir(dir); len(list) != 1 {
			t.Errorf("something was left behind: %v", list)
		}
	}

	from := From(address)
	r, err := from.Find(ctx, "")
	if err != nil || r.Version != "0.2.0" {
		t.Fatal(r, err)
	}
	var out bytes.Buffer
	if err := from.Switch(ctx, r, dir, &out, &out); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != program("0.2.0") || out.String() != "install --dir "+dir+"\n" {
		t.Errorf("%s / %s", got, &out)
	}
	alone()

	r, err = from.Find(ctx, "0.1.0") // An older one, because someone wants it.
	if err != nil || from.Switch(ctx, r, dir, io.Discard, io.Discard) != nil {
		t.Fatal(r, err)
	}
	now, _ := os.ReadFile(target)
	if string(now) != program("0.1.0") {
		t.Error("did not go back")
	}

	fails := func(what, version, want string) {
		t.Helper()
		r, err := from.Find(ctx, version)
		if err == nil {
			err = from.Switch(ctx, r, dir, io.Discard, io.Discard)
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", what, err)
		}
		if got, _ := os.ReadFile(target); !bytes.Equal(got, now) {
			t.Errorf("%s: the program has changed", what)
		}
		alone()
	}
	fails("a release that is not there", "0.9.0", "there is no release 0.9.0 at")
	fails("a version that is none", "../../x", "is not the version of a release")
	fails("a program that is another version", "0.3.0-rc.1", "the new program does not work here")
	file := "v0.2.0/" + Archive("0.2.0", runtime.GOOS, runtime.GOARCH)
	good, sums := files[file], files["v0.2.0/"+Sums]
	files[file] = append(bytes.Clone(good), 0)
	fails("a damaged archive", "0.2.0", "its checksum is wrong")
	files[file] = nil
	delete(files, file)
	fails("a missing archive", "0.2.0", "not found")
	files[file] = good
	files["v0.2.0/"+Sums] = files["v0.1.0/"+Sums]
	fails("the list of another release", "0.2.0", "has no program for")
	files["v0.2.0/"+Sums] = []byte("<html>")
	fails("something else in place of the list", "", "has no program for")
	files["v0.2.0/"+Sums] = sums
	from = From(address + "nowhere")
	fails("no releases", "", "there is no release at")
}

// A copy of the releases can be on a disk.
func TestUpdateFromDisk(t *testing.T) {
	files, _ := releases(t)
	disk, dir := t.TempDir(), t.TempDir()
	for name, b := range files {
		to := filepath.Join(disk, "download", name)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.Mkdir(filepath.Join(disk, "latest"), 0o755)
	if err := os.Symlink("../download/v0.2.0", filepath.Join(disk, "latest", "download")); err != nil {
		t.Fatal(err)
	}
	from := From("file://" + disk)
	r, err := from.Find(context.Background(), "")
	if err != nil || r.Version != "0.2.0" {
		t.Fatal(r, err)
	}
	if err := from.Switch(context.Background(), r, dir, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := from.Find(context.Background(), "0.9.0"); err == nil || !strings.Contains(err.Error(), "there is no release 0.9.0") {
		t.Error(err)
	}
}

func TestUnsafeRedirect(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "from anyone on the way") }))
	defer plain.Close()
	safe := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer safe.Close()
	from := From(safe.URL)
	from.http.Transport = safe.Client().Transport
	if _, err := from.Find(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "somewhere unsafe") {
		t.Error(err)
	}
}

// Without administrator rights, everything goes to the user's home. The
// services themselves are tested by scripts/install-test.sh.
func TestInstallForOneself(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("this is for an ordinary user")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "none")) // So that it does not touch this user's services.
	t.Setenv("PATH", "/usr/bin:/bin")
	ctx := context.Background()
	dir, err := Dir()
	if err != nil || dir != home+"/.local/bin" {
		t.Fatal(dir, err)
	}
	d, err := Install(ctx, dir)
	if err != nil || !d.New || !d.Hidden || d.Program != dir+"/cfab" || len(d.Stopped) > 0 {
		t.Fatal(d, err)
	}
	self, _ := os.Executable()
	want, _ := os.ReadFile(self)
	if got, _ := os.ReadFile(d.Program); !bytes.Equal(got, want) {
		t.Error("the program is not this one")
	}
	if d.Services != hasSystemd() || (ServiceCommand("agent", false) != "") != d.Services {
		t.Error("services:", d.Services, ServiceCommand("agent", false))
	}
	if d.Services {
		config, _ := os.UserConfigDir()
		if b, _ := os.ReadFile(config + "/systemd/user/cfab@.service"); !strings.Contains(string(b), "\nExecStart="+d.Program+" %i $OPTIONS\n") {
			t.Errorf("%s", b)
		}
	}
	t.Setenv("PATH", "/usr/bin:/bin:"+dir)
	if d, err := Install(ctx, dir); err != nil || d.New || d.Hidden {
		t.Error("again:", d, err)
	}
	config, _ := os.UserConfigDir()
	if err := os.MkdirAll(config+"/cfab/agent", 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := Uninstall(ctx, dir)
	if err != nil || r.Services != d.Services || len(r.Kept) != 1 || r.Kept[0] != config+"/cfab" {
		t.Error(r, err)
	}
	if exists(d.Program) || ServiceCommand("agent", false) != "" || !exists(config+"/cfab/agent") {
		t.Error("removed too little or too much")
	}
	if _, err := Uninstall(ctx, dir); err == nil {
		t.Error("removed it twice")
	}
	for _, bad := range []string{"bin", home + "/with space", home + "/a;b", home + "/100%"} {
		if _, err := Install(ctx, bad); err == nil {
			t.Errorf("installed in %q", bad)
		}
	}
}

func TestConfigDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("other systems do not use this variable")
	}
	t.Setenv("HOME", "/home/ann")
	for value, want := range map[string]string{"": "/home/ann/.config", "/data/ann": "/data/ann", "$HOME/.config": "/home/ann/.config", "conf": "/home/ann/.config"} {
		t.Setenv("XDG_CONFIG_HOME", value)
		if got, err := ConfigDir(); got != want || err != nil {
			t.Errorf("%q: got %q, want %q: %v", value, got, want, err)
		}
	}
}

func TestServiceFiles(t *testing.T) {
	for _, name := range []string{"cfab-server.service", "cfab-agent.service", "cfab@.service"} {
		if bytes.Count(File(name), []byte("\nExecStart="+PackageDir+"/cfab ")) != 1 {
			t.Errorf("%s does not start %s/cfab", name, PackageDir)
		}
		if got := unit(name, "/opt/x/cfab", "edit it"); bytes.Contains(got, []byte(PackageDir)) || !bytes.Contains(got, []byte("\nExecStart=/opt/x/cfab ")) {
			t.Errorf("%s", got)
		}
	}
}
