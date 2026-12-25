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
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"compufab/internal/api"
	"compufab/internal/container"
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
		return cfg, err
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
	runs    *Manager
	version string
	log     *slog.Logger

	served atomic.Bool // The server has used the current connection.

	mu      sync.Mutex
	pending *ecdsa.PrivateKey // The key for a certificate being renewed.
}

// Open loads the identity in dir and picks up any runs already on this node.
// It waits for the container runtime, which may still be starting.
func Open(ctx context.Context, dir string, rt Runtime, version string, log *slog.Logger) (*Agent, error) {
	a := &Agent{dir: dir, rt: rt, version: version, log: log, roots: x509.NewCertPool()}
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
	for {
		a.runs, err = NewManager(ctx, rt, filepath.Join(dir, "runs"), a.cfg.NodeID, log)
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

// Run stays connected until ctx ends. Containers keep running afterwards.
func (a *Agent) Run(ctx context.Context) {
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
		var spec api.RunSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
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
	mux.HandleFunc("GET /v1/runs/{id}/logs", a.logs)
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
	case errors.Is(err, errUnknown):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, errBusy):
		http.Error(w, err.Error(), http.StatusConflict)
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
	var node api.NodeInfo
	for {
		ctx, cancel := context.WithTimeout(r.Context(), watchInterval)
		info, err := a.rt.Info(ctx)
		cancel()
		if err == nil {
			node = api.NodeInfo{CPUs: info.NCPU, Memory: api.Bytes(info.MemTotal), OS: info.OSType,
				Arch: info.Architecture, Runtime: strings.TrimSpace(info.OperatingSystem + " / " + info.ServerVersion), Agent: a.version}
		} else {
			a.log.Warn("cannot read machine details", "error", err)
		}
		// Resend early on any change, without asking the runtime again.
		tick := time.After(watchInterval)
		for waiting := true; waiting; {
			runs, changed := a.runs.Snapshot()
			if enc.Encode(api.Snapshot{Node: node, Runs: runs}) != nil || rc.Flush() != nil {
				return
			}
			select {
			case <-changed:
			case <-tick:
				waiting = false
			case <-r.Context().Done():
				return
			}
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
