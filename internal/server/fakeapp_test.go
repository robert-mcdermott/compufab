package server

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"time"
)

// serve runs a small web app for a container. It keeps files where its volume
// is, as an app with a workspace does.
func (f *fakeRuntime) serve(c *fakeContainer, key string) (stop func()) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		if key == "" {
			return
		}
		select {
		case <-f.gate(key):
		default:
			http.Error(w, "still starting", http.StatusServiceUnavailable)
		}
	})
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "home") })
	echo := func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"host": r.Host, "header": r.Header, "query": r.URL.RawQuery, "path": r.URL.EscapedPath()})
	}
	mux.HandleFunc("/echo", echo)
	mux.HandleFunc("/echo/{rest}", echo)
	mux.HandleFunc("/cookies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "color=blue; Domain=example.org; Path=/; HttpOnly")
		w.Header().Add("Set-Cookie", "__Host-Http-cfab=stolen; Path=/; Secure")
		w.Header().Add("Set-Cookie", "__Host-cfab=stolen; Path=/; Secure")
		w.Header().Add("Set-Cookie", "=__Host-Http-cfab=stolen; Path=/; Secure")
		w.Header().Set("Strict-Transport-Security", "max-age=1000")
		w.Header().Set("Clear-Site-Data", `"cookies"`)
		w.Header().Set("Content-Security-Policy", "img-src 'self'")
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.Host+"/echo?x=1", http.StatusFound)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "first\n")
		http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("/files/{name}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		files := map[string]string{}
		for _, m := range c.cfg.Mounts {
			if m.Type == "volume" {
				files = f.volumes[m.Source]
			}
		}
		if r.Method == "PUT" {
			b, _ := io.ReadAll(r.Body)
			files[r.PathValue("name")] = string(b)
			return
		}
		data, ok := files[r.PathValue("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, data)
	})
	mux.HandleFunc("/socket", echoSocket)
	if f.scene != nil {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {}) // It is ready.
	}
	srv := httptest.NewUnstartedServer(mux)
	srv.Listener.Close()
	srv.Listener = c.listener
	srv.Start()
	return func() { srv.CloseClientConnections(); srv.Close() }
}

// echoSocket is a WebSocket that sends every short message back.
func echoSocket(w http.ResponseWriter, r *http.Request) {
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	w.Header().Set("Upgrade", "websocket")
	w.Header().Set("Connection", "Upgrade")
	w.Header().Set("Sec-WebSocket-Accept", base64.StdEncoding.EncodeToString(sum[:]))
	w.WriteHeader(http.StatusSwitchingProtocols)
	c, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer c.Close()
	c.SetDeadline(time.Time{})
	for {
		op, msg, err := readFrame(rw.Reader)
		if err != nil {
			return
		}
		if op == 9 {
			op = 10
		}
		if _, err := c.Write(append([]byte{0x80 | op, byte(len(msg))}, msg...)); err != nil {
			return
		}
	}
}

// frame makes a WebSocket message as a browser sends it.
func frame(op byte, msg string) []byte {
	mask := [4]byte{1, 2, 3, 4}
	b := append([]byte{0x80 | op, 0x80 | byte(len(msg))}, mask[:]...)
	for i := range len(msg) {
		b = append(b, msg[i]^mask[i%4])
	}
	return b
}

func readFrame(r *bufio.Reader) (op byte, msg []byte, err error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	var mask [4]byte
	if h[1]&0x80 != 0 {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	msg = make([]byte, h[1]&0x7f)
	_, err = io.ReadFull(r, msg)
	for i := range msg {
		msg[i] ^= mask[i%4]
	}
	return h[0] & 0x0f, msg, err
}
