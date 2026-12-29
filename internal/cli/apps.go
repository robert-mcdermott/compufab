package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/tunnel"
)

// relay is what the agent starts inside an app's container. People have no use
// for it, so the help does not mention it.
func (a *app) relay(ctx context.Context, args []string) error {
	port, err := strconv.Atoi(strings.Join(args, " "))
	if err != nil {
		return errors.New("this is for the agent only")
	}
	tunnel.Relay(ctx, stdio{}, port)
	return nil
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return errors.Join(os.Stdin.Close(), os.Stdout.Close()) }

// listenForApps opens a range of ports. Some may be taken by other programs,
// which is no reason not to start.
func listenForApps(ports, listen string, log *slog.Logger) (out []net.Listener, err error) {
	if ports == "none" {
		return nil, nil
	}
	from, to, isRange := strings.Cut(ports, "-")
	first, err1 := strconv.Atoi(from)
	last, err2 := first, error(nil)
	if isRange {
		last, err2 = strconv.Atoi(to)
	}
	if err1 != nil || err2 != nil || first < 1 || last > 65535 || last < first || last-first >= 5000 {
		return nil, fmt.Errorf(`--app-ports must look like 8500-8599, or "none", not %q`, ports)
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, err
	}
	var taken []string
	for p := first; p <= last; p++ {
		l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(p)))
		if err != nil {
			taken = append(taken, strconv.Itoa(p))
			continue
		}
		out = append(out, l)
	}
	if len(taken) > 0 {
		log.Warn("some ports for apps are in use by other programs", "ports", strings.Join(taken, " "), "left", len(out))
	}
	return out, nil
}

// projectFor returns the project to use if none was named.
func (c *client) projectFor(ctx context.Context, named string) (string, error) {
	if named != "" {
		return named, nil
	}
	var ps []api.Project
	if err := c.call(ctx, "GET", "/projects", nil, &ps); err != nil {
		return "", err
	}
	if len(ps) == 1 {
		return ps[0].Name, nil
	}
	return "default", nil
}

func (a *app) launch(ctx context.Context, args []string) error {
	var l api.Launch
	fs := a.flags("launch", "[options] APP")
	fs.StringVar(&l.Name, "name", "", "a `label` for you to recognize it by")
	fs.Float64Var(&l.CPUs, "cpus", 0, "CPUs to reserve (default: what the app suggests, as for the next ones)")
	sizeFlag(fs, &l.Memory, "memory", "`memory` to reserve, such as 4GiB")
	sizeFlag(fs, &l.Disk, "disk", "`size` of the disk space it may use, with its workspace")
	gpus := fs.Int("gpus", 0, "GPUs to reserve; 0 means none")
	model := fs.String("gpu-model", "", "a `model` they must be of, such as A100")
	var gpuMemory api.Bytes
	sizeFlag(fs, &gpuMemory, "gpu-memory", "`memory` that each must have at least, such as 24GiB")
	idle := fs.Duration("idle-after", 0, "stop it after this long without use; 0 means never")
	fs.StringVar(&l.Workspace, "workspace", "", "where your files are: the `name` of a workspace, shared/NAME, or none (default \"main\")")
	fs.DurationVar((*time.Duration)(&l.TimeLimit), "time-limit", 0, "stop it after this long, even if it is in use")
	project := fs.String("project", "", "`project` to run in (default: the only one you have, or \"default\")")
	detach := fs.Bool("d", false, "print the run's ID and return at once")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return fmt.Errorf("%w; to see the apps: cfab templates", err)
	}
	l.Template = pos[0]
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "idle-after":
			l.IdleAfter = (*api.Duration)(idle)
		case "gpus":
			l.GPUs = gpus
		case "gpu-model":
			l.GPUModel = model
		case "gpu-memory":
			l.GPUMemory = &gpuMemory
		}
	})
	c, err := savedClient()
	if err != nil {
		return err
	}
	if *project, err = c.projectFor(ctx, *project); err != nil {
		return err
	}
	r, err := c.submit(ctx, *project, "apps", l)
	if err != nil {
		return err
	}
	if *detach {
		fmt.Fprintln(a.out, r.ID)
		return nil
	}
	return a.awaitApp(ctx, c, r)
}

// awaitApp says what an app is waiting for until it can be opened, and then
// how to open it.
func (a *app) awaitApp(ctx context.Context, c *client, r api.Run) error {
	id, said := r.ID, ""
	for {
		now := describe(r)
		if r.State == api.Running && !r.App.Ready && r.Reason == "" {
			now = "starting (on " + r.Node + ")"
		}
		switch {
		case r.App != nil && r.App.Ready:
			return a.openLink(ctx, c, r)
		case r.State.Final():
			return fmt.Errorf("the app has ended. Its output: cfab logs %s\n%s", r.ID, now)
		case now != said:
			fmt.Fprintf(a.err, "run %s %s\n", r.ID, now)
			said = now
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			fmt.Fprintf(a.err, "\nrun %s continues. Open it: cfab open %s   Stop it: cfab stop %s\n", r.ID, r.ID, r.ID)
			return ctx.Err()
		}
		r = api.Run{}
		if err := c.call(ctx, "GET", "/runs/"+url.PathEscape(id), nil, &r); err != nil {
			return err
		}
	}
}

func (a *app) openLink(ctx context.Context, c *client, r api.Run) error {
	var me api.Me
	if err := c.call(ctx, "GET", "/whoami", nil, &me); err != nil {
		return err
	}
	if me.Name != r.User {
		return fmt.Errorf("this app belongs to %s, and only they can open it", r.User)
	}
	return a.printLink(ctx, c, r.Spec.Name, r.ID)
}

// printLink makes a link that signs in and goes to an app, which is that of a
// run or of a team.
func (a *app) printLink(ctx context.Context, c *client, title, id string) error {
	var s api.SignInCode
	if err := c.call(ctx, "POST", "/me/code", nil, &s); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Open this in a browser within 5 minutes. It works once, signs in as %s and goes to %s:\n\n  %s&run=%s\n", s.User, plain(title), c.link(s), id)
	return nil
}

func (a *app) openApp(ctx context.Context, args []string) error {
	pos, err := parse(a.flags("open", "RUN | TEAM-APP"), args, 1)
	if err != nil {
		return err
	}
	if api.CheckTeamAppName(pos[0]) == nil {
		c, err := savedClient()
		if err != nil {
			return err
		}
		return a.openTeamApp(ctx, c, pos[0])
	}
	c, r, err := a.oneRun(ctx, "open", pos)
	if err != nil {
		return err
	}
	if r.TeamApp != "" {
		return a.openTeamApp(ctx, c, r.TeamApp)
	}
	if r.Spec.App == nil {
		return fmt.Errorf("run %s is a job, not an app", r.ID)
	}
	return a.awaitApp(ctx, c, r)
}

// oneRun looks up the run that is a command's only argument.
func (a *app) oneRun(ctx context.Context, name string, args []string) (c *client, r api.Run, err error) {
	pos, err := parse(a.flags(name, "RUN"), args, 1)
	if err != nil {
		return nil, r, err
	}
	if c, err = savedClient(); err != nil {
		return nil, r, err
	}
	return c, r, c.call(ctx, "GET", "/runs/"+url.PathEscape(pos[0]), nil, &r)
}

// keep extends, locks or unlocks a run.
func (a *app) keep(ctx context.Context, what string, args []string) error {
	c, r, err := a.oneRun(ctx, what, args)
	if err != nil {
		return err
	}
	if err := c.call(ctx, "POST", "/runs/"+url.PathEscape(r.ID)+"/"+what, nil, &r); err != nil {
		return err
	}
	switch what {
	case "extend":
		if r.Spec.App.IdleAfter == 0 {
			fmt.Fprintln(a.out, "It does not stop by itself anyway.")
		} else {
			fmt.Fprintf(a.out, "Extended. It stops once nobody has used it for %s from now.\n", r.Spec.App.IdleAfter)
		}
	case "lock":
		fmt.Fprintf(a.out, "Locked. Nobody can stop it until it is unlocked: cfab unlock %s\nA time limit still ends it, and so can the owner of its machine.\n", r.ID)
	case "unlock":
		fmt.Fprintln(a.out, "Unlocked.")
	}
	return nil
}

func (a *app) workspaces(ctx context.Context, sub string, args []string) error {
	n, usage := 1, "NAME"
	if sub == "" {
		n, usage = 0, ""
	}
	pos, err := parse(a.flags(strings.TrimSpace("workspaces "+sub), usage), args, n)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	switch sub {
	case "add":
		return c.call(ctx, "POST", "/workspaces", api.NewWorkspace{Name: pos[0]}, nil)
	case "remove":
		return c.call(ctx, "DELETE", "/workspaces/"+url.PathEscape(pos[0]), nil, nil)
	}
	var ws []api.Workspace
	if err := c.call(ctx, "GET", "/workspaces", nil, &ws); err != nil {
		return err
	}
	return a.table("WORKSPACE\tON\tHOLDS\tUSED BY\tLAST USED", func(row func(...any)) {
		for _, w := range ws {
			on, holds, last := strings.Join(w.Nodes, ", "), "", ""
			if w.Size > 0 {
				holds = w.Size.Human()
			}
			if on == "" {
				on = "(wherever it is first used)"
			}
			if w.LastUsed != nil {
				last = age(*w.LastUsed)
			}
			if w.Note != "" {
				last = w.Note
			}
			row(w.Name, on, holds, strings.Join(w.Runs, ", "), last)
		}
	})
}

func (a *app) templates(ctx context.Context, sub string, args []string) error {
	n, usage := 1, "NAME"
	switch sub {
	case "":
		n, usage = 0, ""
	case "set":
		n, usage = 2, "NAME FILE"
	}
	pos, err := parse(a.flags(strings.TrimSpace("templates "+sub), usage), args, n)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var ts []api.Template
	switch sub {
	case "remove":
		return c.call(ctx, "DELETE", "/templates/"+url.PathEscape(pos[0]), nil, nil)
	case "show":
		if err := c.call(ctx, "GET", "/templates/"+url.PathEscape(pos[0]), nil, &ts); err != nil {
			return err
		}
		t := ts[0]
		t.Version, t.CreatedBy, t.CreatedAt = 0, "", nil // So that it can be edited and set again.
		e := json.NewEncoder(a.out)
		e.SetIndent("", "  ")
		e.SetEscapeHTML(false)
		return e.Encode(t)
	case "set":
		var data []byte
		if pos[1] == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(pos[1])
		}
		if err != nil {
			return err
		}
		if !json.Valid(data) {
			return fmt.Errorf("%s is not valid JSON; for an example: cfab templates show jupyterlab", pos[1])
		}
		var t api.Template
		if err := c.call(ctx, "PUT", "/templates/"+url.PathEscape(pos[0]), json.RawMessage(data), &t); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Saved %s, version %d. Apps that are running keep the version they started with.\n", t.Name, t.Version)
		return nil
	}
	if err := c.call(ctx, "GET", "/templates", nil, &ts); err != nil {
		return err
	}
	return a.table("APP\tTITLE\tVERSION\tNEEDS\tSTOPS WHEN UNUSED FOR\tIMAGE", func(row func(...any)) {
		for _, t := range ts {
			idle := "never"
			if t.IdleAfter > 0 {
				idle = t.IdleAfter.String()
			}
			row(t.Name, t.Title, t.Version, needs(t.Spec()), idle, t.Image)
		}
	})
}

func (a *app) usersIdentity(ctx context.Context, args []string) error {
	var id api.Identity
	fs := a.flags("users identity", "NAME [--uid N --gid N [--groups N,N...]]")
	fs.IntVar(&id.UID, "uid", 0, "their user `ID` on shared storage; without it, they can no longer use any")
	fs.IntVar(&id.GID, "gid", 0, "their primary group's `ID`")
	fs.Func("groups", "`IDs` of their other groups, separated by commas", func(s string) error {
		for g := range strings.SplitSeq(s, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(g))
			if err != nil {
				return fmt.Errorf("%q is not a number", g)
			}
			id.Groups = append(id.Groups, n)
		}
		return nil
	})
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	if id.UID == 0 && id.GID != 0 {
		return errors.New("--gid needs --uid")
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	return c.call(ctx, "PATCH", "/users/"+url.PathEscape(pos[0]), map[string]any{"identity": id}, nil)
}
