package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"compufab/internal/agent"
)

func TestParseDays(t *testing.T) {
	for in, want := range map[string]time.Duration{"3h": 3 * time.Hour, "7d": 168 * time.Hour, "1d12h": 36 * time.Hour, "90m": 90 * time.Minute, "366d": longestLoan} {
		if got, err := parseDays(in); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	for _, in := range []string{"", "d", "7", "-1h", "1d-1h", "-1d", "367d", "99999d", "0h", "1w", "1d2d"} {
		if got, err := parseDays(in); err == nil {
			t.Errorf("%q was read as %s", in, got)
		}
	}
}

// An owner sets hours, lends the machine for longer, and takes it back.
func TestOwnersHours(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	past := fmt.Sprintf("%s-%s", now.Add(-3*time.Hour).Format("15:04"), now.Add(-2*time.Hour).Format("15:04")) // Every day, but not now.
	for _, x := range []struct {
		do     func(*app, []string) error
		args   []string
		says   string // Or what is wrong.
		closed bool
	}{
		{offer, []string{"--at-end", "stop"}, "this machine has none", false},
		{offer, []string{"--hours", past, "--at-end", "never"}, "at_end", false},
		{offer, []string{"--hours", past}, "taking no new work until", true},
		{offer, []string{"--at-end", "stop", "--warn", "20m"}, "will be stopped", true},
		{(*app).agentResume, nil, "these are not its hours", true},
		{(*app).agentResume, []string{"--for", "10m"}, "must be longer than 20m", true},
		{(*app).agentResume, []string{"--for", "1h"}, "taking work until", false},
		{(*app).agentPause, nil, "Paused", true},
		{(*app).agentResume, nil, "these are not its hours", true}, // The hour ended with the pause.
		{offer, []string{"--hours", "always"}, "always", false},
		{(*app).agentResume, []string{"--for", "1h"}, "Taking work again", false},
	} {
		var out strings.Builder
		if err := x.do(&app{out: &out, err: &out}, append([]string{"--state", dir}, x.args...)); err != nil {
			out.WriteString(err.Error())
		}
		if !strings.Contains(out.String(), x.says) {
			t.Errorf("%q: %s", x.args, out.String())
		}
		o, _, err := ownOffer(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := o.At(time.Now()).Closed != ""; got != x.closed {
			t.Errorf("%q: closed: %v, %+v", x.args, got, o)
		}
	}
	if o, err := agent.LoadOffer(dir); err != nil || o.Hours != nil || o.LendUntil != nil || o.AtEnd != agent.Stop {
		t.Errorf("%+v %v", o, err)
	}
}

func offer(a *app, args []string) error { return a.agentOffer(context.Background(), args) }
