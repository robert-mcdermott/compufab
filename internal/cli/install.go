package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"compufab/internal/install"
)

func (a *app) install(ctx context.Context, args []string) error {
	usual, err := install.Dir()
	if err != nil {
		return err
	}
	fs := a.flags("install", "[options]")
	dir := fs.String("dir", usual, "`directory` for the program")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	d, err := install.Install(ctx, *dir)
	if err != nil {
		return sudo(err, "install")
	}
	fmt.Fprintf(a.out, "CompuFab %s is installed: %s\n", a.version, d.Program)
	for _, s := range d.Stopped {
		more := "sudo journalctl -u " + s
		if strings.Contains(s, "@") {
			more = "journalctl --user -u " + s
		}
		fmt.Fprintf(a.err, "%s did not start again. This shows why: %s\n", s, more)
	}
	if !d.New {
		return nil
	}
	if d.Hidden {
		file, again := "~/.profile", "log in again"
		if runtime.GOOS == "darwin" {
			file, again = "~/.zprofile", "open a new terminal"
		}
		fmt.Fprintf(a.out, "\nYour shell does not find it there yet. Add this line to %s, and %s:\n  export PATH=\"%s:$PATH\"\n", file, again, filepath.Dir(d.Program))
	}
	join, start := "sudo cfab agent join SERVER --token TOKEN", "sudo cfab server init"
	if os.Geteuid() != 0 {
		fmt.Fprint(a.out, "\nIt is only for you. To use a pool, log in with the command that your account page in its portal shows.\n")
		join, start = strings.TrimPrefix(join, "sudo "), strings.TrimPrefix(start, "sudo ")
	}
	if d.Services || os.Geteuid() == 0 {
		fmt.Fprintf(a.out, "\nTo make this machine the server of a new pool:\n  %s\n\nTo add it to a pool that is there already:\n  %s\n", start, join)
	}
	return nil
}

func (a *app) uninstall(ctx context.Context, args []string) error {
	usual, err := install.Dir()
	if err != nil {
		return err
	}
	fs := a.flags("uninstall", "[options]")
	dir := fs.String("dir", usual, "`directory` with the program")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	r, err := install.Uninstall(ctx, *dir)
	if err != nil {
		return sudo(err, "uninstall")
	}
	what := r.Program
	if r.Services {
		what += " and its services"
	}
	fmt.Fprintf(a.out, "Removed %s.\n", what)
	if len(r.Kept) > 0 {
		fmt.Fprintf(a.out, "Data and options are still in %s. Delete them yourself if nobody needs them.\n", strings.Join(r.Kept, " and "))
	}
	return nil
}

func (a *app) update(ctx context.Context, args []string) error {
	fs := a.flags("update", "[options]")
	version := fs.String("version", "", "get this `release`, such as 0.1.0, even if it is older (default: the latest)")
	check := fs.Bool("check", false, "only say whether there is another one")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	dir, err := install.ProgramDir()
	if err != nil {
		return err
	}
	switch {
	case runtime.GOOS == "windows":
		return fmt.Errorf("on Windows, get the new cfab.exe yourself, from %s", install.Releases)
	case !install.Released(a.version):
		return fmt.Errorf("this is not a release, but %q, built from the source. Install a release first; see %s", a.version, install.Releases)
	case dir == install.PackageDir && install.Packaged():
		return fmt.Errorf("%w. Update it with that", install.ErrPackaged)
	case !*check:
		if err := install.CanWrite(dir); err != nil {
			return sudo(err, "update")
		}
	}
	from := install.From(os.Getenv("CFAB_RELEASES"))
	r, err := from.Find(ctx, strings.TrimPrefix(*version, "v"))
	if err != nil {
		return err
	}
	switch c := install.Compare(r.Version, a.version); {
	case c == 0:
		fmt.Fprintf(a.out, "cfab %s is installed already%s.\n", a.version, map[bool]string{true: ", and is the latest release"}[*version == ""])
		return nil
	case c < 0 && *version == "":
		fmt.Fprintf(a.out, "cfab %s is newer than the latest release, %s. To go back to that: cfab update --version %s\n", a.version, r.Version, r.Version)
		return nil
	case *check:
		fmt.Fprintf(a.out, "cfab %s is there; this is %s.\n", r.Version, a.version)
		return nil
	}
	fmt.Fprintf(a.out, "Changing from cfab %s to %s\n", a.version, r.Version)
	return from.Switch(ctx, r, dir, a.out, a.err)
}

// sudo adds what usually helps when rights are missing.
func sudo(err error, command string) error {
	if errors.Is(err, os.ErrPermission) && os.Geteuid() != 0 {
		return fmt.Errorf("%w. CompuFab is installed for the whole machine there. Try: sudo cfab %s", err, command)
	}
	return err
}

// serviceCommand is how to start a server or an agent that has its data in dir.
func serviceCommand(kind, option, dir string) string {
	service := ""
	if dir == systemDir(kind) || dir == defaultDir(kind) {
		service = install.ServiceCommand(kind, dir == systemDir(kind))
	}
	return cmp.Or(service, fmt.Sprintf("cfab %s %s %q", kind, option, dir))
}
