package cli

import (
	"archive/tar"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"compufab/internal/agent"
	"compufab/internal/api"
)

// link is the address that signs a browser in. The code is in the fragment,
// which browsers do not send to servers or write to their logs.
func (c *client) link(s api.SignInCode) string { return c.Server + "/#code=" + s.Code }

func (a *app) portal(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("portal", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var s api.SignInCode
	if err := c.call(ctx, "POST", "/me/code", nil, &s); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Open this in a browser within 5 minutes. It works once and signs in as %s:\n\n  %s\n", s.User, c.link(s))
	return nil
}

func (a *app) nodesDrain(ctx context.Context, what string, args []string) error {
	pos, err := parse(a.flags("nodes "+what, "NODE"), args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	return c.call(ctx, "POST", "/nodes/"+url.PathEscape(pos[0])+"/"+what, nil, nil)
}

// outputs lists what a run left behind, or unpacks it into a directory.
func (a *app) outputs(ctx context.Context, args []string) error {
	fs := a.flags("outputs", "[--to DIR] [--sent] RUN")
	sent := fs.Bool("sent", false, "instead of what the run left, the files that were sent with it")
	to := fs.String("to", "", "download into this `directory`, which is created if needed")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	base, what := "/runs/"+url.PathEscape(pos[0]), "/outputs"
	if *sent {
		what = "/sent"
	}
	for !*sent { // They arrive shortly after the run ends.
		var r api.Run
		if err := c.call(ctx, "GET", base, nil, &r); err != nil {
			return err
		}
		switch {
		case !r.State.Final():
			return fmt.Errorf("the run is %s; its files are collected when it ends", r.State)
		case r.Outputs == nil:
			return errors.New("this run left no files in its outputs directory")
		case r.Outputs.State == "pending" && r.Outputs.Note != "":
			return errors.New("the files are not here yet: " + r.Outputs.Note)
		case r.Outputs.DeletedAt != nil:
			return fmt.Errorf("the files were deleted on %s because of their age", r.Outputs.DeletedAt.Local().Format(time.DateOnly))
		}
		if r.Outputs.State == "ready" {
			if r.Outputs.Note != "" {
				fmt.Fprintln(a.err, "Note:", plain(r.Outputs.Note))
			}
			if r.Outputs.Files == 0 {
				return errors.New("there are no files to show")
			}
			break
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if *to == "" {
		var list api.OutputList
		if err := c.call(ctx, "GET", base+what, nil, &list); err != nil {
			return err
		}
		if err := a.table("SIZE\tMODIFIED\tFILE", func(row func(...any)) {
			for _, f := range list.Files {
				row(api.Bytes(f.Size).Human(), f.Modified.Local().Format(time.DateTime), f.Path)
			}
		}); err != nil {
			return err
		}
		if list.Truncated {
			fmt.Fprintf(a.err, "Only the first %d are listed.\n", len(list.Files))
		}
		return nil
	}
	resp, err := c.open(ctx, "GET", base+what+".tar", nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	n, err := unpack(*to, resp.Body)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Saved %s in %s\n", count(n, "file"), *to)
	return nil
}

// unpack writes an archive into dir. The files come from someone's job, so
// os.Root makes sure that none lands outside dir, and none is replaced.
func unpack(dir string, src io.Reader) (n int, err error) {
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	for in := tar.NewReader(src); ; {
		h, err := in.Next()
		if err == io.EOF {
			return n, nil
		} else if err != nil {
			return n, err
		}
		name := path.Clean(h.Name)
		if h.Typeflag == tar.TypeDir {
			err = root.MkdirAll(name, 0o777)
		} else if h.Typeflag == tar.TypeReg {
			if err = root.MkdirAll(path.Dir(name), 0o777); err == nil {
				err = save(root, name, h, in)
			}
			n++
		}
		if err != nil {
			return n, err
		}
	}
}

func save(root *os.Root, name string, h *tar.Header, content io.Reader) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666&^0o111|os.FileMode(h.Mode)&0o111)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, content)
	return errors.Join(err, f.Close(), root.Chtimes(name, time.Now(), h.ModTime))
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(s string) error { *l = append(*l, s); return nil }

func sizeFlag(fs *flag.FlagSet, into *api.Bytes, name, usage string) {
	fs.Func(name, usage, func(s string) (err error) {
		*into, err = api.ParseBytes(s)
		return err
	})
}

// agentOffer edits the file that the agent reads. It needs no server, because
// the offer is the owner's own decision.
func (a *app) agentOffer(ctx context.Context, args []string) error {
	fs := a.flags("agent offer", "[options]")
	dir := fs.String("state", defaultDir("agent"), "`directory` of the agent's identity and runs")
	var change agent.Offer
	var images listFlag
	fs.Float64Var(&change.CPUs, "cpus", 0, "CPUs the pool may use; 0 means all")
	sizeFlag(fs, &change.Memory, "memory", "`memory` the pool may use, such as 32GiB; 0 means all but a tenth")
	sizeFlag(fs, &change.Disk, "disk", "disk `space` the pool may use, such as 200GiB; 0 means most of what is free")
	var gpus listFlag
	fs.Var(&gpus, "gpu", "`ID` of a GPU the pool may use, or how it begins; may be repeated. 'all' and 'none' work too")
	var shares listFlag
	fs.Var(&shares, "share", "`NAME=DIRECTORY` of storage that this machine shares with others; may be repeated. {user} in it stands for the user's name. 'none' takes all away")
	fs.Var(&images, "allow-image", "`pattern` of images that may run, such as 'registry.example.org/*'; may be repeated. 'any' lifts the restriction")
	var hours listFlag
	fs.Var(&hours, "hours", "`when` this machine takes work, such as 'mon-fri 18:00-08:00', '18:00-08:00' for every day or 'sat,sun' for whole days; may be repeated. 'always' lifts the restriction")
	atEnd := fs.String("at-end", "", "`what` running work does at the end of those hours: finish (the default) or stop")
	warn := fs.Duration("warn", 0, "with --at-end stop: how long before that its users are told, and no more work is taken (default 15m)")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	o, changed, err := ownOffer(*dir)
	if err != nil {
		return err
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "cpus":
			o.CPUs, changed = change.CPUs, true
		case "memory":
			o.Memory, changed = change.Memory, true
		case "disk":
			o.Disk, changed = change.Disk, true
		case "gpu":
			switch o.GPUs, changed = gpus, true; {
			case slices.Contains(gpus, "all"):
				o.GPUs = nil
			case slices.Contains(gpus, "none"):
				o.GPUs = []string{}
			}
		case "share":
			o.Shares, changed = map[string]string{}, true
			for _, s := range shares {
				if name, path, ok := strings.Cut(s, "="); ok {
					o.Shares[name] = path
				} else if s != "none" {
					o.Shares[s] = "" // Saving explains what is wrong with it.
				}
			}
		case "allow-image":
			if o.Images, changed = images, true; len(images) == 1 && images[0] == "any" {
				o.Images = nil
			}
		case "hours":
			if o.Hours, changed = hours, true; len(hours) == 1 && hours[0] == "always" {
				o.Hours, o.LendUntil = nil, nil
			}
		case "at-end":
			o.AtEnd, changed = *atEnd, true
		case "warn":
			o.Warn, changed = api.Duration(*warn), true
		}
	})
	if (*atEnd != "" || *warn != 0) && len(o.Hours) == 0 {
		return errors.New("--at-end and --warn are about the end of the hours, and this machine has none; set them with --hours")
	}
	if changed {
		if err := o.Save(*dir); err != nil {
			return err
		}
	}
	cpus, memory, disk, shared, allowed, state := "all", "all but a tenth", "most of what is free", "none", "any", "taking work"
	if o.Disk > 0 {
		disk = o.Disk.Human()
	}
	if len(o.Shares) > 0 {
		var each []string
		for _, name := range slices.Sorted(maps.Keys(o.Shares)) {
			each = append(each, name+"="+o.Shares[name])
		}
		shared = strings.Join(each, ", ")
	}
	if o.CPUs > 0 {
		cpus = fmt.Sprintf("%g", o.CPUs)
	}
	if o.Memory > 0 {
		memory = o.Memory.Human()
	}
	if len(o.Images) > 0 {
		allowed = strings.Join(o.Images, ", ")
	}
	times, now := "always", o.At(time.Now())
	if len(o.Hours) > 0 {
		times = strings.Join(o.Hours, "; ")
		if o.AtEnd == agent.Stop {
			times += fmt.Sprintf("\n         At their end, running work is stopped. Its users are told %s before.", api.Duration(o.Warning()))
		} else {
			times += "\n         At their end, running work may finish."
		}
	}
	if o.Paused {
		state = "paused"
	} else if now.Lending != nil {
		state = lendingState(now.Lending)
	}
	offered := "all"
	if o.GPUs != nil {
		offered = cmp.Or(strings.Join(o.GPUs, ", "), "none")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, g := range o.FindGPUs(ctx) {
		state := "offered"
		if g.Problem != "" {
			state = "cannot be used: " + g.Problem
		} else if g.Kept {
			state = "kept"
		}
		offered += fmt.Sprintf("\n         %s: %s, %s", g.ID, g, state)
	}
	fmt.Fprintf(a.out, "CPUs:    %s\nMemory:  %s\nDisk:    %s\nGPUs:    %s\nShares:  %s\nImages:  %s\nHours:   %s\nState:   %s\n\nThis is %s, which you can also edit by hand.\n",
		cpus, memory, disk, offered, shared, allowed, times, state, agent.OfferPath(*dir))
	if l := now.Lending; changed && l != nil && (l.StopsAt != nil || now.Stop != "") {
		fmt.Fprintln(a.out, "These are not its hours, so what is running will be stopped.")
	} else if changed {
		fmt.Fprintln(a.out, "Work that is already running keeps what it has.")
	}
	return nil
}

const dayAndTime = "Mon Jan 2 at 15:04"

// lendingState says when a machine with hours takes work.
func lendingState(l *api.Lending) string {
	switch {
	case l.From == nil && l.Until == nil:
		return "taking work"
	case l.From == nil:
		return "taking work until " + l.Until.Format(dayAndTime)
	case l.StopsAt != nil:
		return fmt.Sprintf("taking no new work until %s; what is running stops at %s", l.From.Format(dayAndTime), l.StopsAt.Format("15:04"))
	}
	return "taking no new work until " + l.From.Format(dayAndTime)
}

func (a *app) agentPause(args []string) error {
	fs := a.flags("agent pause", "[options]")
	dir := fs.String("state", defaultDir("agent"), "`directory` of the agent's identity and runs")
	evict := fs.Bool("evict", false, "also stop what is running")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	if _, err := changePause(*dir, true, *evict, nil); err != nil {
		return err
	}
	if *evict {
		fmt.Fprintln(a.out, "Paused. Running work is being stopped, which may take a few seconds.")
	} else {
		fmt.Fprintln(a.out, "Paused. What is running will finish. To stop it now: cfab agent pause --evict")
	}
	return nil
}

func (a *app) agentResume(args []string) error {
	fs := a.flags("agent resume", "[options]")
	dir := fs.String("state", defaultDir("agent"), "`directory` of the agent's identity and runs")
	var until *time.Time
	fs.Func("for", "take work for this `long` outside the machine's hours too, such as 3h or 7d", func(s string) error {
		d, err := parseDays(s)
		at := time.Now().Add(d).Truncate(time.Second)
		until = &at
		return err
	})
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	o, err := changePause(*dir, false, false, until)
	if err != nil {
		return err
	}
	if now := o.At(time.Now()); now.Lending == nil {
		fmt.Fprintln(a.out, "Taking work again.")
	} else if s := lendingState(now.Lending); now.Closed == "" {
		fmt.Fprintf(a.out, "Now %s.\n", s)
	} else {
		fmt.Fprintf(a.out, "Not paused any more, but these are not its hours: %s.\nTo take work now as well: cfab agent resume --for 3h\n", s)
	}
	return nil
}

const longestLoan = 366 * 24 * time.Hour

// parseDays reads a duration that may also have days, such as 7d or 1d12h.
func parseDays(s string) (d time.Duration, err error) {
	bad := errors.New("must be a time such as 3h or 7d, and at most 366d")
	if days, rest, ok := strings.Cut(s, "d"); ok {
		n, err := strconv.ParseUint(days, 10, 16)
		if err != nil {
			return 0, bad
		}
		d, s = time.Duration(n)*24*time.Hour, cmp.Or(rest, "0s")
	}
	more, err := time.ParseDuration(s)
	if d += more; err != nil || more < 0 || d < time.Second || d > longestLoan {
		return 0, bad
	}
	return d, nil
}

// ownOffer reads the offer of the agent in dir. If its file is gone, that is
// the time to make a new one.
func ownOffer(dir string) (o agent.Offer, missing bool, err error) {
	if o, err = agent.LoadOffer(dir); !errors.Is(err, os.ErrNotExist) {
		return o, false, err
	}
	if _, err := os.Stat(dir); err != nil { // Perhaps a wrong --state.
		return o, false, fmt.Errorf("no agent has joined from here: %w", err)
	}
	return agent.Offer{}, true, nil
}

// changePause also sets or ends the time for which the machine is lent outside
// its hours.
func changePause(dir string, paused, evict bool, until *time.Time) (agent.Offer, error) {
	o, _, err := ownOffer(dir)
	if err != nil {
		return o, err
	}
	if o.Paused, o.Evict, o.LendUntil = paused, evict, nil; until != nil && len(o.Hours) > 0 {
		if o.AtEnd == agent.Stop && time.Until(*until) <= o.Warning() {
			return o, fmt.Errorf("--for must be longer than %s, because users are told that long before their work is stopped", api.Duration(o.Warning()))
		}
		o.LendUntil = until
	}
	return o, o.Save(dir)
}

func (a *app) users(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("users", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var us []api.User
	if err := c.call(ctx, "GET", "/users", nil, &us); err != nil {
		return err
	}
	return a.table("NAME\tROLE\tPROJECTS\tSIGNS IN WITH\tSTATE", func(row func(...any)) {
		for _, u := range us {
			state := "active"
			if u.Disabled {
				state = "disabled"
			}
			with := []string{}
			if u.Password {
				with = append(with, "password")
			}
			if u.Connected != "" {
				with = append(with, u.Connected)
			}
			row(u.Name, u.Role, strings.Join(u.Projects, ", "), cmp.Or(strings.Join(with, ", "), "-"), state)
		}
	})
}

func (a *app) inviteHint(c *client, s api.SignInCode) {
	fmt.Fprintf(a.out, "Send %s this link. It works once, until %s, and lets them choose a password:\n\n  %s\n%s",
		s.User, s.ExpiresAt.Local().Format("Jan 2 15:04"), c.link(s), c.onlyHere())
}

func (a *app) usersAdd(ctx context.Context, args []string) error {
	fs := a.flags("users add", "NAME [options]")
	admin := fs.Bool("admin", false, "make them an administrator")
	projects := listFlag{}
	fs.Var(&projects, "project", "`project` to put them in; may be repeated (default \"default\")")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	u := api.NewUser{Name: pos[0], Role: api.Member, Projects: projects}
	if *admin {
		u.Role = api.Admin
	}
	if len(projects) == 0 {
		u.Projects = []string{"default"}
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var s api.SignInCode
	if err := c.call(ctx, "POST", "/users", u, &s); err != nil {
		return err
	}
	a.inviteHint(c, s)
	return nil
}

func (a *app) usersLink(ctx context.Context, args []string) error {
	pos, err := parse(a.flags("users link", "NAME"), args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var s api.SignInCode
	if err := c.call(ctx, "POST", "/users/"+url.PathEscape(pos[0])+"/code", nil, &s); err != nil {
		return err
	}
	a.inviteHint(c, s)
	return nil
}

func (a *app) usersDisable(ctx context.Context, what string, args []string) error {
	pos, err := parse(a.flags("users "+what, "NAME"), args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	off := what == "disable"
	if err := c.call(ctx, "PATCH", "/users/"+url.PathEscape(pos[0]), api.UserChange{Disabled: &off}, nil); err != nil {
		return err
	}
	if off {
		fmt.Fprintln(a.out, "Disabled. Their sessions and tokens no longer work. Their runs continue.")
	} else {
		fmt.Fprintf(a.out, "Enabled. If they have no password, make them a link: cfab users link %s\n", pos[0])
	}
	return nil
}

func (a *app) projects(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("projects", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var ps []api.Project
	if err := c.call(ctx, "GET", "/projects", nil, &ps); err != nil {
		return err
	}
	of := func(used, limit string, unlimited bool) string {
		if unlimited {
			return used
		}
		return used + " of " + limit
	}
	return a.table("PROJECT\tCPUS\tMEMORY\tGPUS\tRUNS\tWAITING\tMEMBERS", func(row func(...any)) {
		for _, p := range ps {
			row(p.Name, of(fmt.Sprintf("%g", p.Used.CPUs), fmt.Sprintf("%g", p.Quota.CPUs), p.Quota.CPUs == 0),
				of(p.Used.Memory.Human(), p.Quota.Memory.Human(), p.Quota.Memory == 0),
				of(fmt.Sprint(p.Used.GPUs), fmt.Sprint(p.Quota.GPUs), p.Quota.GPUs == 0),
				of(fmt.Sprint(p.Used.Runs), fmt.Sprint(p.Quota.Runs), p.Quota.Runs == 0), p.Queued, strings.Join(p.Members, ", "))
		}
	})
}

// projectsLimit creates a project or changes one. Limits that are not named
// stay as they are.
func (a *app) projectsLimit(ctx context.Context, what string, args []string) error {
	fs := a.flags("projects "+what, "NAME [options]")
	var q api.Quota
	fs.Float64Var(&q.CPUs, "cpus", 0, "CPUs it may use at once; 0 means no limit")
	sizeFlag(fs, &q.Memory, "memory", "`memory` it may use at once; 0 means no limit")
	fs.IntVar(&q.GPUs, "gpus", 0, "GPUs it may use at once; 0 means no limit")
	fs.IntVar(&q.Runs, "runs", 0, "runs it may have going at once; 0 means no limit")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	if what == "add" {
		return c.call(ctx, "POST", "/projects", api.NewProject{Name: pos[0], Quota: q}, nil)
	}
	var ps []api.Project
	if err := c.call(ctx, "GET", "/projects", nil, &ps); err != nil {
		return err
	}
	for _, p := range ps {
		if p.Name != pos[0] {
			continue
		}
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "cpus":
				p.Quota.CPUs = q.CPUs
			case "memory":
				p.Quota.Memory = q.Memory
			case "gpus":
				p.Quota.GPUs = q.GPUs
			case "runs":
				p.Quota.Runs = q.Runs
			}
		})
		return c.call(ctx, "PUT", "/projects/"+url.PathEscape(p.Name)+"/quota", p.Quota, nil)
	}
	return fmt.Errorf("there is no project %q", pos[0])
}

func (a *app) projectsMember(ctx context.Context, what string, args []string) error {
	pos, err := parse(a.flags("projects "+what, "PROJECT USER"), args, 2)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	method := map[string]string{"join": "PUT", "leave": "DELETE"}[what]
	return c.call(ctx, method, "/projects/"+url.PathEscape(pos[0])+"/members/"+url.PathEscape(pos[1]), nil, nil)
}

// storage shows what runs have left on the server, and how long it stays.
func (a *app) storage(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("storage", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var s api.Storage
	if err := c.call(ctx, "GET", "/storage", nil, &s); err != nil {
		return err
	}
	if err := a.table("WHAT\tSIZE\tKEPT", func(row func(...any)) {
		row("logs", s.Logs.Human(), api.KeptFor(s.Keep.LogDays))
		row("outputs", s.Outputs.Human(), api.KeptFor(s.Keep.OutputDays))
		row("sent with jobs", s.Sent.Human(), "as long as outputs")
	}); err != nil {
		return err
	}
	if s.Free != nil {
		fmt.Fprintf(a.out, "\n%s of the server's disk is free.\n", s.Free.Human())
	}
	return nil
}

func (a *app) storageKeep(ctx context.Context, args []string) error {
	fs := a.flags("storage keep", "[options]")
	var want api.Keep
	fs.IntVar(&want.LogDays, "logs", 0, "delete logs after this many `days`; 0 keeps them for good")
	fs.IntVar(&want.OutputDays, "outputs", 0, "delete outputs after this many `days`; 0 keeps them for good")
	force := fs.Bool("force", false, "also if that deletes something right away")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var s api.Storage
	if err := c.call(ctx, "GET", "/storage", nil, &s); err != nil {
		return err
	}
	keep, some := s.Keep, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "logs":
			keep.LogDays, some = want.LogDays, true
		case "outputs":
			keep.OutputDays, some = want.OutputDays, true
		}
	})
	if !some {
		fs.Usage()
		return errors.New("say how long to keep logs, outputs or both")
	}
	path := "/storage/keep"
	if *force {
		path += "?force=1"
	}
	err = c.call(ctx, "PUT", path, keep, nil)
	if e := new(api.Error); errors.As(err, &e) && e.Status == 409 {
		return fmt.Errorf("%w. To do it anyway, add --force", err)
	} else if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Logs are kept %s, outputs %s.\n", api.KeptFor(keep.LogDays), api.KeptFor(keep.OutputDays))
	return nil
}

func (a *app) audit(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("audit", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var log []api.AuditEntry
	if err := c.call(ctx, "GET", "/audit", nil, &log); err != nil {
		return err
	}
	return a.table("WHEN\tWHO\tFROM\tACTION\tTARGET\tDETAIL", func(row func(...any)) {
		for _, e := range log {
			who := e.User
			if who == "" {
				who = "(server)"
			}
			row(e.At.Local().Format(time.DateTime), who, e.From, e.Action, e.Target, e.Detail)
		}
	})
}
