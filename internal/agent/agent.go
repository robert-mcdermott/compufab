package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
	"compufab/internal/disk"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

// Config is what joining leaves behind in the state directory.
type Config struct {
	Server string `json:"server"` // host:port
	NodeID string `json:"node_id"`
}

func configPath(dir string) string { return filepath.Join(dir, "agent.json") }
func certPath(dir string) string   { return filepath.Join(dir, "node.pem") }
func caPath(dir string) string     { return filepath.Join(dir, "ca.pem") }

// Join enrolls this machine and saves its identity in dir.
func Join(ctx context.Context, dir, server, token, name string) (Config, error) {
	var cfg Config
	if _, err := os.Stat(configPath(dir)); err == nil {
		return cfg, fmt.Errorf("this machine has already joined; its identity is in %s", dir)
	}
	_, fingerprint, err := pki.ParseJoinToken(token)
	if err != nil {
		return cfg, err
	}
	tlsConfig, err := pki.PinnedConfig(fingerprint)
	if err != nil {
		return cfg, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return cfg, err
	}
	key, csr, err := pki.NewRequest()
	if err != nil {
		return cfg, err
	}
	hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsConfig}}
	body, _ := json.Marshal(api.EnrollRequest{Token: token, Name: name, CSR: csr})
	req, err := http.NewRequestWithContext(ctx, "POST", "https://"+server+"/api/v1/enroll", strings.NewReader(string(body)))
	if err != nil {
		return cfg, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return cfg, api.NoAnswer("https://"+server, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		var e api.Error
		json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
		return cfg, fmt.Errorf("the server refused: %s", cmpOr(e.Message, resp.Status))
	}
	var ok api.EnrollResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ok); err != nil {
		return cfg, err
	}
	cfg = Config{Server: server, NodeID: ok.NodeID}
	data, _ := json.MarshalIndent(cfg, "", "  ")
	if _, err := LoadOffer(dir); errors.Is(err, os.ErrNotExist) {
		if err := (Offer{}).Save(dir); err != nil {
			return cfg, err
		}
	}
	// The config goes last: its presence means joining is complete.
	return cfg, errors.Join(
		pki.WriteFile(caPath(dir), []byte(ok.CA)),
		pki.SavePair(certPath(dir), ok.Cert, key),
		pki.WriteFile(configPath(dir), data))
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Agent keeps a tunnel to the server open and answers it.
type Agent struct {
	dir     string
	cfg     Config
	roots   *x509.CertPool
	rt      Runtime
	gpus    *gpuWatch
	runs    *Manager
	version string
	log     *slog.Logger

	served atomic.Bool // The server has used the current connection.

	mu       sync.Mutex
	pending  *ecdsa.PrivateKey // The key for a certificate being renewed.
	machine  api.NodeInfo      // As last read from the runtime.
	disk     api.Bytes         // What runs and workspaces could use, or 0 if that is not known.
	sized    bool              // Whether that takes into account what workspaces hold.
	shares   []string          // Those that are there, of the ones on offer.
	offer    Offer
	offerErr error

	looking map[string]chan bool // Used only by findShares.
	ownIDs  bool
}

// Open loads the identity in dir and picks up any runs already on this node.
// It waits for the container runtime, which may still be starting. Smi answers
// as NvidiaSMI does.
func Open(ctx context.Context, dir string, rt Runtime, smi func(context.Context, ...string) ([]byte, error), version string, log *slog.Logger) (*Agent, error) {
	a := &Agent{dir: dir, rt: rt, gpus: &gpuWatch{query: smi, grace: 30 * time.Second}, version: version, log: log, roots: x509.NewCertPool(), looking: map[string]chan bool{}}
	data, err := os.ReadFile(configPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("this machine has not joined a server yet; run: cfab agent join <server> --token <token>")
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &a.cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", configPath(dir), err)
	}
	ca, err := os.ReadFile(caPath(dir))
	if err != nil {
		return nil, err
	}
	if !a.roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("%s holds no certificate", caPath(dir))
	}
	waking, cancel := context.WithTimeout(ctx, 20*time.Second)
	a.gpus.read(waking, 0) // The first answer can take a while, if the GPUs are asleep.
	cancel()
	for {
		a.policy()
		if err = a.readMachine(ctx); err == nil {
			a.runs, err = NewManager(ctx, rt, filepath.Join(dir, "runs"), a.cfg.NodeID, a.gpus, a.policy, a.sharePath, log)
		}
		if err == nil || container.Refused(err) || !strings.HasPrefix(err.Error(), "container runtime") {
			return a, err
		}
		log.Warn("waiting for the container runtime", "error", err)
		select {
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// readMachine asks the runtime what this machine has.
func (a *Agent) readMachine(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info, err := a.rt.Info(ctx)
	free, known := a.freeDisk(info.DockerRootDir)
	var shares []string
	if a.ownIDs = info.OwnIDs(); a.ownIDs {
		shares = a.findShares()
	}
	var gpus []api.GPU
	var noGPUs string
	if err == nil {
		gpus, noGPUs = a.gpus.inventory(ctx, info)
	}
	idle, kept, sure := true, api.Bytes(0), false
	if a.runs != nil {
		idle = a.runs.idle()
		kept, sure = a.runs.diskKept()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		a.machine.Problem = "its container runtime is not answering"
		return err
	}
	arch := info.Architecture
	switch arch { // Docker and Podman name these differently.
	case "x86_64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	}
	a.machine = api.NodeInfo{CPUs: info.NCPU, Memory: api.Bytes(info.MemTotal), OS: info.OSType, Arch: arch,
		Runtime: strings.TrimSpace(info.OperatingSystem + " / " + info.ServerVersion), Agent: a.version, Level: api.AgentLevel,
		GPUs: gpus, NoGPUs: noGPUs}
	if info.OSType != "" && info.OSType != System { // Then containers run in a virtual machine, and these are its CPUs and memory.
		a.machine.HostOS = System
	}
	if _, err := Helper(); err != nil {
		a.machine.NoApps = err.Error()
	}
	a.shares = shares
	if known {
		if free < 1<<30 {
			a.machine.Problem = "its disk is nearly full"
		}
		// What runs have written is no longer free, but it is already counted
		// as theirs. So look only while there are none. Workspaces count too,
		// so what they hold is part of what there is.
		if a.disk == 0 || sure && (idle || !a.sized) {
			a.disk, a.sized = (max(1<<30, free/5*4)+kept)>>30<<30, sure
		}
	}
	return nil
}

// freeDisk looks where the runtime keeps its containers. That place may be out
// of sight, for example if the agent runs in a container itself.
func (a *Agent) freeDisk(root string) (free api.Bytes, known bool) {
	if root == "" {
		return 0, false
	}
	n, err := disk.Free(root)
	if err != nil {
		n, err = disk.Free(a.dir)
	}
	return api.Bytes(n), err == nil
}

// findShares checks which shares on offer exist. Looking at a network
// filesystem whose server is gone can block for hours, so it waits only a
// moment and never looks at the same place twice at once.
func (a *Agent) findShares() []string {
	a.mu.Lock()
	want := maps.Clone(a.offer.Shares)
	a.mu.Unlock()
	var found []string
	for _, name := range slices.Sorted(maps.Keys(want)) {
		root := shareRoot(want[name])
		look := a.looking[root]
		if look == nil {
			look = make(chan bool, 1)
			a.looking[root] = look
			go func() {
				st, err := os.Stat(root)
				look <- err == nil && st.IsDir()
			}()
		}
		select {
		case ok := <-look:
			delete(a.looking, root)
			if ok {
				found = append(found, name)
			}
		case <-time.After(500 * time.Millisecond):
		}
	}
	return found
}

func (a *Agent) sharePath(name, user string) (string, error) {
	offer, err := LoadOffer(a.dir)
	if err != nil {
		return "", err
	}
	path, err := offer.sharePath(name, user)
	if err != nil {
		return "", err
	}
	return path, checkPath(offer.widest(path), path)
}

// checkPath makes sure that no user can lead a share elsewhere, by putting a
// link in place of a directory on the way to it. The container runtime works as
// root and follows links, so that would open what the owner does not offer.
// It looks at everything below root.
func checkPath(root, path string) error {
	rest, err := filepath.Rel(root, path)
	if err != nil || rest == "." {
		return err
	}
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		next := filepath.Join(root, part)
		at, err := filepath.EvalSymlinks(next)
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("the machine has no %s", next)
		} else if err != nil {
			return err
		}
		for _, p := range []string{next, at} { // The link, if it is one, and where it leads.
			dir, err := os.Stat(filepath.Dir(p))
			if err != nil {
				return err
			}
			entry, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if !fixed(dir, entry) {
				return fmt.Errorf("%s must belong to root, and others must not be able to write there, or they could lead this share elsewhere", filepath.Dir(p))
			}
		}
		root = at
	}
	return nil
}

// policy is what the owner offers at this moment. It reads the file each time,
// so that a pause takes effect at once.
func (a *Agent) policy() (api.NodeInfo, error) {
	offer, err := LoadOffer(a.dir)
	a.mu.Lock()
	if a.offerErr = err; err == nil {
		a.offer = offer
	}
	a.mu.Unlock()
	if err != nil {
		return api.NodeInfo{}, errors.New("the machine's offer file cannot be read")
	}
	return a.describe(), nil
}

// describe is what the server is told about this machine.
func (a *Agent) describe() api.NodeInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := a.machine
	n.Offer = a.offer.on(n, a.disk, a.shares)
	n.GPUs = a.offer.offered(n.GPUs)
	if a.offerErr != nil && n.Problem == "" {
		n.Problem = "its offer file cannot be read"
	}
	return n
}

// tend watches the machine and its owner's offer, connected or not.
func (a *Agent) tend(ctx context.Context) {
	last := ""
	if a.mu.Lock(); len(a.offer.Shares) > 0 && !a.ownIDs {
		a.log.Warn("shared storage is not offered, because this container runtime changes user IDs; it needs one that runs as root")
	}
	a.mu.Unlock()
	for beat := 0; ; beat++ {
		if beat%5 == 0 {
			if err := a.readMachine(ctx); err != nil && ctx.Err() == nil {
				a.log.Warn("cannot read machine details", "error", err)
			}
		}
		a.policy()
		a.mu.Lock()
		offerErr, stop := a.offerErr, a.offer.At(time.Now()).Stop
		a.mu.Unlock()
		if offerErr == nil && stop != "" {
			if err := a.runs.EvictAll(stop); err != nil {
				a.log.Error("stopping work for the owner", "error", err)
			}
		}
		if now, _ := json.Marshal(a.describe()); string(now) != last {
			if last = string(now); offerErr != nil {
				a.log.Error("taking no new work", "error", offerErr)
			}
			a.runs.Announce()
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
	}
}

// Run stays connected until ctx ends. Containers keep running afterwards.
func (a *Agent) Run(ctx context.Context) {
	var tending sync.WaitGroup
	tending.Go(func() { a.tend(ctx) })
	defer tending.Wait()
	const first, longest = time.Second, 30 * time.Second
	for wait := first; ctx.Err() == nil; wait = min(wait*2, longest) {
		a.served.Store(false)
		err := a.connect(ctx)
		if ctx.Err() != nil {
			break
		}
		if a.served.Load() { // Not merely accepted: a removed node is hung up on.
			wait = first
		}
		pause := wait/2 + rand.N(wait) // Spread out agents after a server restart.
		a.log.Warn("not connected", "server", a.cfg.Server, "error", err, "retry_in", pause.Round(time.Millisecond))
		select {
		case <-time.After(pause):
		case <-ctx.Done():
		}
	}
	a.runs.Wait()
}

func (a *Agent) connect(ctx context.Context) error {
	cert, err := pki.LoadPair(certPath(a.dir))
	if err != nil {
		return err
	}
	if time.Now().After(cert.Leaf.NotAfter) {
		return errors.New("this node's certificate has expired; remove the node and join again")
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 15 * time.Second}, Config: &tls.Config{
		ServerName: pki.ServerName, RootCAs: a.roots, Certificates: []tls.Certificate{cert},
		NextProtos: []string{tunnel.Proto}, MinVersion: tls.VersionTLS13,
	}}
	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := d.DialContext(dialCtx, "tcp", a.cfg.Server)
	if err != nil {
		return err
	}
	a.log.Info("connected", "server", a.cfg.Server, "node", a.cfg.NodeID)
	tunnel.Serve(ctx, c, a.handler())
	return errors.New("connection closed")
}

// handler answers the server. Only the server can reach it, over the tunnel.
func (a *Agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/watch", a.watch)
	mux.HandleFunc("PUT /v1/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		var spec api.Assignment
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&spec); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reply(w, a.runs.Ensure(r.PathValue("id"), spec))
	})
	mux.HandleFunc("POST /v1/runs/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.runs.Stop(r.PathValue("id")))
	})
	mux.HandleFunc("DELETE /v1/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.runs.Forget(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /v1/runs/{id}/connect", func(w http.ResponseWriter, r *http.Request) {
		c, err := a.runs.Dial(r.Context(), r.PathValue("id"))
		if err != nil {
			reply(w, err)
			return
		}
		tunnel.Join(w, r, c)
	})
	mux.HandleFunc("DELETE /v1/volumes/{name}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.runs.RemoveVolume(r.Context(), r.PathValue("name")))
	})
	mux.HandleFunc("PUT /v1/runs/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.runs.Fill(r.Context(), r.PathValue("id"), r.Body))
	})
	mux.HandleFunc("PUT /v1/runs/{id}/login", func(w http.ResponseWriter, r *http.Request) {
		var l api.Login
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&l); err != nil {
			http.Error(w, "cannot read the login", http.StatusBadRequest)
			return
		}
		reply(w, a.runs.GiveLogin(r.PathValue("id"), l))
	})
	mux.HandleFunc("GET /v1/runs/{id}/logs", a.logs)
	mux.HandleFunc("GET /v1/runs/{id}/outputs", func(w http.ResponseWriter, r *http.Request) {
		src, err := a.runs.Outputs(r.Context(), r.PathValue("id"))
		if err != nil {
			reply(w, err)
			return
		}
		defer src.Close()
		if _, err := io.Copy(w, src); err != nil {
			panic(http.ErrAbortHandler) // Break the stream, so it is not taken for complete.
		}
	})
	mux.HandleFunc("POST /v1/csr", func(w http.ResponseWriter, r *http.Request) {
		key, csr, err := pki.NewRequest()
		if err != nil {
			reply(w, err)
			return
		}
		a.mu.Lock()
		a.pending = key
		a.mu.Unlock()
		io.WriteString(w, csr)
	})
	mux.HandleFunc("PUT /v1/cert", func(w http.ResponseWriter, r *http.Request) {
		cert, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		a.mu.Lock()
		defer a.mu.Unlock()
		if err == nil && a.pending == nil {
			err = errors.New("no certificate was requested")
		}
		if err == nil {
			err = pki.SavePair(certPath(a.dir), string(cert), a.pending)
		}
		if err == nil {
			a.pending = nil
			a.log.Info("certificate renewed")
		}
		reply(w, err)
	})
	return mux
}

func reply(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errUnknown), errors.Is(err, errNoOutputs), errors.Is(err, errNoApp):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.As(err, new(*decline)):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, errBusy):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.As(err, new(*tunnel.Refused)):
		http.Error(w, err.Error(), http.StatusBadGateway)
	case errors.As(err, new(*api.FieldError)):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// watchInterval also tells the server the agent itself is healthy, not only
// its connection.
const watchInterval = 5 * time.Second

func (a *Agent) watch(w http.ResponseWriter, r *http.Request) {
	a.served.Store(true)
	enc, rc := json.NewEncoder(w), http.NewResponseController(w)
	for {
		runs, volumes, changed := a.runs.Snapshot()
		if enc.Encode(api.Snapshot{Node: a.describe(), Runs: runs, Volumes: volumes}) != nil || rc.Flush() != nil {
			return
		}
		select {
		case <-changed:
		case <-time.After(watchInterval):
		case <-r.Context().Done():
			return
		}
	}
}

func (a *Agent) logs(w http.ResponseWriter, r *http.Request) {
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 {
		http.Error(w, "bad offset", http.StatusBadRequest)
		return
	}
	out := &flushWriter{w: w, rc: http.NewResponseController(w)}
	err = a.runs.Logs(r.Context(), r.PathValue("id"), offset, out)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case out.wrote:
		// Break the stream, so the server knows there is more to come.
		panic(http.ErrAbortHandler)
	default:
		reply(w, err)
	}
}

type flushWriter struct {
	w     io.Writer
	rc    *http.ResponseController
	wrote bool
}

func (f *flushWriter) Write(p []byte) (int, error) {
	f.wrote = true
	n, err := f.w.Write(p)
	if err == nil {
		err = f.rc.Flush()
	}
	return n, err
}
