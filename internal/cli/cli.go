// Package cli is the cfab command.
package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"compufab/internal/agent"
	"compufab/internal/api"
	"compufab/internal/container"
	"compufab/internal/server"
)

const usage = `CompuFab runs containers on a pool of machines.

Jobs
  cfab run [options] IMAGE [COMMAND...]   run a job and follow its output
  cfab runs                               list recent runs
  cfab show RUN                           show one run
  cfab logs [-f] RUN                      print a run's output
  cfab stop RUN                           stop a run

Access
  cfab login SERVER --token TOKEN [--fingerprint HEX]

Machines
  cfab nodes                              list nodes
  cfab nodes token                        make a token that lets one machine join
  cfab nodes remove [--force] NODE        remove a node

Services
  cfab server init                        create a server
  cfab server                             run the server
  cfab server token                       make another administrator token
  cfab agent join SERVER --token TOKEN    add this machine to a server
  cfab agent                              run the agent

Add --help to a command to see its options.
`

type app struct {
	version  string
	out, err io.Writer
}

// exitCode ends the program with a job's own exit code.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

// Main runs one command and returns the process exit code.
func Main(version string, args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a := &app{version, stdout, stderr}
	err := a.dispatch(ctx, args)
	var code exitCode
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.As(err, &code):
		return int(code)
	case errors.Is(err, context.Canceled):
		return 130
	}
	fmt.Fprintln(stderr, "cfab:", err)
	return 1
}

func (a *app) dispatch(ctx context.Context, args []string) error {
	name := "help"
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	sub := ""
	if (name == "server" || name == "agent" || name == "nodes") && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch strings.TrimSpace(name + " " + sub) {
	case "help", "-h", "--help":
		fmt.Fprint(a.out, usage)
		return nil
	case "version", "--version":
		fmt.Fprintln(a.out, "cfab", a.version)
		return nil
	case "server init":
		return a.serverInit(args)
	case "server token":
		return a.serverToken(args)
	case "server":
		return a.server(ctx, args)
	case "agent join":
		return a.agentJoin(ctx, args)
	case "agent":
		return a.agent(ctx, args)
	case "login":
		return a.login(ctx, args)
	case "run":
		return a.run(ctx, args)
	case "runs":
		return a.runs(ctx, args)
	case "show":
		return a.show(ctx, args)
	case "logs":
		return a.logs(ctx, args)
	case "stop":
		return a.stop(ctx, args)
	case "nodes":
		return a.nodes(ctx, args)
	case "nodes token":
		return a.nodesToken(ctx, args)
	case "nodes remove":
		return a.nodesRemove(ctx, args)
	}
	return fmt.Errorf("unknown command %q; see: cfab help", strings.TrimSpace(name+" "+sub))
}

func (a *app) flags(name, args string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.err)
	fs.Usage = func() {
		fmt.Fprintf(a.err, "Usage: cfab %s %s\n", name, args)
		fs.PrintDefaults()
	}
	return fs
}

// parse accepts options before or after the n expected arguments.
func parse(fs *flag.FlagSet, args []string, n int) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
	if len(pos) != n {
		fs.Usage()
		return nil, fmt.Errorf("expected %d argument(s), got %d", n, len(pos))
	}
	return pos, nil
}

func defaultDir(kind string) string {
	if os.Geteuid() == 0 {
		return "/var/lib/cfab/" + kind
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "cfab-" + kind
	}
	return filepath.Join(dir, "cfab", kind)
}

func (a *app) logger() *slog.Logger { return slog.New(slog.NewTextHandler(a.err, nil)) }

func (a *app) loginHint(host, fingerprint, token string) {
	fmt.Fprintf(a.out, "  cfab login https://%s:8443 --fingerprint %s --token %s\n", host, fingerprint, token)
}

func (a *app) serverInit(args []string) error {
	fs := a.flags("server init", "[options]")
	dir := fs.String("data", defaultDir("server"), "`directory` for the server's data")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	token, fingerprint, err := server.Init(*dir)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	fmt.Fprintf(a.out, "Created a server in %s\n\nStart it:\n  cfab server --data %q\n\nThen log in as the administrator. This token is shown only once:\n", *dir, *dir)
	a.loginHint(host, fingerprint, token)
	return nil
}

func (a *app) serverToken(args []string) error {
	fs := a.flags("server token", "[options]")
	dir := fs.String("data", defaultDir("server"), "`directory` of the server's data")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	token, fingerprint, err := server.AdminToken(*dir)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	a.loginHint(host, fingerprint, token)
	return nil
}

func (a *app) server(ctx context.Context, args []string) error {
	fs := a.flags("server", "[options]")
	dir := fs.String("data", defaultDir("server"), "`directory` of the server's data")
	listen := fs.String("listen", ":8443", "`address` to listen on")
	hosts := fs.String("hosts", "", "extra `names` for the server's certificate, separated by commas")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	name, _ := os.Hostname()
	s, err := server.Open(*dir, append(strings.Split(*hosts, ","), name), a.logger())
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	return s.Serve(ctx, l)
}

func (a *app) agentJoin(ctx context.Context, args []string) error {
	fs := a.flags("agent join", "SERVER --token TOKEN [options]")
	dir := fs.String("state", defaultDir("agent"), "`directory` for the agent's identity and runs")
	token := fs.String("token", os.Getenv("CFAB_JOIN_TOKEN"), "`token` from: cfab nodes token (or set CFAB_JOIN_TOKEN)")
	host, _ := os.Hostname()
	name := fs.String("name", host, "`name` for this node")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	addr := strings.TrimRight(strings.TrimPrefix(pos[0], "https://"), "/")
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "8443")
	}
	cfg, err := agent.Join(ctx, *dir, addr, *token, *name)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Joined as node %s (%s).\n\nStart the agent:\n  cfab agent --state %q\n", *name, cfg.NodeID, *dir)
	return nil
}

func (a *app) agent(ctx context.Context, args []string) error {
	fs := a.flags("agent", "[options]")
	dir := fs.String("state", defaultDir("agent"), "`directory` of the agent's identity and runs")
	socket := fs.String("runtime", "", "Docker or Podman `socket` (default: look in the usual places)")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	if *socket == "" {
		found, err := container.Find()
		if err != nil {
			return err
		}
		*socket = found
	}
	log := a.logger()
	log.Info("starting", "runtime", *socket, "state", *dir)
	x, err := agent.Open(ctx, *dir, container.New(*socket), a.version, log)
	if err != nil {
		return err
	}
	x.Run(ctx)
	return nil
}

func (a *app) login(ctx context.Context, args []string) error {
	fs := a.flags("login", "SERVER --token TOKEN [options]")
	token := fs.String("token", os.Getenv("CFAB_TOKEN"), "API `token` (or set CFAB_TOKEN)")
	fingerprint := fs.String("fingerprint", "", "the server's `fingerprint`; needed unless its certificate is publicly trusted")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	if *token == "" {
		return errors.New("a --token is required")
	}
	c, err := newClient(login{pos[0], *token, *fingerprint})
	if err != nil {
		return err
	}
	var u api.User
	if err := c.call(ctx, "GET", "/whoami", nil, &u); err != nil {
		return err
	}
	if err := c.save(); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Logged in to %s as %s.\n", c.Server, u.Name)
	return nil
}

type envFlag map[string]string

func (e envFlag) String() string { return "" }
func (e envFlag) Set(s string) error {
	k, v, ok := strings.Cut(s, "=")
	if !ok {
		if v, ok = os.LookupEnv(k); !ok {
			return fmt.Errorf("%s is not set here; use NAME=VALUE", k)
		}
	}
	e[k] = v
	return nil
}

func (a *app) run(ctx context.Context, args []string) error {
	spec := api.RunSpec{Env: map[string]string{}}
	fs := a.flags("run", "[options] IMAGE [COMMAND...]")
	fs.Float64Var(&spec.CPUs, "cpus", 1, "CPUs to reserve")
	fs.Func("memory", "`memory` to reserve, such as 512MiB (default 1GiB)", func(s string) (err error) {
		spec.Memory, err = api.ParseBytes(s)
		return err
	})
	fs.StringVar(&spec.Name, "name", "", "a `label` for you to recognize the run by")
	fs.Var(envFlag(spec.Env), "env", "`NAME=VALUE` to set in the container; may be repeated")
	project := fs.String("project", "default", "`project` to run in")
	detach := fs.Bool("d", false, "print the run's ID and return at once")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return errors.New("an image is required")
	}
	spec.Image, spec.Command = fs.Arg(0), fs.Args()[1:]
	c, err := savedClient()
	if err != nil {
		return err
	}
	r, err := c.submit(ctx, *project, spec)
	if err != nil {
		return err
	}
	if *detach {
		fmt.Fprintln(a.out, r.ID)
		return nil
	}
	fmt.Fprintf(a.err, "run %s %s\n", r.ID, describe(r))
	return a.attend(ctx, c, r.ID)
}

// submit repeats the request if the answer is lost. The key makes sure that
// this never starts a second run.
func (c *client) submit(ctx context.Context, project string, spec api.RunSpec) (r api.Run, err error) {
	header := http.Header{"Idempotency-Key": {rand.Text()}}
	for try := 0; try < 3; try++ {
		var resp *http.Response
		if resp, err = c.open(ctx, "POST", "/projects/"+url.PathEscape(project)+"/runs", header, spec); err == nil {
			err = decode(resp, &r)
		}
		if err == nil || errors.As(err, new(*api.Error)) || ctx.Err() != nil {
			return r, err
		}
		time.Sleep(time.Second)
	}
	return r, err
}

// attend follows a run to its end and reports how it went.
func (a *app) attend(ctx context.Context, c *client, id string) error {
	err := c.follow(ctx, id, a.out)
	if ctx.Err() != nil {
		fmt.Fprintf(a.err, "\nrun %s continues. Follow it: cfab logs -f %s   Stop it: cfab stop %s\n", id, id, id)
	}
	if err != nil {
		return err
	}
	var r api.Run
	if err := c.call(ctx, "GET", "/runs/"+url.PathEscape(id), nil, &r); err != nil {
		return err
	}
	fmt.Fprintf(a.err, "run %s %s\n", r.ID, describe(r))
	switch {
	case r.State == api.Succeeded:
		return nil
	case r.ExitCode != nil && *r.ExitCode > 0 && *r.ExitCode < 256:
		return exitCode(*r.ExitCode)
	}
	return exitCode(1)
}

func describe(r api.Run) string {
	s := string(r.State)
	if r.Reason != "" {
		s += ": " + r.Reason
	}
	if r.Node != "" {
		s += " (on " + r.Node + ")"
	}
	return s
}

func age(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func (a *app) table(header string, rows func(row func(cells ...any))) error {
	w := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, header)
	rows(func(cells ...any) {
		for i, c := range cells {
			if i > 0 {
				fmt.Fprint(w, "\t")
			}
			fmt.Fprint(w, c)
		}
		fmt.Fprintln(w)
	})
	return w.Flush()
}

func (a *app) runs(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("runs", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var rs []api.Run
	if err := c.call(ctx, "GET", "/runs", nil, &rs); err != nil {
		return err
	}
	return a.table("RUN\tNAME\tIMAGE\tNODE\tCREATED\tSTATE", func(row func(...any)) {
		for _, r := range rs {
			state := string(r.State)
			if r.Reason != "" {
				state += ": " + r.Reason
			}
			row(r.ID, r.Spec.Name, r.Spec.Image, r.Node, age(r.CreatedAt), state)
		}
	})
}

func (a *app) show(ctx context.Context, args []string) error {
	pos, err := parse(a.flags("show", "RUN"), args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var r api.Run
	if err := c.call(ctx, "GET", "/runs/"+url.PathEscape(pos[0]), nil, &r); err != nil {
		return err
	}
	w := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
	line := func(k string, v any) {
		if s := fmt.Sprint(v); s != "" {
			fmt.Fprintf(w, "%s\t%s\n", k, s)
		}
	}
	when := func(k string, t *time.Time) {
		if t != nil {
			line(k, t.Local().Format(time.DateTime))
		}
	}
	line("Run", r.ID)
	line("Name", r.Spec.Name)
	line("State", r.State)
	line("Reason", r.Reason)
	if r.ExitCode != nil {
		line("Exit code", *r.ExitCode)
	}
	line("Project", r.Project)
	line("User", r.User)
	line("Node", r.Node)
	line("Image", r.Spec.Image)
	line("Command", strings.Join(r.Spec.Command, " "))
	line("Reserved", fmt.Sprintf("%g CPUs, %s", r.Spec.CPUs, r.Spec.Memory.Human()))
	when("Created", &r.CreatedAt)
	when("Assigned", r.AssignedAt)
	when("Started", r.StartedAt)
	when("Finished", r.FinishedAt)
	return w.Flush()
}

func (a *app) logs(ctx context.Context, args []string) error {
	fs := a.flags("logs", "[-f] RUN")
	follow := fs.Bool("f", false, "keep going until the run ends")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	if *follow {
		return c.follow(ctx, pos[0], a.out)
	}
	resp, err := c.open(ctx, "GET", "/runs/"+url.PathEscape(pos[0])+"/logs", nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(a.out, resp.Body)
	return err
}

func (a *app) stop(ctx context.Context, args []string) error {
	pos, err := parse(a.flags("stop", "RUN"), args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var r api.Run
	if err := c.call(ctx, "POST", "/runs/"+url.PathEscape(pos[0])+"/stop", nil, &r); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "run %s %s\n", r.ID, describe(r))
	return nil
}

func (a *app) nodes(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("nodes", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var ns []api.Node
	if err := c.call(ctx, "GET", "/nodes", nil, &ns); err != nil {
		return err
	}
	return a.table("NODE\tNAME\tSTATE\tRUNS\tCPUS\tMEMORY\tPLATFORM\tLAST SEEN", func(row func(...any)) {
		for _, n := range ns {
			state, seen, platform := "offline", "never", ""
			if n.Online {
				state = "online"
			}
			if n.LastSeenAt != nil {
				seen, platform = age(*n.LastSeenAt), n.Info.OS+"/"+n.Info.Arch
			}
			row(n.ID, n.Name, state, n.ActiveRuns, n.Info.CPUs, n.Info.Memory.Human(), platform, seen)
		}
	})
}

func (a *app) nodesToken(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("nodes token", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var t api.JoinToken
	if err := c.call(ctx, "POST", "/join-tokens", nil, &t); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Run this on the machine to add. It works once, until %s:\n\n  cfab agent join %s --token %s\n",
		t.ExpiresAt.Local().Format(time.TimeOnly), strings.TrimPrefix(c.Server, "https://"), t.Token)
	return nil
}

func (a *app) nodesRemove(ctx context.Context, args []string) error {
	fs := a.flags("nodes remove", "[--force] NODE")
	force := fs.Bool("force", false, "mark its unfinished runs as failed; containers still going there are not stopped")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	path := "/nodes/" + url.PathEscape(pos[0])
	if *force {
		path += "?force=1"
	}
	return c.call(ctx, "DELETE", path, nil, nil)
}
