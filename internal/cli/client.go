package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"compufab/internal/api"
	"compufab/internal/install"
	"compufab/internal/pki"
)

// login is what `cfab login` remembers.
type login struct {
	Server      string `json:"server"`
	Token       string `json:"token"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

func loginPath() (string, error) {
	if p := os.Getenv("CFAB_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := install.ConfigDir()
	return filepath.Join(dir, "cfab", "login.json"), err
}

func (l login) save() error {
	path, err := loginPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return pki.WriteFile(path, data)
}

type client struct {
	login
	hc        *http.Client
	assistant string // The one that runs are started for, or empty.
}

func newClient(l login) (*client, error) {
	l.Server = strings.TrimRight(l.Server, "/")
	if u, err := url.Parse(l.Server); err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("the server address must look like https://fab.example.org:8443, not %q", l.Server)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if l.Fingerprint != "" {
		c, err := pki.PinnedConfig(l.Fingerprint)
		if err != nil {
			return nil, err
		}
		tr.TLSClientConfig = c
	}
	return &client{login: l, hc: &http.Client{Transport: tr}}, nil
}

func savedClient() (*client, error) {
	path, err := loginPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("log in first: cfab login <server> --token <token>")
	} else if err != nil {
		return nil, err
	}
	var l login
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return newClient(l)
}

// address is where to find something. All but the metrics is part of the API.
func (c *client) address(path string) string {
	if path == "/metrics" {
		return path
	}
	return "/api/v1" + path
}

func (c *client) open(ctx context.Context, method, path string, header http.Header, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	return c.request(ctx, method, path, header, body)
}

func (c *client) request(ctx context.Context, method, path string, header http.Header, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Server+c.address(path), body)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, api.NoAnswer(c.Server, err)
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	e := &api.Error{Status: resp.StatusCode}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(e) != nil || e.Message == "" {
		e.Message = "the server answered " + resp.Status
	}
	return nil, e
}

// onlyHere warns that an address the server is known by here is of no use on
// other machines.
func (c *client) onlyHere() string {
	u, err := url.Parse(c.Server)
	if err != nil {
		return ""
	}
	if ip := net.ParseIP(u.Hostname()); u.Hostname() != "localhost" && !ip.IsLoopback() {
		return ""
	}
	return fmt.Sprintf("\n%s always means the machine one is at. Anywhere else, put the server's name or address in its place.\n", u.Hostname())
}

func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := c.open(ctx, method, path, nil, in)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// follow copies a log until it is complete. If the server restarts, it
// reconnects and skips what was already shown.
func (c *client) follow(ctx context.Context, id string, w io.Writer) error {
	var shown int64
	for failures := 0; ; {
		resp, err := c.open(ctx, "GET", "/runs/"+url.PathEscape(id)+"/logs?follow=1", nil, nil)
		if err == nil {
			var n int64
			if _, err = io.CopyN(io.Discard, resp.Body, shown); err == nil {
				n, err = io.Copy(w, resp.Body)
				shown += n
			}
			resp.Body.Close()
			if n > 0 {
				failures = 0
			}
			if err == nil {
				return nil
			}
		}
		var e *api.Error
		if ctx.Err() != nil || errors.As(err, &e) && e.Status < 500 {
			return err
		}
		if failures++; failures > 30 {
			return fmt.Errorf("lost the server: %w", err)
		}
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func decode(resp *http.Response, out any) error {
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}
