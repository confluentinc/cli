//go:build eval

package eval

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Signal is what a CLI invocation's result says about the state it read. Every CLI failure exits 1,
// so failures are told apart by stable stderr substrings.
type Signal string

const (
	SignalOK        Signal = "ok"
	SignalLoggedOut Signal = "logged out"
	SignalMissing   Signal = "missing"
	SignalCorrupt   Signal = "corrupt"
	SignalUnknown   Signal = "unknown failure"
)

// ordered: corruption first, since a corrupt config can also fail the login check.
var signals = []struct {
	substr string
	signal Signal
}{
	{"unable to read configuration file", SignalCorrupt},
	{"corrupted CLI config", SignalCorrupt},
	{"you must log in", SignalLoggedOut},
	{"stored in local CLI state", SignalMissing},
}

// Classify maps an invocation to a Signal; anything unrecognized is SignalUnknown so a mock outage
// or a bad probe never reads as an observation.
func Classify(inv Invocation) Signal {
	if inv.Err != "" {
		return SignalUnknown
	}
	if inv.ExitCode == 0 {
		return SignalOK
	}
	for _, s := range signals {
		if strings.Contains(inv.Stderr, s.substr) {
			return s.signal
		}
	}
	return SignalUnknown
}

// CurrentID returns the id of the row marked is_current in `<resource> list -o json` output, or ""
// when nothing is selected.
func CurrentID(stdout string) (string, error) {
	var rows []struct {
		ID        string `json:"id"`
		IsCurrent bool   `json:"is_current"`
	}
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		return "", fmt.Errorf("parse list output: %w", err)
	}
	for _, r := range rows {
		if r.IsCurrent {
			return r.ID, nil
		}
	}
	return "", nil
}

// ProbeOf returns the session's first probe invocation whose command starts with prefix.
func ProbeOf(r SessionResult, prefix string) (Invocation, bool) {
	for _, inv := range r.Invocations {
		if inv.Phase == PhaseProbe && strings.HasPrefix(inv.Command, prefix) {
			return inv, true
		}
	}
	return Invocation{}, false
}

// RefusedForLogout reports whether the session's workload was refused because a concurrent logout
// landed first - an acceptable outcome under logout, not a harness error.
func RefusedForLogout(r SessionResult) bool {
	for _, inv := range r.Invocations {
		if inv.Phase == PhaseContend && inv.Failed() {
			return Classify(inv) == SignalLoggedOut
		}
	}
	return false
}
