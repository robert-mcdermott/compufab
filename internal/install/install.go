// Package install puts the cfab program in its place on a machine, with the
// services that run it, and gets other releases of it.
package install

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

//go:embed *.service *.conf
var files embed.FS

// File is one of the services, or of the files with their options. The
// services expect the program in PackageDir.
func File(name string) []byte {
	b, err := files.ReadFile(name)
	if err != nil {
		panic(err) // It is part of this program.
	}
	return b
}

const (
	PackageDir = "/usr/bin" // Only packages of the system put programs there.
	systemDir  = "/usr/local/bin"
	unitDir    = "/etc/systemd/system"
	dataDir    = "/var/lib/cfab"
	optionsDir = "/etc/cfab"
)

var services = []string{"cfab-server", "cfab-agent"}

// ErrPackaged means that the system's package manager is in charge.
var ErrPackaged = errors.New("CompuFab was installed here as a package of the system")

// Dir is where the program goes: for everyone if this is root, or else into
// the user's home.
func Dir() (string, error) {
	if os.Geteuid() == 0 {
		return systemDir, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin"), err
}

// Program is the file that is running now.
func Program() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// ProgramDir is the directory of the running program, with its usual name:
// on some systems, /usr/local is only a link.
func ProgramDir() (string, error) {
	p, err := Program()
	if err != nil {
		return "", err
	}
	if usual, err := Dir(); err == nil && same(p, filepath.Join(usual, "cfab")) {
		return usual, nil
	}
	return filepath.Dir(p), nil
}

func same(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// Packaged tells whether a package of the system has put the program there.
// What this package puts in the same place is only a link.
func Packaged() bool {
	st, err := os.Lstat(filepath.Join(PackageDir, "cfab"))
	return err == nil && st.Mode().IsRegular()
}

// ServiceCommand is how to start the server or the agent as a service now and
// whenever the machine starts, or "" if there is no such service. The system's
// services use the data in /var/lib/cfab, those of a user the data in their home.
func ServiceCommand(kind string, system bool) string {
	if system {
		for _, dir := range []string{unitDir, "/usr/lib/systemd/system"} {
			if exists(filepath.Join(dir, "cfab-"+kind+".service")) {
				return "sudo systemctl enable --now cfab-" + kind
			}
		}
	} else if unit, err := userUnit(); err == nil && exists(unit) {
		return "systemctl --user enable --now cfab@" + kind
	}
	return ""
}

// Done is what Install did.
type Done struct {
	Program  string
	New      bool     // There was none before.
	Services bool     // It can run as a service.
	Stopped  []string // Services that ran before, but did not start again.
	Hidden   bool     // The user's shell does not find the program.
}

// safePath is what needs no quoting in a service file or in a shell.
var safePath = regexp.MustCompile(`^/[A-Za-z0-9/._+@-]*$`)

// Install copies the running program to dir, sets up its services where there
// is systemd, and restarts those that are running. It changes no options.
func Install(ctx context.Context, dir string) (d Done, err error) {
	root := os.Geteuid() == 0
	switch dir = filepath.Clean(dir); {
	case runtime.GOOS == "windows":
		return d, errors.New("this works only on Linux and macOS")
	case !safePath.MatchString(dir):
		return d, fmt.Errorf("%q does not work: the directory needs a full path without spaces or special characters", dir)
	case root && Packaged():
		return d, fmt.Errorf("%w. Remove that first, for example with: sudo apt remove compufab. Your data and options stay", ErrPackaged)
	}
	if root {
		othersMayRead() // The server has a user of its own.
	}
	if err := CanWrite(dir); err != nil {
		return d, err
	}
	d.Program = filepath.Join(dir, "cfab")
	self, err := Program()
	if err != nil {
		return d, err
	}
	d.New = !exists(d.Program)
	if !same(self, d.Program) {
		b, err := os.ReadFile(self)
		if err != nil {
			return d, err
		}
		if err := put(d.Program, b, 0o755); err != nil {
			return d, err
		}
	}
	if root {
		d.Services, d.Stopped, err = system(ctx, d.Program)
		return d, err
	}
	d.Hidden = !onPath(dir)
	d.Services, d.Stopped, err = own(ctx, d.Program)
	return d, err
}

// CanWrite makes the directory if needed, and tells whether the program there
// can be replaced.
func CanWrite(dir string) error {
	if os.Geteuid() == 0 && ofSomeoneElse(dir) {
		return fmt.Errorf("%s belongs to someone else; run this without sudo, as that user", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".cfab-*")
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

// system sets up the services of the whole machine.
func system(ctx context.Context, program string) (ok bool, stopped []string, err error) {
	if !onPath(filepath.Dir(program)) { // Red Hat and its relatives do not look there after sudo.
		link := filepath.Join(PackageDir, "cfab")
		if !exists(link) {
			_ = os.Symlink(program, link) // Some systems do not allow it. Then the full path is needed.
		}
	}
	if !hasSystemd() {
		return false, nil, nil
	}
	if err := account(ctx); err != nil {
		return false, nil, fmt.Errorf("making the user cfab, which the server runs as: %w", err)
	}
	if err := os.MkdirAll(optionsDir, 0o755); err != nil {
		return false, nil, err
	}
	for _, s := range services {
		conf := strings.TrimPrefix(s, "cfab-") + ".conf"
		if to := filepath.Join(optionsDir, conf); !exists(to) {
			if err := put(to, File(conf), 0o644); err != nil {
				return false, nil, err
			}
		}
		if err := put(filepath.Join(unitDir, s+".service"), unit(s+".service", program, "sudo systemctl edit "+s), 0o644); err != nil {
			return false, nil, err
		}
	}
	stopped, err = restart(ctx, services)
	return err == nil, stopped, err
}

// own sets up the services of the user who runs this.
func own(ctx context.Context, program string) (services bool, stopped []string, err error) {
	file, err := userUnit()
	if err != nil || !hasSystemd() {
		return false, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return false, nil, err
	}
	if err := put(file, unit("cfab@.service", program, "systemctl --user edit cfab@server"), 0o644); err != nil {
		return false, nil, err
	}
	if !exists(runtimeDir()) { // Nothing of this user is running.
		return true, nil, nil
	}
	stopped, err = restart(ctx, []string{"cfab@server", "cfab@agent"}, "--user")
	return err == nil, stopped, err
}

func unit(name, program, edit string) []byte {
	b := bytes.ReplaceAll(File(name), []byte(PackageDir+"/cfab "), []byte(program+" "))
	return append(fmt.Appendf(nil, "# \"cfab update\" replaces this file. Make changes with: %s\n", edit), b...)
}

// restart starts the services again that are running, with the new program.
func restart(ctx context.Context, units []string, user ...string) (stopped []string, err error) {
	if err := systemctl(ctx, append(user, "daemon-reload")...); err != nil {
		return nil, err
	}
	for _, u := range units {
		if systemctl(ctx, append(slices.Clone(user), "try-restart", u)...) != nil {
			stopped = append(stopped, u)
		}
	}
	return stopped, ctx.Err()
}

// account makes the user that the server runs as, and the places for data.
func account(ctx context.Context) error {
	if _, err := user.LookupGroup("cfab"); err != nil {
		if err := run(ctx, "groupadd", "--system", "cfab"); err != nil {
			return err
		}
	}
	if _, err := user.Lookup("cfab"); err != nil {
		if err := run(ctx, "useradd", "--system", "--gid", "cfab", "--home-dir", dataDir+"/server", "--no-create-home", "--shell", "/usr/sbin/nologin", "cfab"); err != nil {
			return err
		}
	}
	u, err := user.Lookup("cfab")
	if err != nil {
		return err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(dataDir+"/agent", 0o700); err != nil && !os.IsExist(err) {
		return err
	}
	switch err := os.Mkdir(dataDir+"/server", 0o700); {
	case os.IsExist(err):
		return nil
	case err != nil:
		return err
	}
	return os.Chown(dataDir+"/server", uid, gid)
}

// Removed is what Uninstall did.
type Removed struct {
	Program  string
	Services bool
	Kept     []string // Directories with data and options that are still there.
}

// Uninstall stops the services and removes them with the program in dir. It
// deletes no data.
func Uninstall(ctx context.Context, dir string) (r Removed, err error) {
	r.Program = filepath.Join(filepath.Clean(dir), "cfab")
	root := os.Geteuid() == 0
	if !exists(r.Program) {
		switch {
		case Packaged():
			return r, fmt.Errorf("%w. Remove it with that, for example: sudo apt remove compufab", ErrPackaged)
		case !root && exists(filepath.Join(systemDir, "cfab")):
			return r, errors.New("CompuFab is installed for the whole machine; remove it with: sudo cfab uninstall")
		}
		return r, fmt.Errorf("CompuFab is not installed in %s", dir)
	}
	if err := CanWrite(dir); err != nil {
		return r, err
	}
	var units, names, mine []string
	keep := []string{dataDir, optionsDir}
	if root {
		names = services
		for _, s := range services {
			units = append(units, filepath.Join(unitDir, s+".service"))
		}
	} else {
		file, err := userUnit()
		if err != nil {
			return r, err
		}
		config, err := ConfigDir()
		if err != nil {
			return r, err
		}
		names, units, mine, keep = []string{"cfab@server", "cfab@agent"}, []string{file}, []string{"--user"}, []string{filepath.Join(config, "cfab")}
	}
	managed := hasSystemd() && exists(units[0]) && (root || exists(runtimeDir()))
	if managed {
		if err := systemctl(ctx, append(append(slices.Clone(mine), "disable", "--now"), names...)...); err != nil {
			return r, err
		}
	}
	for _, u := range units {
		if err := os.Remove(u); err == nil {
			r.Services = true
		} else if !os.IsNotExist(err) {
			return r, err
		}
	}
	if managed {
		if err := systemctl(ctx, append(slices.Clone(mine), "daemon-reload")...); err != nil {
			return r, err
		}
	}
	link := filepath.Join(PackageDir, "cfab")
	if to, err := os.Readlink(link); root && err == nil && to == r.Program {
		if err := os.Remove(link); err != nil {
			return r, err
		}
	}
	if err := os.Remove(r.Program); err != nil {
		return r, err
	}
	for _, k := range keep {
		if exists(k) {
			r.Kept = append(r.Kept, k)
		}
	}
	return r, nil
}

func hasSystemd() bool { return runtime.GOOS == "linux" && exists("/run/systemd/system") }

// ConfigDir is where the user's own data and options are. Some machines set
// XDG_CONFIG_HOME to the text "$HOME/.config", which nothing replaces. Such a
// value does not count, by the rules for that variable.
func ConfigDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err == nil || filepath.IsAbs(os.Getenv("XDG_CONFIG_HOME")) {
		return dir, err
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".config"), err
}

func userUnit() (string, error) {
	config, err := ConfigDir()
	return filepath.Join(config, "systemd", "user", "cfab@.service"), err
}

// runtimeDir is there while the user has a systemd of their own. Its address
// is missing in the environment after "su", for example.
func runtimeDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return fmt.Sprint("/run/user/", os.Getuid())
}

func systemctl(ctx context.Context, args ...string) error { return run(ctx, "systemctl", args...) }

func run(ctx context.Context, name string, args ...string) error {
	c := exec.CommandContext(ctx, name, args...)
	c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+runtimeDir())
	out, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func onPath(dir string) bool { return slices.Contains(filepath.SplitList(os.Getenv("PATH")), dir) }

// put replaces a file completely or not at all.
func put(path string, data []byte, mode os.FileMode) error {
	f, err := temporary(filepath.Dir(path), data, mode)
	if err != nil {
		return err
	}
	if err := os.Rename(f, path); err != nil {
		os.Remove(f)
		return err
	}
	return nil
}

func temporary(dir string, data []byte, mode os.FileMode) (name string, err error) {
	f, err := os.CreateTemp(dir, ".cfab-*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, bytes.NewReader(data))
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
