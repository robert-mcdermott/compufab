package agent

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"compufab/internal/api"
)

// This file works out when a machine takes work, from the hours that its owner
// set. They follow the machine's own clock and time zone.

// What happens to running work when the hours end.
const (
	Finish = "finish"
	Stop   = "stop"
)

const (
	usualWarning = 15 * time.Minute
	maxWarning   = 24 * time.Hour
)

var (
	weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"} // As time.Weekday counts.
	hourText = regexp.MustCompile(`^(?:([a-z][a-z,-]*))?(?: ?(\d{1,2}):(\d\d)-(\d{1,2}):(\d\d))?$`)
)

// hours is one entry of a schedule: the same time on some days of the week.
type hours struct {
	days     [7]bool // On which it begins.
	from, to int     // In minutes since midnight. If to is not later than from, it is on the next day.
}

func parseHours(s string) (h hours, err error) {
	bad := fmt.Errorf(`the offer has bad hours, %q; they look like "mon-fri 18:00-08:00", "18:00-08:00" for every day, or "sat,sun" for whole days`, s)
	m := hourText.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil || m[0] == "" {
		return h, bad
	}
	if m[1] == "" {
		h.days = [7]bool{true, true, true, true, true, true, true}
	} else {
		for _, part := range strings.Split(m[1], ",") {
			first, last, some := strings.Cut(part, "-")
			a := slices.Index(weekdays, first)
			b := a
			if some {
				b = slices.Index(weekdays, last)
			}
			if a < 0 || b < 0 {
				return h, bad
			}
			for ; a != b; a = (a + 1) % 7 { // "fri-mon" works too.
				h.days[a] = true
			}
			h.days[b] = true
		}
	}
	if m[2] == "" {
		h.to = 24 * 60
		return h, nil
	}
	var n [4]int
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+2])
	}
	h.from, h.to = n[0]*60+n[1], n[2]*60+n[3]
	if n[1] > 59 || n[3] > 59 || h.from >= 24*60 || h.to > 24*60 || h.from == h.to {
		return h, bad
	}
	return h, nil
}

func (h hours) length() time.Duration {
	n := h.to - h.from
	if n <= 0 {
		n += 24 * 60
	}
	return time.Duration(n) * time.Minute
}

// checkHours is the part of Offer.check about the schedule.
func (o Offer) checkHours() error {
	warn := o.Warning()
	switch {
	case o.Hours != nil && len(o.Hours) == 0: // Always, or never? Nobody should have to guess.
		return errors.New("the offer has an empty list of hours; leave it out to take work at all times")
	case o.AtEnd != "" && o.AtEnd != Finish && o.AtEnd != Stop:
		return fmt.Errorf(`the offer's at_end must be "finish" or "stop", not %q`, o.AtEnd)
	case o.Warn < 0 || time.Duration(o.Warn) > maxWarning:
		return errors.New("the offer's warn must be a time of up to 24h")
	}
	for _, s := range o.Hours {
		h, err := parseHours(s)
		if err != nil {
			return err
		}
		if o.AtEnd == Stop && h.length() <= warn { // It would never take any work.
			return fmt.Errorf("the offer's hours %q must be longer than the warning before their end (%s)", s, api.Duration(warn))
		}
	}
	return nil
}

// Warning is how long before their work is stopped users are told.
func (o Offer) Warning() time.Duration { return cmp.Or(time.Duration(o.Warn), usualWarning) }

// span is from its start until just before its end.
type span struct{ from, to time.Time }

func (s span) has(t time.Time) bool { return !t.Before(s.from) && t.Before(s.to) }

// spans lists when the hours apply in the days around t, in order. Those that
// touch are one.
func (o Offer) spans(t time.Time) (out []span) {
	year, month, day := t.Date()
	for _, s := range o.Hours {
		h, err := parseHours(s)
		if err != nil {
			continue // Checked when it was read.
		}
		for d := day - 8; d <= day+9; d++ {
			if !h.days[time.Date(year, month, d, 12, 0, 0, 0, t.Location()).Weekday()] {
				continue
			}
			end := d
			if h.to <= h.from {
				end++
			}
			// This is the time that clocks show, also when they change in between.
			x := span{time.Date(year, month, d, 0, h.from, 0, 0, t.Location()), time.Date(year, month, end, 0, h.to, 0, 0, t.Location())}
			if x.from.Before(x.to) {
				out = append(out, x)
			}
		}
	}
	slices.SortFunc(out, func(a, b span) int { return a.from.Compare(b.from) })
	merged := out[:0]
	for _, x := range out {
		if n := len(merged); n > 0 && !x.from.After(merged[n-1].to) {
			if merged[n-1].to.Before(x.to) {
				merged[n-1].to = x.to
			}
			continue
		}
		merged = append(merged, x)
	}
	return merged
}

// forGood is how far ahead a span has to reach to have no end. Hours repeat
// every week, so if there were a gap, it would come sooner.
const forGood = 8 * 24 * time.Hour

// lent says whether the machine is lent out at t. If so, end is when that
// stops, or zero if it never does. If not, it is when it starts again.
func (o Offer) lent(t time.Time) (yes bool, end time.Time) {
	at := t
	if o.LendUntil != nil && o.LendUntil.After(t) { // It goes on from there if the hours do.
		yes, at = true, o.LendUntil.In(t.Location())
	}
	for _, s := range o.spans(at) {
		if s.has(at) {
			if s.to.Sub(at) > forGood {
				return true, time.Time{}
			}
			return true, s.to
		}
	}
	if yes {
		return true, at
	}
	return false, o.next(t)
}

// next is when the hours start again after t.
func (o Offer) next(t time.Time) time.Time {
	for _, s := range o.spans(t) {
		if s.from.After(t) {
			return s.from
		}
	}
	return time.Time{}
}

// Now is what an offer means at one moment.
type Now struct {
	Closed  string       // Why the machine takes no new work, or "".
	Stop    string       // Why running work has to end now, or "".
	Lending *api.Lending // Nil if the owner set no hours.
}

const (
	evicted   = "the machine's owner took it back"
	hoursOver = "the hours in which the machine's owner lends it are over"
)

// At works out what the offer means at t.
func (o Offer) At(t time.Time) (n Now) {
	stops := o.AtEnd == Stop
	if len(o.Hours) > 0 {
		n.Lending = &api.Lending{Hours: o.Hours, AtEnd: cmp.Or(o.AtEnd, Finish)}
	}
	if o.Paused {
		n.Closed = "the machine's owner has paused it"
		if o.Evict {
			n.Stop = evicted
		}
		return n
	}
	if n.Lending == nil {
		return n
	}
	yes, end := o.lent(t)
	switch {
	case yes && end.IsZero():
		return n
	case yes && (!stops || end.Sub(t) > o.Warning()):
		n.Lending.Until = &end
		return n
	}
	n.Closed = "the machine's owner does not lend it at this hour"
	from, stop := end, time.Time{}
	if yes {
		from, stop = o.next(end), end
	}
	n.Lending.From = &from
	if !stops {
		return n
	}
	// An owner who has only just asked for this did not mean to do away with
	// the warning.
	if at := o.changed.Add(o.Warning()); at.After(stop) && !o.changed.After(t) {
		stop = at.In(t.Location())
	}
	if stop.Sub(t) > stopGrace { // Which is part of the time they get.
		n.Lending.StopsAt = &stop
	} else {
		n.Stop = hoursOver
	}
	return n
}
