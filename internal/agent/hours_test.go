package agent

import (
	"os"
	"strings"
	"testing"
	"time"

	"compufab/internal/api"
)

const wall = "Mon 2006-01-02 15:04"

func pacific(t *testing.T) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("this machine has no time zones: ", err)
	}
	return zone
}

func TestBadHours(t *testing.T) {
	for _, s := range []string{"", "always", "mon-fri18:00-08:00x", "mon 25:00-08:00", "24:00-08:00", "8-18", "08:00-08:00", "08:60-09:00", "08:00-24:01",
		"mon,,tue", "mon-", "-mon", "monday", "mon-tue-wed", "mon 08:00", "08:00-09:00 mon"} {
		if _, err := parseHours(s); err == nil {
			t.Errorf("%q was accepted", s)
		}
	}
	for _, s := range []string{"mon", "MON-Fri 18:00-08:00", " 9:00-17:30 ", "sat,sun 00:00-24:00", "fri-mon,wed 23:59-00:00"} {
		if _, err := parseHours(s); err != nil {
			t.Error(err)
		}
	}
	for text, problem := range map[string]string{
		`{"hours":[]}`: "empty list", `{"hours":["mon","x"]}`: `"x"`, `{"at_end":"explode"}`: "at_end", `{"warn":"-1m"}`: "warn", `{"warn":"25h"}`: "warn",
		`{"hours":["12:00-12:10"],"at_end":"stop"}`: "longer than the warning", `{"hours":["12:00-12:10"],"at_end":"stop","warn":"5m"}`: "",
		`{"hours":["12:00-12:10"]}`: "", `{"lend_until":"soon"}`: `"soon"`, `{"hours":["23:55-00:15"],"at_end":"stop"}`: "",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(OfferPath(dir), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOffer(dir); (err == nil) != (problem == "") || err != nil && !strings.Contains(err.Error(), problem) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestHours(t *testing.T) {
	zone := pacific(t)
	work := []string{"mon-fri 18:00-08:00"}
	nights := []string{"18:00-08:00", "sat,sun"}
	for _, x := range []struct {
		hours []string
		at    string
		lent  bool
		end   string // Or the start, if it is not lent out.
	}{
		{work, "Mon 2026-12-28 17:59", false, "Mon 2026-12-28 18:00"},
		{work, "Mon 2026-12-28 18:00", true, "Tue 2026-12-29 08:00"},
		{work, "Tue 2026-12-29 07:59", true, "Tue 2026-12-29 08:00"},
		{work, "Tue 2026-12-29 08:00", false, "Tue 2026-12-29 18:00"},
		{work, "Sat 2027-01-02 07:00", true, "Sat 2027-01-02 08:00"}, // Friday's night.
		{work, "Sat 2027-01-02 09:00", false, "Mon 2027-01-04 18:00"},
		{work, "Mon 2027-01-04 07:00", false, "Mon 2027-01-04 18:00"}, // Sunday has none.
		{nights, "Fri 2027-01-01 19:00", true, "Mon 2027-01-04 08:00"},
		{nights, "Wed 2026-12-30 12:00", false, "Wed 2026-12-30 18:00"},
		{[]string{"fri-mon"}, "Sun 2027-01-03 12:00", true, "Tue 2027-01-05 00:00"},
		{[]string{"mon"}, "Tue 2026-12-29 00:00", false, "Mon 2027-01-04 00:00"},
		{[]string{"mon-sun"}, "Tue 2026-12-29 00:00", true, ""},
		{[]string{"08:00-20:00", "20:00-08:00"}, "Tue 2026-12-29 08:00", true, ""},
		{[]string{"08:00-24:00"}, "Tue 2026-12-29 23:59", true, "Wed 2026-12-30 00:00"},
		// Clocks go forward on March 14 and back on November 7.
		{nights, "Sat 2027-03-13 12:00", true, "Mon 2027-03-15 08:00"},
		{[]string{"22:00-06:00"}, "Sat 2027-03-13 23:00", true, "Sun 2027-03-14 06:00"},
		{[]string{"22:00-06:00"}, "Sat 2027-11-06 23:00", true, "Sun 2027-11-07 06:00"},
		{[]string{"mon-sun"}, "Sat 2027-11-06 23:00", true, ""},
	} {
		at, err := time.ParseInLocation(wall, x.at, zone)
		if err != nil {
			t.Fatal(err)
		}
		lent, end := Offer{Hours: x.hours}.lent(at)
		got := ""
		if !end.IsZero() {
			got = end.Format(wall)
		}
		if lent != x.lent || got != x.end {
			t.Errorf("%q at %s: %v until %q, want %v %q", x.hours, x.at, lent, got, x.lent, x.end)
		}
	}
}

func TestWhatAnOfferMeans(t *testing.T) {
	zone := pacific(t)
	clock := func(s string) time.Time {
		at, err := time.ParseInLocation("2006-01-02 15:04:05", "2026-12-"+s, zone)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	until := func(s string) *time.Time { at := clock(s).UTC(); return &at }
	finish := Offer{Hours: []string{"18:00-08:00"}}
	stop := Offer{Hours: finish.Hours, AtEnd: Stop, Warn: api.Duration(30 * time.Minute), changed: clock("01 12:00:00")}
	with := func(o Offer, change func(*Offer)) Offer { change(&o); return o }
	for name, x := range map[string]struct {
		offer Offer
		at    string
		want  string // closed, stop, until, from and stops at, as far as they are set.
	}{
		"no hours":                {Offer{}, "29 12:00:00", ""},
		"lent":                    {finish, "29 07:59:59", "until 29 08:00"},
		"not lent":                {finish, "29 08:00:00", "closed, from 29 18:00"},
		"lent, then stops":        {stop, "29 07:29:59", "until 29 08:00"},
		"warning":                 {stop, "29 07:30:00", "closed, from 29 18:00, stops 29 08:00"},
		"stopping":                {stop, "29 07:59:50", "closed, stop: hours, from 29 18:00"},
		"still stopping":          {stop, "29 12:00:00", "closed, stop: hours, from 29 18:00"},
		"just asked for":          {with(stop, func(o *Offer) { o.changed = clock("29 12:00:00") }), "29 12:10:00", "closed, from 29 18:00, stops 29 12:30"},
		"asked for a while ago":   {with(stop, func(o *Offer) { o.changed = clock("29 12:00:00") }), "29 12:30:00", "closed, stop: hours, from 29 18:00"},
		"written in the future":   {with(stop, func(o *Offer) { o.changed = clock("30 12:00:00") }), "29 12:00:00", "closed, stop: hours, from 29 18:00"},
		"paused":                  {with(stop, func(o *Offer) { o.Paused = true }), "29 01:00:00", "closed"},
		"paused outside of hours": {with(stop, func(o *Offer) { o.Paused = true }), "29 12:00:00", "closed"},
		"taken back":              {with(finish, func(o *Offer) { o.Paused, o.Evict = true, true }), "29 01:00:00", "closed, stop: owner"},
		"lent for longer":         {with(stop, func(o *Offer) { o.LendUntil = until("29 12:00:00") }), "29 09:00:00", "until 29 12:00"},
		"lent until the hours":    {with(finish, func(o *Offer) { o.LendUntil = until("29 19:00:00") }), "29 09:00:00", "until 30 08:00"},
		"its end is near":         {with(stop, func(o *Offer) { o.LendUntil = until("29 12:00:00") }), "29 11:45:00", "closed, from 29 18:00, stops 29 12:00"},
		"that is over":            {with(finish, func(o *Offer) { o.LendUntil = until("29 12:00:00") }), "29 12:00:00", "closed, from 29 18:00"},
		"lent less than hours":    {with(finish, func(o *Offer) { o.LendUntil = until("29 02:00:00") }), "29 01:00:00", "until 29 08:00"},
	} {
		n := x.offer.At(clock(x.at))
		var got []string
		if n.Closed != "" {
			got = append(got, "closed")
		}
		switch n.Stop {
		case "":
		case hoursOver:
			got = append(got, "stop: hours")
		case evicted:
			got = append(got, "stop: owner")
		}
		if l := n.Lending; l != nil {
			for _, y := range []struct {
				what string
				at   *time.Time
			}{{"until", l.Until}, {"from", l.From}, {"stops", l.StopsAt}} {
				if y.at != nil {
					got = append(got, y.what+" "+y.at.Format("02 15:04"))
				}
			}
		}
		if s := strings.Join(got, ", "); s != x.want {
			t.Errorf("%s: %q, want %q", name, s, x.want)
		}
		if (n.Lending != nil) != (len(x.offer.Hours) > 0) {
			t.Errorf("%s: %+v", name, n.Lending)
		}
	}
}
