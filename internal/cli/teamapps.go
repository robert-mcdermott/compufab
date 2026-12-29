package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"compufab/internal/api"
)

// This file has the commands for the apps of teams.

func teamPath(name string) string { return "/team-apps/" + url.PathEscape(name) }

func (a *app) teamApps(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("team-apps", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var ts []api.TeamApp
	if err := c.call(ctx, "GET", "/team-apps", nil, &ts); err != nil {
		return err
	}
	return a.table("NAME\tTITLE\tPROJECT\tSTATE\tADDRESS", func(row func(...any)) {
		for _, t := range ts {
			state := string(t.State)
			if t.Reason != "" {
				state += ": " + t.Reason
			}
			address := c.Server + "/open/" + t.Name
			if !t.CanOpen {
				address = "(only for members of " + t.Project + ")"
			}
			row(t.Name, t.Title, t.Project, state, address)
		}
	})
}

// teamApp looks up the one that is a command's only argument.
func (a *app) teamApp(ctx context.Context, fs *flag.FlagSet, args []string) (c *client, t api.TeamApp, err error) {
	pos, err := parse(fs, args, 1)
	if err != nil {
		return nil, t, err
	}
	if c, err = savedClient(); err != nil {
		return nil, t, err
	}
	return c, t, c.call(ctx, "GET", teamPath(pos[0]), nil, &t)
}

func (a *app) teamAppsShow(ctx context.Context, args []string) error {
	c, t, err := a.teamApp(ctx, a.flags("team-apps show", "NAME"), args)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
	line := func(k string, v any) {
		if s := plain(v); s != "" {
			fmt.Fprintf(w, "%s\t%s\n", k, s)
		}
	}
	line("Name", t.Name)
	line("Title", t.Title)
	line("Project", t.Project)
	line("Address", c.Server+"/open/"+t.Name)
	line("State", t.State)
	line("Reason", t.Reason)
	if m := t.Manage; m != nil {
		line("Node", m.Node)
		version := fmt.Sprintf("%s, version %d", m.Template, m.Version)
		switch {
		case m.Latest == 0:
			version += " (not in the catalog any more)"
		case m.Latest > m.Version:
			version += fmt.Sprintf(" (the newest is %d; to use it: cfab team-apps update %s)", m.Latest, t.Name)
		}
		line("App", version)
		line("Image", m.Spec.Image)
		line("Reserved", needs(m.Spec)+", "+m.Spec.Disk.Human()+" of disk")
		var vars []string
		for _, k := range slices.Sorted(maps.Keys(m.Spec.Env)) {
			vars = append(vars, k+"="+m.Spec.Env[k])
		}
		line("Variables", strings.Join(vars, " "))
		line("Secrets", strings.Join(m.Secrets, " "))
		switch {
		case m.Spec.Workspace == "":
			line("Files", "it keeps none")
		case m.FilesOn != "" && m.FilesSize > 0:
			line("Files", m.FilesSize.Human()+", only on "+m.FilesOn)
		case m.FilesOn != "":
			line("Files", "only on "+m.FilesOn)
		}
		if m.LastEndAt != nil {
			line("Started again", fmt.Sprintf("%s, the last time %s: %s", count(m.Restarts, "time"), age(*m.LastEndAt), m.LastEnd))
		}
		line("Run", m.Run)
		line("Created", m.CreatedAt.Local().Format(time.DateTime)+" by "+m.CreatedBy)
	}
	return w.Flush()
}

// teamSettings are the options that add and change share.
type teamSettings struct {
	api.TeamAppSettings
	gpus            int
	model           string
	memory          api.Bytes
	secrets, forget listFlag
	unset           listFlag
}

func (s *teamSettings) flags(fs *flag.FlagSet) {
	s.Env = map[string]string{}
	fs.StringVar(&s.Title, "title", "", "what people `call` it (default: what the catalog says, as for the next ones)")
	fs.Float64Var(&s.CPUs, "cpus", 0, "CPUs to reserve")
	sizeFlag(fs, &s.Memory, "memory", "`memory` to reserve, such as 4GiB")
	sizeFlag(fs, &s.Disk, "disk", "`size` of the disk space it may use, with its files")
	fs.IntVar(&s.gpus, "gpus", 0, "GPUs to reserve; 0 means none")
	fs.StringVar(&s.model, "gpu-model", "", "a `model` they must be of, such as A100")
	sizeFlag(fs, &s.memory, "gpu-memory", "`memory` that each must have at least, such as 24GiB")
	fs.Var(envFlag(s.Env), "env", "`NAME=VALUE` to set for the app; may be repeated")
	fs.Var(&s.secrets, "secret", "`NAME` of a variable to ask for, which nobody can read again; may be repeated")
}

// apply puts what was given into the settings that there are.
func (s *teamSettings) apply(fs *flag.FlagSet, to *api.TeamAppSettings) (changed bool) {
	fs.Visit(func(f *flag.Flag) {
		is := true
		switch f.Name {
		case "title":
			to.Title = s.Title
		case "cpus":
			to.CPUs = s.CPUs
		case "memory":
			to.Memory = s.Memory
		case "disk":
			to.Disk = s.Disk
		case "gpus":
			to.GPUs = &s.gpus
		case "gpu-model":
			to.GPUModel = &s.model
		case "gpu-memory":
			to.GPUMemory = &s.memory
		case "env", "no-env":
			to.Env = maps.Clone(to.Env)
			if to.Env == nil {
				to.Env = map[string]string{}
			}
			maps.Copy(to.Env, s.Env)
			for _, name := range s.unset {
				delete(to.Env, name)
			}
		case "no-files":
			to.NoFiles = s.NoFiles
		default:
			is = false
		}
		changed = changed || is
	})
	return changed
}

func (a *app) askSecrets(ctx context.Context, names []string) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range names {
		value, err := a.askSecret(ctx, name+": ", len(names) == 1)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = value
	}
	return out, nil
}

func (a *app) teamAppsAdd(ctx context.Context, args []string) error {
	fs := a.flags("team-apps add", "--app APP --project PROJECT [options] NAME")
	req := api.NewTeamApp{}
	fs.StringVar(&req.Template, "app", "", "the `app` of the catalog that it is")
	fs.StringVar(&req.Project, "project", "", "the `project` whose members can open it")
	var s teamSettings
	s.flags(fs)
	fs.BoolVar(&s.NoFiles, "no-files", false, "it keeps no files, so any machine will do")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	switch {
	case req.Template == "":
		return errors.New("say with --app which one it is; to see those there are: cfab templates")
	case req.Project == "":
		return errors.New("say with --project whose members can open it")
	}
	if err := api.CheckTeamAppName(pos[0]); err != nil {
		return err
	}
	req.Name = pos[0]
	s.apply(fs, &req.TeamAppSettings)
	c, err := savedClient()
	if err != nil {
		return err
	}
	if req.Secrets, err = a.askSecrets(ctx, s.secrets); err != nil {
		return err
	}
	var t api.TeamApp
	if err := c.call(ctx, "POST", "/team-apps", req, &t); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Added. Members of %s can open it at %s/open/%s once it runs.\nTo see how it is doing: cfab team-apps show %s\n", t.Project, c.Server, t.Name, t.Name)
	return nil
}

func (a *app) teamAppsChange(ctx context.Context, args []string) error {
	fs := a.flags("team-apps change", "NAME [options]")
	var s teamSettings
	s.flags(fs)
	fs.BoolVar(&s.NoFiles, "no-files", false, "whether it keeps no files; those that it has stay where they are")
	fs.Var(&s.unset, "no-env", "`NAME` of a variable to take away again; may be repeated")
	fs.Var(&s.forget, "no-secret", "`NAME` of a secret variable to remove; may be repeated")
	c, t, err := a.teamApp(ctx, fs, args)
	if err != nil {
		return err
	}
	if t.Manage == nil {
		return errors.New("only an administrator can do this")
	}
	change := api.TeamAppChange{Remove: s.forget}
	settings := t.Manage.Settings
	if s.apply(fs, &settings) {
		change.Settings = &settings
	} else if len(s.secrets)+len(s.forget) == 0 {
		fs.Usage()
		return errors.New("say what to change")
	}
	if change.Secrets, err = a.askSecrets(ctx, s.secrets); err != nil {
		return err
	}
	return a.changeTeam(ctx, c, t.Name, change, "Changed.")
}

func (a *app) changeTeam(ctx context.Context, c *client, name string, change api.TeamAppChange, done string) error {
	var t api.TeamApp
	if err := c.call(ctx, "PATCH", teamPath(name), change, &t); err != nil {
		return err
	}
	if t.State != api.TeamRunning && t.State != api.TeamStopped {
		done += " It starts again with that. Its files stay as they are."
	}
	fmt.Fprintln(a.out, done)
	return nil
}

func (a *app) teamAppsUpdate(ctx context.Context, args []string) error {
	fs := a.flags("team-apps update", "NAME [--version N | --back]")
	version := fs.Int("version", 0, "the version of the catalog to use (default: the newest)")
	back := fs.Bool("back", false, "go back to the version before the last update")
	c, t, err := a.teamApp(ctx, fs, args)
	if err != nil {
		return err
	}
	m := t.Manage
	switch {
	case m == nil:
		return errors.New("only an administrator can do this")
	case *back && *version != 0:
		return errors.New("--back and --version do not go together")
	case *back && m.Previous == 0:
		return errors.New("it has not been updated, so there is no version to go back to")
	case *back:
		*version = m.Previous
	case *version == 0 && m.Latest == 0:
		return fmt.Errorf("%s is not in the catalog any more, so there is no newer version", m.Template)
	case *version == 0:
		*version = m.Latest
	}
	if *version == m.Version {
		fmt.Fprintf(a.out, "It uses version %d already.\n", m.Version)
		return nil
	}
	return a.changeTeam(ctx, c, t.Name, api.TeamAppChange{Version: version}, fmt.Sprintf("Changed from version %d to %d.", m.Version, *version))
}

func (a *app) teamAppsLogs(ctx context.Context, args []string) error {
	fs := a.flags("team-apps logs", "[-f] NAME")
	follow := fs.Bool("f", false, "keep going until it is stopped or changed")
	_, t, err := a.teamApp(ctx, fs, args)
	if err != nil {
		return err
	}
	switch {
	case t.Manage == nil:
		return errors.New("only an administrator can do this")
	case t.Manage.Run == "":
		return errors.New("it has not run yet")
	case *follow:
		return a.logs(ctx, []string{"-f", t.Manage.Run})
	}
	return a.logs(ctx, []string{t.Manage.Run})
}

func (a *app) teamAppsStop(ctx context.Context, what string, args []string) error {
	pos, err := parse(a.flags("team-apps "+what, "NAME"), args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var t api.TeamApp
	if err := c.call(ctx, "POST", teamPath(pos[0])+"/"+what, nil, &t); err != nil {
		return err
	}
	if what == "stop" {
		fmt.Fprintf(a.out, "Stopped. It keeps its files and its address. To start it again: cfab team-apps start %s\n", t.Name)
	} else {
		fmt.Fprintf(a.out, "Started. To see how it is doing: cfab team-apps show %s\n", t.Name)
	}
	return nil
}

func (a *app) teamAppsRemove(ctx context.Context, args []string) error {
	fs := a.flags("team-apps remove", "NAME [--delete-files]")
	files := fs.Bool("delete-files", false, "delete its files too, for good")
	c, t, err := a.teamApp(ctx, fs, args)
	if err != nil {
		return err
	}
	if m := t.Manage; m != nil && m.FilesOn != "" && !*files {
		return fmt.Errorf("%s has files on %s, and nobody can get at them without it. To delete them for good as well: cfab team-apps remove --delete-files %s", t.Name, m.FilesOn, t.Name)
	}
	query := ""
	if *files {
		query = "?files=delete"
	}
	if err := c.call(ctx, "DELETE", teamPath(t.Name)+query, nil, nil); err != nil {
		return err
	}
	fmt.Fprintln(a.out, "Removed.")
	return nil
}

// openTeamApp waits until an app of a team can be used, and makes a link to it.
func (a *app) openTeamApp(ctx context.Context, c *client, name string) error {
	said := ""
	for {
		var t api.TeamApp
		if err := c.call(ctx, "GET", teamPath(name), nil, &t); err != nil {
			return err
		}
		now := string(t.State)
		if t.Reason != "" {
			now += ": " + t.Reason
		}
		switch {
		case !t.CanOpen:
			return fmt.Errorf("only members of the project %s can open it", t.Project)
		case t.State == api.TeamStopped:
			return fmt.Errorf("%s is %s", name, plain(now))
		case t.State == api.TeamRunning:
			return a.printLink(ctx, c, t.Title, name)
		case now != said:
			fmt.Fprintf(a.err, "%s is %s\n", name, plain(now))
			said = now
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
