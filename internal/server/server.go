// Package server is the control plane: it stores what should run, picks a
// node for it, and keeps the nodes in line through their tunnels.
package server

import (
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
	"time"

	"compufab/internal/api"
	"compufab/internal/pki"
	"compufab/internal/tunnel"
)

// Init creates a new server in dir and returns the first administrator's
// token and the server's fingerprint.
func Init(dir string) (token, fingerprint string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	if left, err := os.ReadDir(dir); err != nil {
		return "", "", err
	} else if len(left) > 0 {
		return "", "", fmt.Errorf("%s is not empty", dir)
	}
	store, err := openStore(dir)
	if err != nil {
		return "", "", err
	}
	defer store.db.Close()
	if err := store.setup(); err != nil {
		return "", "", err
	}
	if token, err = store.newToken("admin", "first login"); err != nil {
		return "", "", err
	}
	ca, err := pki.CreateCA(dir)
	if err != nil {
		return "", "", err
	}
	return token, ca.Fingerprint(), nil
}

// AdminToken makes another administrator token, for when the first is lost.
func AdminToken(dir string) (token, fingerprint string, err error) {
	s, err := Open(dir, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		return "", "", err
	}
	defer s.store.db.Close()
	token, err = s.store.newToken("admin", "created on the server")
	return token, s.ca.Fingerprint(), err
}

type Server struct {
	dir   string
	hosts []string
	store *Store
	ca    *pki.CA
	log   *slog.Logger

	ctx  context.Context // Ends when the server shuts down.
	stop context.CancelFunc

	certMu sync.Mutex
	cert   *tls.Certificate

	renewBelow time.Duration

	mu       sync.Mutex
	sessions map[string]*session // By node ID.
	placing  sync.Mutex
}

// Open loads the server in dir. Hosts are extra names for its certificate.
func Open(dir string, hosts []string, log *slog.Logger) (*Server, error) {
	ca, err := pki.LoadCA(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no CompuFab server in %s; create one with: cfab server init --data %s", dir, dir)
	} else if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o700); err != nil {
		return nil, err
	}
	store, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	s := &Server{dir: dir, hosts: hosts, store: store, ca: ca, log: log, renewBelow: pki.NodeRenewBelow, sessions: map[string]*session{}}
	s.ctx, s.stop = context.WithCancel(context.Background())
	return s, nil
}

// Serve accepts browsers, clients and agents on one listener until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	defer s.store.db.Close()
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetHTTP2(true)
	srv := &http.Server{
		Handler: s.routes(), Protocols: p,
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		TLSConfig:    &tls.Config{MinVersion: tls.VersionTLS12, GetConfigForClient: s.tlsFor},
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){tunnel.Proto: s.acceptNode},
		ErrorLog:     slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ServeTLS(l, "", "") }()
	s.log.Info("server ready", "address", l.Addr().String())
	s.place()
	var err error
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	s.stop()
	grace, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if srv.Shutdown(grace) != nil {
		srv.Close()
	}
	for _, x := range s.connected() {
		<-x.ended
	}
	return err
}

// tlsFor demands a node certificate from anyone asking for the tunnel, and
// none from anyone else.
func (s *Server) tlsFor(h *tls.ClientHelloInfo) (*tls.Config, error) {
	cert, err := s.serverCert()
	if err != nil {
		return nil, err
	}
	c := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*cert}, NextProtos: []string{"h2", "http/1.1"}}
	if slices.Contains(h.SupportedProtos, tunnel.Proto) {
		c.MinVersion, c.NextProtos = tls.VersionTLS13, []string{tunnel.Proto}
		c.ClientAuth, c.ClientCAs, c.SessionTicketsDisabled = tls.RequireAndVerifyClientCert, s.ca.Pool(), true
	}
	return c, nil
}

func (s *Server) serverCert() (*tls.Certificate, error) {
	s.certMu.Lock()
	defer s.certMu.Unlock()
	if s.cert == nil || time.Until(s.cert.Leaf.NotAfter) < 30*24*time.Hour {
		c, err := s.ca.ServerCert(s.hosts)
		if err != nil {
			return nil, err
		}
		s.cert = c
	}
	return s.cert, nil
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
	x.serve()
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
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
func (s *Server) online(nodeID string) bool {
	x := s.session(nodeID)
	return x != nil && x.info() != nil
}

// place gives queued runs to nodes, oldest first. A run that fits nowhere
// right now makes later ones wait too, so that large runs are not starved. A
// run too large for every connected node is passed over.
func (s *Server) place() {
	s.placing.Lock()
	defer s.placing.Unlock()
	if err := s.tryPlace(); err != nil && s.ctx.Err() == nil {
		s.log.Error("placing runs", "error", err)
	}
}

func (s *Server) tryPlace() error {
	queue, err := s.store.runs(`WHERE r.state = 'queued' ORDER BY r.seq`)
	if err != nil || len(queue) == 0 {
		return err
	}
	busy, err := s.store.runs(`WHERE r.` + active + ` AND r.node_id IS NOT NULL`)
	if err != nil {
		return err
	}
	type room struct {
		x         *session
		cpus, mem int64
		info      api.NodeInfo
	}
	var rooms []*room
	for _, x := range s.connected() {
		if info := x.info(); info != nil {
			r := &room{x, int64(info.CPUs) * 1000, int64(info.Memory), *info}
			for _, b := range busy {
				if b.nodeID == x.nodeID {
					r.cpus -= b.Spec.MilliCPUs()
					r.mem -= int64(b.Spec.Memory)
				}
			}
			rooms = append(rooms, r)
		}
	}
	slices.SortFunc(rooms, func(a, b *room) int { return int(a.cpus - b.cpus) }) // Fullest first.
	blocked := false
	for _, q := range queue {
		cpus, mem := q.Spec.MilliCPUs(), int64(q.Spec.Memory)
		needs := fmt.Sprintf("needs %g CPUs and %s", q.Spec.CPUs, q.Spec.Memory.Human())
		possible, reason := false, ""
		var chosen *room
		for _, r := range rooms {
			possible = possible || cpus <= int64(r.info.CPUs)*1000 && mem <= int64(r.info.Memory)
			if chosen == nil && cpus <= r.cpus && mem <= r.mem {
				chosen = r
			}
		}
		switch {
		case len(rooms) == 0:
			reason = "waiting for a node to connect"
		case !possible:
			reason = "no connected node is large enough: " + needs
		case blocked:
			reason = "waiting behind an earlier run"
		case chosen == nil:
			reason, blocked = "waiting for capacity: "+needs, true
		default:
			if err := s.store.assign(q.ID, chosen.x.nodeID); errors.Is(err, errNotFound) {
				continue // It was cancelled a moment ago.
			} else if err != nil {
				return err
			}
			s.log.Info("assigned", "run", q.ID, "node", chosen.x.nodeID)
			chosen.cpus -= cpus
			chosen.mem -= mem
			chosen.x.nudge()
			continue
		}
		if err := s.store.setReason(q.ID, reason); err != nil {
			return err
		}
	}
	return nil
}
