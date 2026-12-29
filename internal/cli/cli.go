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
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	"compufab/internal/agent"
	"compufab/internal/api"
	"compufab/internal/container"
	"compufab/internal/install"
	"compufab/internal/server"
)

const usage = `CompuFab runs containers on a pool of machines.

Jobs
  cfab run [options] IMAGE [COMMAND...]   run a job and follow its output
  cfab runs                               list recent runs
  cfab show RUN                           show one run, and why it is waiting
  cfab logs [-f] RUN                      print a run's output
  cfab outputs [--to DIR] RUN             list or download the files a run left
  cfab stop RUN                           stop a run
  cfab lock | unlock RUN                  keep a run from being stopped by mistake
  cfab nodes                              show the machines and what is free

Apps, such as JupyterLab
  cfab templates                          list the apps there are
  cfab launch [options] APP               start one, and make a link that opens it
  cfab open RUN | TEAM-APP                make another link, or one to an app of your team
  cfab extend RUN                         keep one going that nobody has used lately
  cfab team-apps                          list the apps of your teams, with their addresses
  cfab workspaces                         list the places where your files are kept
  cfab workspaces add | remove NAME       create one, or delete it with its files

Access
  cfab login SERVER --token TOKEN [--fingerprint HEX]
  cfab portal                             make a link that opens the web portal
  cfab mcp [options]                      let an AI assistant use the pool, as you

This machine, for its owner
  cfab agent join SERVER --token TOKEN    add it to a pool
  cfab agent                              run the agent
  cfab agent offer [options]              show or change what the pool may use
  cfab agent pause [--evict]              take no new work, or stop it all
  cfab agent resume                       take work again

The pool, for administrators
  cfab server init                        create a server
  cfab server                             run the server
  cfab server token                       make another administrator token
  cfab server backup FILE                 save everything the server knows; it may be running
  cfab server restore FILE                make a server from that again
  cfab nodes token                        make a token that lets one machine join
  cfab nodes drain | resume NODE          keep new work off a node, or let it back
  cfab nodes remove [--force] NODE        remove a node
  cfab users                              list people
  cfab users add NAME [options]           add someone and make their sign-in link
  cfab users link NAME                    make a new link, if they are locked out
  cfab users disable | enable NAME        stop someone's access, or restore it
  cfab users identity NAME [options]      set their user ID on shared storage
  cfab projects                           list projects, their limits and use
  cfab projects add NAME [options]        create a project
  cfab projects limit NAME [options]      change what it may use at once
  cfab projects join | leave NAME USER    change who is in it
  cfab templates show NAME                print an app's template
  cfab templates set NAME FILE            add an app, or a new version of one
  cfab templates remove NAME              take an app out of the catalog
  cfab team-apps add NAME [options]       give a project an app that all its members use
  cfab team-apps show NAME                show how one is doing
  cfab team-apps logs [-f] NAME           print its output
  cfab team-apps change NAME [options]    change its settings
  cfab team-apps update NAME [options]    use the newest version of the app, or go back
  cfab team-apps stop | start NAME        stop it until it is started again
  cfab team-apps remove NAME              remove it
  cfab registries                         list the logins for private images
  cfab registries add NAME [options]      add one, for a registry or for a path there
  cfab registries change NAME [options]   change who may use one, or its token
  cfab registries remove NAME             remove one
  cfab storage                            show what logs and outputs take up on the server
  cfab storage keep [options]             set after how many days they are deleted
  cfab metrics                            print the numbers for monitoring
  cfab metrics token                      make the token that Prometheus needs for them
  cfab audit                              show who did what

This program
  cfab version                            say which release it is
  cfab update [--version NUMBER]          change to the latest release, or to another
  cfab install                            put this file in its place, with its services
  cfab uninstall                          remove it, but keep all data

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
	fmt.Fprintln(stderr, "cfab:", plain(err))
	if errors.Is(err, os.ErrPermission) && os.Geteuid() > 0 && (args[0] == "server" || args[0] == "agent") {
		fmt.Fprintln(stderr, "This belongs to another user of this machine. Try it with sudo.")
	}
	return 1
}

func (a *app) dispatch(ctx context.Context, args []string) error {
	name := "help"
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	sub := ""
	if groups[name] && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch strings.TrimSpace(name + " " + sub) {
	case "help", "-h", "--help":
		fmt.Fprint(a.out, usage)
		return nil
	case "version", "--version":
		fmt.Fprintln(a.out, "cfab", a.version)
		return nil
	case "update":
		return a.update(ctx, args)
	case "install":
		return a.install(ctx, args)
	case "uninstall":
		return a.uninstall(ctx, args)
	case "server init":
		return a.serverInit(args)
	case "server token":
		return a.serverToken(args)
	case "server backup":
		return a.serverBackup(ctx, args)
	case "server restore":
		return a.serverRestore(ctx, args)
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
	case "launch":
		return a.launch(ctx, args)
	case "open":
		return a.openApp(ctx, args)
	case "extend", "lock", "unlock":
		return a.keep(ctx, name, args)
	case "workspaces", "workspaces add", "workspaces remove":
		return a.workspaces(ctx, sub, args)
	case "templates", "templates show", "templates set", "templates remove":
		return a.templates(ctx, sub, args)
	case "team-apps":
		return a.teamApps(ctx, args)
	case "team-apps show":
		return a.teamAppsShow(ctx, args)
	case "team-apps add":
		return a.teamAppsAdd(ctx, args)
	case "team-apps change":
		return a.teamAppsChange(ctx, args)
	case "team-apps update":
		return a.teamAppsUpdate(ctx, args)
	case "team-apps logs":
		return a.teamAppsLogs(ctx, args)
	case "team-apps stop", "team-apps start":
		return a.teamAppsStop(ctx, sub, args)
	case "team-apps remove":
		return a.teamAppsRemove(ctx, args)
	case "relay":
		return a.relay(ctx, args)
	case "nodes":
		return a.nodes(ctx, args)
	case "nodes token":
		return a.nodesToken(ctx, args)
	case "nodes remove":
		return a.nodesRemove(ctx, args)
	case "nodes drain", "nodes resume":
		return a.nodesDrain(ctx, sub, args)
	case "outputs":
		return a.outputs(ctx, args)
	case "mcp":
		return a.mcp(ctx, args)
	case "portal":
		return a.portal(ctx, args)
	case "agent offer":
		return a.agentOffer(ctx, args)
	case "agent pause":
		return a.agentPause(args)
	case "agent resume":
		return a.agentResume(args)
	case "users":
		return a.users(ctx, args)
	case "users add":
		return a.usersAdd(ctx, args)
	case "users link":
		return a.usersLink(ctx, args)
	case "users disable", "users enable":
		return a.usersDisable(ctx, sub, args)
	case "users identity":
		return a.usersIdentity(ctx, args)
	case "projects":
		return a.projects(ctx, args)
	case "projects add", "projects limit":
		return a.projectsLimit(ctx, sub, args)
	case "projects join", "projects leave":
		return a.projectsMember(ctx, sub, args)
	case "registries":
		return a.registries(ctx, args)
	case "registries add", "registries change":
		return a.registriesSave(ctx, sub, args)
	case "registries remove":
		return a.registriesRemove(ctx, args)
	case "storage":
		return a.storage(ctx, args)
	case "metrics":
		return a.metrics(ctx, args)
	case "metrics token":
		return a.metricsToken(ctx, args)
	case "storage keep":
		return a.storageKeep(ctx, args)
	case "audit":
		return a.audit(ctx, args)
	}
	return fmt.Errorf("unknown command %q; see: cfab help", strings.TrimSpace(name+" "+sub))
}

// groups are the commands that have commands of their own.
var groups = map[string]bool{"server": true, "agent": true, "nodes": true, "users": true, "projects": true, "workspaces": true, "templates": true, "team-apps": true, "registries": true, "storage": true, "metrics": true}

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

// systemDir is where the services of the whole machine keep the data of a server or an agent.
func systemDir(kind string) string { return "/var/lib/cfab/" + kind }

func defaultDir(kind string) string {
	if os.Geteuid() == 0 {
		return systemDir(kind)
	}
	dir, err := install.ConfigDir()
	if err != nil {
		return "cfab-" + kind
	}
	dir = filepath.Join(dir, "cfab", kind)
	if _, err := os.Stat(dir); err != nil {
		if _, err := os.Stat(systemDir(kind)); err == nil {
			return systemDir(kind) // Without sudo this ends in "permission denied", which says what is wrong.
		}
	}
	return dir
}

func (a *app) logger() *slog.Logger { return slog.New(slog.NewTextHandler(a.err, nil)) }

func (a *app) loginHint(fingerprint, token string) {
	host, _ := os.Hostname()
	name, note := host, ""
	if !leadsHere(host) {
		name, note = "localhost", fmt.Sprintf("\nThis machine's own name, %s, does not lead to it. So this uses localhost, which works only here.\nAnywhere else, put a name or address in its place that does lead here.\n", host)
	}
	fmt.Fprintf(a.out, "  cfab login https://%s:8443 --fingerprint %s --token %s\n%s", name, fingerprint, token, note)
}

// leadsHere tells whether a name is one of this machine's. Its own name may be
// missing from the network's directory, or belong to another machine there.
func leadsHere(name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	found, _ := net.DefaultResolver.LookupIPAddr(ctx, name)
	own, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(found, func(f net.IPAddr) bool {
		return f.IP.IsLoopback() || slices.ContainsFunc(own, func(o net.Addr) bool {
			n, ok := o.(*net.IPNet)
			return ok && n.IP.Equal(f.IP)
		})
	})
}

// count says "1 file" or "2 files".
func count[N int | int64 | float64](n N, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%v %s", n, what)
}

func (a *app) serverInit(args []string) error {
	fs := a.flags("server init", "[options]")
	dir := fs.String("data", defaultDir("server"), "`directory` for the server's data")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	if err := becomeOwner(*dir); err != nil {
		return err
	}
	token, fingerprint, err := server.Init(*dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Created a server in %s\n\nStart it:\n  %s\n\nThen log in as the administrator. This token is shown only once:\n", *dir, serviceCommand("server", "--data", *dir))
	a.loginHint(fingerprint, token)
	fmt.Fprintf(a.out, "\nAfter that, this opens the web portal:\n  cfab portal\n")
	return nil
}

func (a *app) serverToken(args []string) error {
	fs := a.flags("server token", "[options]")
	dir := fs.String("data", defaultDir("server"), "`directory` of the server's data")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	if err := becomeOwner(*dir); err != nil {
		return err
	}
	token, fingerprint, err := server.AdminToken(*dir)
	if err != nil {
		return err
	}
	a.loginHint(fingerprint, token)
	return nil
}

func (a *app) serverBackup(ctx context.Context, args []string) error {
	fs := a.flags("server backup", "[options] FILE")
	dir := fs.String("data", defaultDir("server"), "`directory` of the server's data")
	small := fs.Bool("no-outputs", false, "leave out the files that runs left, which may be most of it")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	if pos[0] == "-" {
		return server.Backup(ctx, *dir, a.out, a.version, !*small)
	}
	f, err := os.OpenFile(pos[0], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = server.Backup(ctx, *dir, f, a.version, !*small)
	st, _ := f.Stat()
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		os.Remove(pos[0])
		return err
	}
	fmt.Fprintf(a.out, "Saved the server in %s, %s. Whoever has this file can pose as the server, so keep it safe.\n", pos[0], api.Bytes(st.Size()).Human())
	return nil
}

func (a *app) serverRestore(ctx context.Context, args []string) error {
	fs := a.flags("server restore", "[options] FILE")
	dir := fs.String("data", defaultDir("server"), "`directory` for the server's data; empty, unless FILE is the copy made before an upgrade")
	keep := fs.Bool("keep-queue", false, "start the runs that were waiting, even if they may have run since")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	f := os.Stdin
	if pos[0] != "-" {
		if f, err = os.Open(pos[0]); err != nil {
			return err
		}
		defer f.Close()
	}
	if err := becomeOwner(*dir); err != nil {
		return err
	}
	r, err := server.Restore(ctx, *dir, f, *keep)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Restored the server in %s as it was on %s.\n", *dir, r.At.Local().Format("2 January 2006 at 15:04"))
	if r.Replaced != "" {
		fmt.Fprintf(a.out, "The database that was there is now %s.\n", r.Replaced)
	}
	if r.Ended > 0 {
		fmt.Fprintf(a.out, "Runs that were waiting then and are not started now, since they may have run in the meantime: %d.\n", r.Ended)
	}
	fmt.Fprintf(a.out, "\nStart it:\n  %s\n", serviceCommand("server", "--data", *dir))
	return nil
}

func (a *app) server(ctx context.Context, args []string) error {
	fs := a.flags("server", "[options]")
	dir := fs.String("data", defaultDir("server"), "`directory` of the server's data")
	listen := fs.String("listen", ":8443", "`address` to listen on")
	hosts := fs.String("hosts", "", "extra `names` for the built-in certificate, separated by commas")
	o := server.Options{Version: a.version, Log: a.logger()}
	fs.StringVar(&o.Cert, "cert", "", "certificate `file` for browsers, in PEM format (default: the built-in one, which they will not trust)")
	fs.StringVar(&o.Key, "key", "", "private key `file` for --cert")
	fs.DurationVar(&o.LostAfter, "lost-after", 5*time.Minute, "how long a node may be away before runs that allow it start again elsewhere")
	appPorts := fs.String("app-ports", "8500-8599", "`ports` at which apps are opened, one for each; or \"none\"")
	fs.StringVar(&o.AppDomain, "app-domain", "", "open apps at names below this `domain` instead, such as RUN.apps.example.org; needs a wildcard DNS record, and a wildcard certificate if --cert is used")
	var with server.SignInProvider
	fs.StringVar(&with.Issuer, "oidc-issuer", "", "let people also sign in through the OpenID Connect provider at this `address`, such as https://login.microsoftonline.com/TENANT-ID/v2.0")
	fs.StringVar(&with.Client, "oidc-client", "", "the client `ID` that the provider gave to CompuFab")
	fs.StringVar(&with.SecretFile, "oidc-secret", "", "`file` with the client secret that goes with it")
	fs.StringVar(&with.Name, "oidc-name", "", "what people call the provider, for the button: \"Sign in with `NAME`\"")
	fs.BoolVar(&with.NewAccounts, "oidc-new-accounts", false, "give whoever the provider lets in an account, as a member without a project (default: only connect accounts that exist)")
	fs.Func("max-outputs", "largest `size` of the files kept for one run (default 10GiB)", func(s string) error {
		b, err := api.ParseBytes(s)
		o.MaxOutputs = int64(b)
		return err
	})
	fs.Func("max-upload", "largest `size` of the files that are sent with one job (default 1GiB)", func(s string) error {
		b, err := api.ParseBytes(s)
		o.MaxUpload = int64(b)
		return err
	})
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	if (o.Cert == "") != (o.Key == "") {
		return errors.New("--cert and --key go together")
	}
	if with != (server.SignInProvider{}) {
		if with.Issuer == "" || with.Client == "" || with.SecretFile == "" {
			return errors.New("--oidc-issuer, --oidc-client and --oidc-secret go together, and the other --oidc options need them")
		}
		o.SignIn = &with
	}
	if o.LostAfter < time.Second {
		return errors.New("--lost-after must be at least 1s")
	}
	name, _ := os.Hostname()
	o.Hosts = append(strings.Split(*hosts, ","), name)
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	if o.AppDomain == "" {
		if o.AppListeners, err = listenForApps(*appPorts, *listen, o.Log); err != nil {
			return err
		}
	}
	if err := becomeOwner(*dir); err != nil {
		return err
	}
	s, err := server.Open(*dir, o)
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
	fmt.Fprintf(a.out, "Joined as node %s (%s).\n\nStart the agent:\n  %s\n", *name, cfg.NodeID, serviceCommand("agent", "--state", *dir))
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
	x, err := agent.Open(ctx, *dir, container.New(*socket), agent.NvidiaSMI, a.version, log)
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
	fs.IntVar(&spec.GPUs, "gpus", 0, "GPUs to reserve")
	fs.StringVar(&spec.GPUModel, "gpu-model", "", "a `model` they must be of, such as A100; without --gpus, this asks for one")
	sizeFlag(fs, &spec.GPUMemory, "gpu-memory", "`memory` that each must have at least, such as 24GiB; without --gpus, this asks for one")
	fs.StringVar(&spec.Name, "name", "", "a `label` for you to recognize the run by")
	fs.Var(envFlag(spec.Env), "env", "`NAME=VALUE` to set in the container; may be repeated")
	fs.DurationVar((*time.Duration)(&spec.TimeLimit), "time-limit", 0, "stop it after this long, such as 2h; short runs can often start sooner")
	var send listFlag
	fs.Var(&send, "send", "a `file` or folder for the job, which finds it in "+api.SentPath+" and starts there; . means what is in this folder; may be repeated")
	fs.StringVar(&spec.Outputs, "outputs", api.DefaultOutputs, "`directory` in the container whose files are kept")
	sizeFlag(fs, &spec.Disk, "disk", "`size` of the disk space it may use, with its workspace (default 5GiB)")
	fs.StringVar(&spec.Workspace, "workspace", "", "one of your workspaces by `name`, or shared/NAME; it appears at /workspace")
	rerun := fs.Bool("rerun", false, "if its machine is lost, start it again on another; only for work that is safe to repeat")
	project := fs.String("project", "", "`project` to run in (default: the only one you have, or \"default\")")
	detach := fs.Bool("d", false, "print the run's ID and return at once")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return errors.New("an image is required")
	}
	spec.Image, spec.Command = fs.Arg(0), fs.Args()[1:]
	if *rerun {
		spec.OnNodeLoss = api.Rerun
	}
	if spec.GPUs == 0 && (spec.GPUModel != "" || spec.GPUMemory > 0) {
		spec.GPUs = 1
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	if *project, err = c.projectFor(ctx, *project); err != nil {
		return err
	}
	r, err := a.submitWith(ctx, c, *project, send, spec)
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
func (c *client) submit(ctx context.Context, project, kind string, spec any) (r api.Run, err error) {
	header := http.Header{"Idempotency-Key": {rand.Text()}}
	if c.assistant != "" {
		header.Set(api.AssistantHeader, c.assistant)
	}
	for try := 0; try < 3; try++ {
		var resp *http.Response
		if resp, err = c.open(ctx, "POST", "/projects/"+url.PathEscape(project)+"/"+kind, header, spec); err == nil {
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
	for try := 0; ; try++ {
		if err := c.call(ctx, "GET", "/runs/"+url.PathEscape(id), nil, &r); err != nil {
			return err
		}
		// Whether it left files is known a moment after its end.
		if r.Outputs == nil || r.Outputs.State != "pending" || try == 10 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Fprintf(a.err, "run %s %s\n", r.ID, describe(r))
	switch {
	case r.Outputs == nil:
	case r.Outputs.State == "pending":
		fmt.Fprintf(a.err, "any files it left are still being copied; list them: cfab outputs %s\n", id)
	case r.Outputs.Files > 0:
		fmt.Fprintf(a.err, "it left files; list them: cfab outputs %s\n", id)
	}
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
	return plain(s)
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

// plain makes text that other people or machines chose safe to print. A terminal
// would obey the control characters in it, and could be made to show or do
// something else.
func plain(v any) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return unicode.ReplacementChar
		}
		return r
	}, fmt.Sprint(v))
}

func (a *app) table(header string, rows func(row func(cells ...any))) error {
	w := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, header)
	rows(func(cells ...any) {
		for i, c := range cells {
			if i > 0 {
				fmt.Fprint(w, "\t")
			}
			fmt.Fprint(w, strings.ReplaceAll(plain(c), "\n", " "))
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
		if s := plain(v); s != "" {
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
	if r.TeamApp == "" {
		line("User", r.User)
	}
	line("Team app", r.TeamApp)
	line("Assistant", r.Assistant)
	line("Node", r.Node)
	if t := r.Spec.App; t != nil {
		line("App", fmt.Sprintf("%s, version %d", t.Template, t.Version))
	}
	line("Image", r.Spec.Image)
	line("Command", strings.Join(r.Spec.Command, " "))
	line("Reserved", needs(r.Spec)+", "+r.Spec.Disk.Human()+" of disk")
	if u := r.Use; u != nil {
		line("In use", fmt.Sprintf("%s, %s", count(u.CPUs, "CPU"), u.Memory.Human()))
	}
	for _, g := range r.GPUs {
		line("GPU", fmt.Sprintf("%s (%s)", g, g.ID))
	}
	if u := r.GPUUse; u != nil && r.State.Final() {
		line("GPU use", fmt.Sprintf("%d%% on average, at most %s of memory", u.Average, u.MostMemory.Human()))
	} else if u != nil {
		line("GPU use", fmt.Sprintf("%d%% in the last minute, %d%% on average; %s of memory, at most %s so far", u.Percent, u.Average, u.Memory.Human(), u.MostMemory.Human()))
	}
	if r.Spec.Workspace != "" {
		line("Workspace", r.Spec.Workspace+" at "+r.Spec.WorkspacePath)
	}
	if t := r.Spec.App; t != nil && t.IdleAfter > 0 {
		line("Stops when unused for", t.IdleAfter)
	}
	if r.LockedBy != "" {
		line("Locked by", r.LockedBy)
	}
	if f := r.Sent; f != nil {
		line("Sent with it", fmt.Sprintf("%s, %s", count(f.Files, "file"), f.Size.Human())+keptUntil(f.Until, f.DeletedAt))
	}
	if r.Spec.TimeLimit > 0 {
		line("Time limit", r.Spec.TimeLimit)
	}
	if r.Spec.OnNodeLoss == api.Rerun {
		line("If its node is lost", "start again elsewhere")
	}
	if r.Attempt > 1 {
		line("Attempt", r.Attempt)
	}
	if o := r.Outputs; o != nil {
		s := "being copied from the node"
		if o.State != "pending" {
			s = fmt.Sprintf("%s, %s", count(o.Files, "file"), o.Size.Human())
		}
		if o.Note != "" {
			s += "; " + o.Note
		}
		line("Outputs", s+keptUntil(o.Until, o.DeletedAt))
	}
	if s := keptUntil(r.LogUntil, r.LogDeletedAt); s != "" {
		line("Log", strings.TrimPrefix(s, ", "))
	}
	if w := r.Waiting; w != nil && w.Position > 0 {
		line("Place in line", w.Position)
		if w.StartsBy != nil {
			line("Starts by", w.StartsBy.Local().Format(time.DateTime)+" at the latest, if nothing changes")
		}
		for _, v := range w.Nodes {
			line("  "+v.Node, v.Why)
		}
	}
	when("Created", &r.CreatedAt)
	when("Assigned", r.AssignedAt)
	when("Started", r.StartedAt)
	if r.App != nil {
		when("Ready", r.App.ReadyAt)
		when("Stops unless used", r.App.StopsAt)
	}
	if r.StopsAt != nil {
		line("Stops at", r.StopsAt.Local().Format(time.DateTime)+", because the owner of its node takes that back")
	}
	when("Finished", r.FinishedAt)
	return w.Flush()
}

// keptUntil says when something is deleted, if that is so.
func keptUntil(until, deleted *time.Time) string {
	switch {
	case deleted != nil:
		return ", deleted on " + deleted.Local().Format(time.DateOnly)
	case until != nil:
		return ", kept until " + until.Local().Format(time.DateOnly)
	}
	return ""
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

// needs says how much a run, or an app of the catalog, asks for.
func needs(s api.RunSpec) string {
	out := fmt.Sprintf("%s, %s", count(s.CPUs, "CPU"), s.Memory.Human())
	if s.GPUs > 0 {
		out += ", " + s.GPURequest()
	}
	return out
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
	if err := a.table("NAME\tSTATE\tRUNS\tCPUS USED\tMEMORY USED\tDISK USED\tGPUS USED\tPLATFORM\tLAST SEEN", func(row func(...any)) {
		for _, n := range ns {
			state, seen, platform := string(n.State), "never", ""
			if l := n.Info.Offer.Lending; n.State == api.NodeProblem || n.State == api.NodePaused && l != nil && l.From != nil {
				state += ": " + n.Reason
			}
			if n.LastSeenAt != nil {
				seen, platform = age(*n.LastSeenAt), n.Info.OS+"/"+n.Info.Arch
			}
			disk := n.Reserved.Disk.Human()
			if n.Info.Offer.Disk > 0 {
				disk += " of " + n.Info.Offer.Disk.Human()
			}
			gpus := "none"
			if len(n.Info.GPUs) > 0 {
				gpus = fmt.Sprintf("%d of %d", n.Reserved.GPUs, n.Info.Offer.GPUs)
			}
			row(n.Name, state, n.ActiveRuns, fmt.Sprintf("%g of %g", n.Reserved.CPUs, n.Info.Offer.CPUs),
				n.Reserved.Memory.Human()+" of "+n.Info.Offer.Memory.Human(), disk, gpus, platform, seen)
		}
	}); err != nil || len(ns) == 0 {
		return err
	}
	fmt.Fprintln(a.out)
	for _, n := range ns {
		if n.Info.NoGPUs != "" {
			fmt.Fprintf(a.out, "%s cannot offer its GPUs: %s.\n", plain(n.Name), plain(n.Info.NoGPUs))
		}
		for i, g := range n.Info.GPUs {
			fmt.Fprintf(a.out, "GPU %d of %s: %s, %s.\n", i+1, plain(n.Name), plain(g), plain(gpuState(g)))
		}
	}
	var p api.Pool
	if err := c.call(ctx, "GET", "/pool", nil, &p); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Free in all: %s. ", needs(api.RunSpec{CPUs: p.Free.CPUs, Memory: p.Free.Memory, GPUs: p.Free.GPUs}))
	if p.LargestNode != "" {
		fmt.Fprintf(a.out, "The most one run can get now: %s and %s, on %s.", count(p.Largest.CPUs, "CPU"), p.Largest.Memory.Human(), plain(p.LargestNode))
	}
	fmt.Fprintf(a.out, "\nWaiting: %s.\n", count(p.Queued, "run"))
	return nil
}

func gpuState(g api.GPU) string {
	switch {
	case g.InUse:
		return "in use"
	case g.Kept:
		return "kept by its owner"
	case g.Problem != "":
		return "cannot be used: " + g.Problem
	}
	return "free"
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
	var s api.ServerInfo
	if err := c.call(ctx, "GET", "/server", nil, &s); err != nil {
		return err
	}
	if s.Install != "" {
		fmt.Fprintf(a.out, "If CompuFab is not on the machine yet, install it there:\n\n  %s\n\n", plain(s.Install))
	}
	address, note := strings.TrimPrefix(c.Server, "https://"), c.onlyHere()
	if note != "" && s.Address != "" {
		note = fmt.Sprintf("\n%s is where other machines probably reach the server. On the server's own machine, %s works too, and\nstill does if that address changes.\n", s.Address, address)
		address = s.Address
	}
	fmt.Fprintf(a.out, "Run this on the machine to add. It works once, until %s:\n\n  sudo cfab agent join %s --token %s\n\nOn a Mac, or if CompuFab is installed there only for you, leave out sudo.\n%s",
		t.ExpiresAt.Local().Format(time.TimeOnly), address, t.Token, note)
	return nil
}

func (a *app) nodesRemove(ctx context.Context, args []string) error {
	fs := a.flags("nodes remove", "[--force] NODE")
	force := fs.Bool("force", false, "even if it has unfinished runs or workspaces. Runs started with --rerun move, the rest are marked failed, and workspaces are given up. Containers and files there stay as they are")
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
