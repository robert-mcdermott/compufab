// Package tunnel carries requests from the server to an agent over the one
// connection the agent opened.
//
// The agent dials the server and both agree on Proto during the TLS
// handshake. The HTTP/2 roles then swap: the server acts as the HTTP/2 client
// and the agent as the HTTP/2 server. The agent therefore needs no open port.
package tunnel

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

// Proto is the TLS application protocol that selects the tunnel.
const Proto = "cfab-tunnel/1"

// A silent peer is noticed within pingAfter+pingWait.
const (
	pingAfter = 10 * time.Second
	pingWait  = 10 * time.Second
)

func protocols() *http.Protocols {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true) // TLS is already in place beneath this layer.
	return p
}

// watched reports when a connection closes. It also hides *tls.Conn, which
// net/http would otherwise treat specially.
type watched struct {
	net.Conn
	once sync.Once
	done chan struct{}
}

func (w *watched) Close() error {
	w.once.Do(func() { close(w.done) })
	return w.Conn.Close()
}

// Peer is the server's side of a tunnel.
type Peer struct {
	conn   *watched
	client http.Client
}

func NewPeer(c net.Conn) *Peer {
	w := &watched{Conn: c, done: make(chan struct{})}
	first := make(chan net.Conn, 1)
	first <- w
	return &Peer{conn: w, client: http.Client{Transport: &http.Transport{
		Protocols: protocols(),
		HTTP2: &http.HTTP2Config{SendPingTimeout: pingAfter, PingTimeout: pingWait,
			StrictMaxConcurrentRequests: true},
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			select {
			case c := <-first:
				return c, nil
			default:
				w.Close() // Only the agent can open a new connection.
				return nil, errors.New("the node is not connected")
			}
		},
	}}}
}

// Do sends a request to the agent. Only the path and query of the URL matter.
func (p *Peer) Do(r *http.Request) (*http.Response, error) { return p.client.Do(r) }

func (p *Peer) Done() <-chan struct{} { return p.conn.done }
func (p *Peer) Close()                { p.conn.Close() }

// Serve is the agent's side. It answers requests until the connection closes
// or ctx ends.
func Serve(ctx context.Context, c net.Conn, h http.Handler) {
	w := &watched{Conn: c, done: make(chan struct{})}
	srv := &http.Server{
		Handler: h, Protocols: protocols(), BaseContext: func(net.Listener) context.Context { return ctx },
		// The connection's buffer is much larger than one stream's, so that
		// an upload nobody reads does not hold up everything else.
		HTTP2: &http.HTTP2Config{MaxConcurrentStreams: 4096, SendPingTimeout: pingAfter, PingTimeout: pingWait,
			MaxReceiveBufferPerStream: 1 << 20, MaxReceiveBufferPerConnection: 256 << 20},
	}
	l := &oneConn{conn: make(chan net.Conn, 1), done: w.done, addr: c.LocalAddr()}
	l.conn <- w
	stop := context.AfterFunc(ctx, func() { w.Close() })
	defer stop()
	srv.Serve(l)
	srv.Close()
}

// oneConn is a listener that yields one connection, then waits for it to end.
type oneConn struct {
	conn chan net.Conn
	done chan struct{}
	addr net.Addr
}

func (l *oneConn) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	default:
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *oneConn) Close() error   { return nil }
func (l *oneConn) Addr() net.Addr { return l.addr }
