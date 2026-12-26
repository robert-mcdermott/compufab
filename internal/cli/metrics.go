package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"

	"compufab/internal/api"
)

func (a *app) metrics(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("metrics", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	resp, err := c.open(ctx, "GET", "/metrics", nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(a.out, resp.Body)
	return err
}

// metricsToken prints what belongs in the configuration of Prometheus.
func (a *app) metricsToken(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("metrics token", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var t api.MetricsToken
	if err := c.call(ctx, "POST", "/metrics/token", nil, &t); err != nil {
		return err
	}
	u, err := url.Parse(c.Server)
	if err != nil {
		return err
	}
	host := u.Host
	if u.Port() == "" {
		host += ":443"
	}
	fmt.Fprint(a.err, "Add this to scrape_configs in prometheus.yml. The token can only read these numbers, and replaces any earlier one.\n\n")
	fmt.Fprintf(a.out, `  - job_name: compufab
    scheme: https
    authorization:
      credentials: %s
    tls_config:
      server_name: %s
      ca: |
        %s
    static_configs:
      - targets: ["%s"]
`, t.Token, t.ServerName, strings.ReplaceAll(strings.TrimSpace(t.CA), "\n", "\n        "), host)
	fmt.Fprint(a.err, c.onlyHere())
	return nil
}
