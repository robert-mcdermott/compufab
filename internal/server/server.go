// Package server is the control plane: it stores what should run, picks a
// node for it, and keeps the nodes in line through their tunnels.
package server

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"compufab/internal/api"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

// Init creates a new server in dir and returns the first administrator's
// token and the server's fingerprint.
func Init(dir string) (token, fingerprint string, err error) {
	if err := makeEmptyDir(dir); err != nil {
		return "", "", err
	}
	store, err := openStore(dir)
	if err != nil {
		return "", "", err
	}
	defer store.db.Close()
	if err := store.setup(); err != nil {
		return "", "", err
	}
	t, err := store.newToken(actor{name: "admin"}, "first login")
	if err != nil {
		return "", "", err
	}
	ca, err := pki.CreateCA(dir)
	if err != nil {
		return "", "", err
	}
	return t.Token, ca.Fingerprint(), nil
}

// AdminToken makes another administrator token, for when the first is lost.
func AdminToken(dir string) (token, fingerprint string, err error) {
	s, err := Open(dir, Options{Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		return "", "", err
	}
	defer s.store.db.Close()
	t, err := s.store.newToken(actor{name: "admin"}, "created on the server")
	return t.Token, s.ca.Fingerprint(), err
}

// Options are the settings of a server. Zero values mean the defaults.
type Options struct {
	Version string
	Hosts   []string // Extra names for the built-in certificate.
	// Cert and Key are files with a certificate for browsers. Agents and
	// pinned clients always use the built-in one.
	Cert, Key  string
	LostAfter  time.Duration // How long a node may be away before its rerunnable work moves.
	MaxOutputs int64         // Bytes kept per run.
	MaxUpload  int64         // Bytes that can be sent with one.
	// Every app is served at one of AppListeners, or if AppDomain is set, at a
	// host name of its own below that. With neither, apps cannot be opened.
	AppListeners []net.Listener
	AppDomain    string
	SignIn       *SignInProvider // Another way to sign in besides local accounts, or nil.
	Log          *slog.Logger
}

type Server struct {
	Options
	dir   string
	store *Store
	ca    *pki.CA
	log   *slog.Logger

	ctx  context.Context // Ends when the server shuts down.
	stop context.CancelFunc

	certMu    sync.Mutex
	cert      *tls.Certificate // Built in.
	ownCert   *tls.Certificate // From Options.Cert, if set.
	ownLoaded time.Time

	renewBelow time.Duration
	lostAfter  time.Duration
	began      time.Time
	listening  net.Addr // Set once, by Serve.

	mu       sync.Mutex
	sessions map[string]*session  // By node ID.
	gone     map[string]time.Time // When each node that was here left.

	tally    *tally
	placing  sync.Mutex
	board    atomic.Pointer[board]
	signIns  throttle
	provider *provider // Or nil.
	gate     *gateway
	used     activity

	keep    atomic.Pointer[api.Keep]
	keeping sync.Mutex    // Held while the rules change or are applied.
	tidy    chan struct{} // Looks for old files at once.

	logins   atomic.Pointer[[]api.ImageLogin]
	learning sync.Mutex // Held while logins is replaced.

	tending    sync.Mutex    // Held while looking after the apps of teams.
	againAfter time.Duration // How long one that ended waits the first time.
}

// filesOfRuns are the directories with what belongs to runs.
var filesOfRuns = []string{"logs", "outputs", "uploads"}

func loadCA(dir string) (*pki.CA, error) {
	ca, err := pki.LoadCA(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no CompuFab server in %s; create one with: cfab server init --data %s", dir, dir)
	}
	return ca, err
}

// Open loads the server in dir.
func Open(dir string, o Options) (*Server, error) {
	ca, err := loadCA(dir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, "cfab.db")); err != nil { // Or an empty one would be made.
		return nil, fmt.Errorf("the server's database is gone: %w", err)
	}
	for _, kind := range filesOfRuns {
		if err := os.MkdirAll(filepath.Join(dir, kind), 0o700); err != nil {
			return nil, err
		}
	}
	store, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	s := &Server{Options: o, dir: dir, store: store, ca: ca, log: o.Log, renewBelow: pki.NodeRenewBelow,
		lostAfter: cmp.Or(o.LostAfter, 5*time.Minute), began: time.Now(), againAfter: againAfter,
		sessions: map[string]*session{}, gone: map[string]time.Time{}, tally: newTally(), tidy: make(chan struct{}, 1)}
	s.MaxOutputs, s.MaxUpload = cmp.Or(s.MaxOutputs, 10<<30), cmp.Or(s.MaxUpload, 1<<30)
	s.signIns = throttle{fails: map[string][]time.Time{}, waiting: map[string]int{}, busy: make(chan struct{}, 2)}
	s.used.last = map[string]time.Time{}
	if o.SignIn != nil {
		if s.provider, err = newProvider(*o.SignIn); err != nil {
			store.db.Close()
			return nil, err
		}
		store.issuer = o.SignIn.Issuer
	}
	s.gate = newGateway(s)
	if s.gate.domain != "" {
		s.Hosts = append(slices.Clone(s.Hosts), "*."+s.gate.domain)
	}
	keep, err := store.keep()
	if err := errors.Join(err, store.addBuiltIn(builtIn)); err != nil {
		store.db.Close()
		return nil, err
	}
	s.keep.Store(&keep)
	if err := s.refreshLogins(); err != nil {
		store.db.Close()
		return nil, err
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	if o.Cert != "" {
		if _, err := s.browserCert(); err != nil {
			store.db.Close()
			return nil, err
		}
	}
	return s, nil
}

// Serve accepts browsers, clients and agents on one listener, and browsers
// that use apps on the listeners for those, until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	unlock, err := lockDir(s.dir)
	if err != nil {
		s.store.db.Close()
		return err
	}
	defer unlock()
	defer s.store.db.Close()
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetHTTP2(true)
	newServer := func(h http.Handler) *http.Server {
		return &http.Server{
			Handler: h, Protocols: p,
			ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
			TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetConfigForClient: s.tlsFor},
			ErrorLog:  slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
		}
	}
	if a, ok := l.Addr().(*net.TCPAddr); ok {
		s.gate.portal = a.Port
	}
	routes := s.routes()
	srv, apps := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.gate.label(r.Host); ok {
			s.gate.ServeHTTP(w, r)
			return
		}
		// The pages of apps, which can be at the same host, get nothing from here.
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		routes.ServeHTTP(w, r)
	})), newServer(s.gate)
	srv.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){tunnel.Proto: s.acceptNode}
	s.listening = l.Addr()
	failed := make(chan error, 1+len(s.AppListeners))
	go func() { failed <- srv.ServeTLS(l, "", "") }()
	for _, l := range s.AppListeners {
		go func() { failed <- apps.ServeTLS(l, "", "") }()
	}
	s.log.Info("server ready", "address", l.Addr().String())
	s.place()
	var watching sync.WaitGroup
	watching.Go(s.watchNodes)
	watching.Go(func() { s.checkProvider(s.ctx) })
	watching.Go(s.watchIdle)
	watching.Go(s.watchTeamApps)
	watching.Go(s.watchLoad)
	watching.Go(s.watchOld)
	watching.Go(s.gate.sweep)
	defer watching.Wait()
	notifyReady()
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	s.stop()
	grace, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var ending sync.WaitGroup
	for _, srv := range []*http.Server{srv, apps} {
		ending.Go(func() {
			if srv.Shutdown(grace) != nil {
				srv.Close()
			}
		})
	}
	ending.Wait()
	for _, x := range s.connected() {
		<-x.ended
	}
	return err
}

// notifyReady tells systemd, if that started the server, that it can be used.
func notifyReady() {
	if socket := os.Getenv("NOTIFY_SOCKET"); socket != "" {
		if c, err := net.Dial("unixgram", socket); err == nil {
			defer c.Close()
			c.Write([]byte("READY=1"))
		}
	}
}

// tlsFor demands a node certificate from anyone asking for the tunnel, and
// none from anyone else.
func (s *Server) tlsFor(h *tls.ClientHelloInfo) (*tls.Config, error) {
	get := s.serverCert
	if s.Cert != "" && h.ServerName != pki.ServerName {
		get = s.browserCert
	}
	cert, err := get()
	if err != nil {
		return nil, err
	}
	c := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*cert}, NextProtos: []string{"h2", "http/1.1"}}
	if slices.Contains(h.SupportedProtos, tunnel.Proto) { // The listeners for apps have no use for this, and hang up.
		c.MinVersion, c.NextProtos = tls.VersionTLS13, []string{tunnel.Proto}
		c.ClientAuth, c.ClientCAs, c.SessionTicketsDisabled = tls.RequireAndVerifyClientCert, s.ca.Pool(), true
	}
	return c, nil
}

func (s *Server) serverCert() (*tls.Certificate, error) {
	s.certMu.Lock()
	defer s.certMu.Unlock()
	if s.cert == nil || time.Until(s.cert.Leaf.NotAfter) < 30*24*time.Hour {
		c, err := s.ca.ServerCert(s.Hosts)
		if err != nil {
			return nil, err
		}
		s.cert = c
	}
	return s.cert, nil
}

// browserCert loads the operator's certificate, and again now and then, so
// that a renewed one is picked up without a restart.
func (s *Server) browserCert() (*tls.Certificate, error) {
	s.certMu.Lock()
	defer s.certMu.Unlock()
	if s.ownCert == nil || time.Since(s.ownLoaded) > time.Minute {
		s.ownLoaded = time.Now()
		c, err := tls.LoadX509KeyPair(s.Cert, s.Key)
		switch {
		case err == nil:
			s.ownCert = &c
		case s.ownCert == nil:
			return nil, err
		default:
			s.log.Error("reloading the certificate; keeping the old one", "error", err)
		}
	}
	return s.ownCert, nil
}

func (s *Server) acceptNode(_ *http.Server, c *tls.Conn, _ http.Handler) {
	id := c.ConnectionState().PeerCertificates[0].Subject.CommonName
	if ok, err := s.store.nodeExists(id); err != nil || !ok {
		s.log.Warn("refused a node that was removed or is unknown", "node", id, "error", err)
		return
	}
	x := newSession(s, id, tunnel.NewPeer(c), c.ConnectionState().PeerCertificates[0].NotAfter)
	// One session per node. Let the old one finish first, so that two never
	// write the same log file.
	for {
		s.mu.Lock()
		old := s.sessions[id]
		if old == nil {
			s.sessions[id] = x
			s.mu.Unlock()
			break
		}
		s.mu.Unlock()
		old.peer.Close()
		<-old.ended
	}
	if ok, err := s.store.nodeExists(id); err != nil || !ok { // Removed just now, before it could be hung up on.
		x.peer.Close()
	}
	x.serve()
	s.mu.Lock()
	delete(s.sessions, id)
	if x.reported {
		s.gone[id] = time.Now()
	}
	s.mu.Unlock()
	go s.place() // Refresh the reasons that name this node.
	close(x.ended)
}

func (s *Server) connected() []*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*session
	for _, x := range s.sessions {
		out = append(out, x)
	}
	return out
}

func (s *Server) session(nodeID string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[nodeID]
}

// online reports whether a node is connected and has reported its state.
func (s *Server) online(nodeID string) bool { return s.goneSince(nodeID) == nil }
