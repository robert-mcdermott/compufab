package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// This file carries plain byte streams, such as a browser's connection to an
// app, as single requests through a tunnel.

// Refused is the answer when the other side does not open a stream.
type Refused struct {
	Status  int
	Message string
}

func (e *Refused) Error() string { return e.Message }

// Dial opens a stream by sending a request to path. Ctx limits only the
// opening. The other side answers with Join.
func (p *Peer) Dial(ctx context.Context, path string) (net.Conn, error) {
	life, end := context.WithCancel(context.Background())
	opened := context.AfterFunc(ctx, end)
	out, in := io.Pipe()
	req, err := http.NewRequestWithContext(life, "POST", "http://agent"+path, out)
	if err != nil {
		end()
		return nil, err
	}
	resp, err := p.Do(req)
	if err != nil {
		end()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		end()
		return nil, &Refused{resp.StatusCode, strings.TrimSpace(string(msg))}
	}
	if !opened() { // Ctx ended just now.
		resp.Body.Close()
		return nil, ctx.Err()
	}
	return &stream{r: resp.Body, w: in, end: end, done: make(chan struct{})}, nil
}

type stream struct {
	r    io.ReadCloser
	w    *io.PipeWriter
	end  context.CancelFunc
	once sync.Once
	done chan struct{}
}

func (s *stream) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	select {
	case <-s.done:
		return 0, net.ErrClosed
	default:
		return n, err
	}
}

func (s *stream) Write(p []byte) (int, error) { return s.w.Write(p) }

// Close sends what was already written, but not for longer than a moment.
func (s *stream) Close() error {
	s.once.Do(func() {
		close(s.done)
		s.w.Close()
		time.AfterFunc(time.Second, func() { s.end(); s.r.Close() })
	})
	return nil
}

type address string

func (a address) Network() string { return string(a) }
func (a address) String() string  { return string(a) }

func (s *stream) LocalAddr() net.Addr              { return address("tunnel") }
func (s *stream) RemoteAddr() net.Addr             { return address("tunnel") }
func (s *stream) SetDeadline(time.Time) error      { return nil }
func (s *stream) SetReadDeadline(time.Time) error  { return nil }
func (s *stream) SetWriteDeadline(time.Time) error { return nil }

// Join answers a request from Dial by connecting it to c, until either side
// is done.
func Join(w http.ResponseWriter, r *http.Request, c io.ReadWriteCloser) {
	defer c.Close()
	rc := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	if rc.Flush() != nil {
		return
	}
	go func() {
		io.Copy(c, r.Body)
		c.Close()
	}()
	buf := make([]byte, 32<<10)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil || rc.Flush() != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// Conn makes a connection out of any two-way stream, so that a tunnel can run
// over it.
func Conn(rw io.ReadWriteCloser) net.Conn { return &plain{rw} }

type plain struct{ io.ReadWriteCloser }

func (*plain) LocalAddr() net.Addr              { return address("stream") }
func (*plain) RemoteAddr() net.Addr             { return address("stream") }
func (*plain) SetDeadline(time.Time) error      { return nil }
func (*plain) SetReadDeadline(time.Time) error  { return nil }
func (*plain) SetWriteDeadline(time.Time) error { return nil }

// Relay runs inside an app's container and connects streams to the app. The
// app can then listen on the container's loopback address only, where neither
// the worker's other users nor other containers can reach it. It returns when
// rw closes.
func Relay(ctx context.Context, rw io.ReadWriteCloser, port int) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /connect", func(w http.ResponseWriter, r *http.Request) {
		var d net.Dialer
		var errs []error
		for _, host := range []string{"127.0.0.1", "::1"} {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, fmt.Sprint(port)))
			cancel()
			if err == nil {
				Join(w, r, c)
				return
			}
			errs = append(errs, err)
		}
		http.Error(w, errors.Join(errs...).Error(), http.StatusBadGateway)
	})
	Serve(ctx, Conn(rw), mux)
}
