package api

import (
	"strconv"
	"strings"
)

// AssignmentID names one attempt at a run on a node: "abcdefghij" for the
// first, "abcdefghij-2" for the second. A copy left on a node that was away
// can therefore never be mistaken for a newer one.
func AssignmentID(run string, attempt int) string {
	if attempt <= 1 {
		return run
	}
	return run + "-" + strconv.Itoa(attempt)
}

// ParseAssignment splits an assignment ID. It also guards file and container
// names, so it accepts only what AssignmentID makes.
func ParseAssignment(id string) (run string, attempt int, ok bool) {
	run, n, more := strings.Cut(id, "-")
	attempt = 1
	if more {
		attempt, _ = strconv.Atoi(n)
	}
	ok = len(run) >= 4 && len(run) <= 40 && AssignmentID(run, attempt) == id && attempt < 1e6 &&
		!strings.ContainsFunc(run, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
	return run, attempt, ok
}
