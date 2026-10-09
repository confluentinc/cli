//go:build eval

package eval

import (
	"fmt"
	"strings"

	"github.com/confluentinc/cli/v4/pkg/utils"
)

// Verdict is the outcome of grading one session within a trial.
type Verdict string

const (
	VerdictOK         Verdict = "ok"
	VerdictCollision  Verdict = "collision"
	VerdictCorruption Verdict = "corruption"
	VerdictError      Verdict = "error"
)

type SessionOutcome struct {
	Session     int          `json:"session"`
	Label       string       `json:"label"`
	Intent      string       `json:"intent"`
	Observed    string       `json:"observed"` // "" if never established
	Verdict     Verdict      `json:"verdict"`
	Detail      string       `json:"detail"` // human explanation
	Invocations []Invocation `json:"invocations"`
}

type TrialResult struct {
	Trial     int              `json:"trial"`
	Sessions  []SessionOutcome `json:"sessions"`
	AllPassed bool             `json:"all_passed"`
}

type CellMetrics struct {
	Trials         int     `json:"trials"`
	CollisionRate  float64 `json:"collision_rate"`
	CorruptionRate float64 `json:"corruption_rate"`
	ErrorRate      float64 `json:"error_rate"`
	PassCaretK     float64 `json:"pass_caret_k"`
}

// GradeSession applies the error > corruption > collision > ok ladder to one session. Workload
// failures win; then probe signals (a probe that failed for an unknown reason, then corrupt state);
// then observe interprets the probes and the session passes when it equals intent.
func GradeSession(r SessionResult, intent string, observe func(SessionResult) (string, error)) SessionOutcome {
	outcome := SessionOutcome{Session: r.Session, Label: r.Label, Intent: intent, Invocations: r.Invocations}

	for _, inv := range r.Invocations {
		if inv.Phase != PhaseProbe && inv.Failed() {
			outcome.Verdict = VerdictError
			outcome.Detail = fmt.Sprintf("%q failed: %s", inv.Command, failureReason(inv))
			return outcome
		}
	}
	// scan every probe before deciding so the verdict does not depend on probe order
	var corrupt, unknown *Invocation
	for i, inv := range r.Invocations {
		if inv.Phase != PhaseProbe {
			continue
		}
		switch Classify(inv) {
		case SignalCorrupt:
			if corrupt == nil {
				corrupt = &r.Invocations[i]
			}
		case SignalUnknown:
			if unknown == nil {
				unknown = &r.Invocations[i]
			}
		}
	}
	if unknown != nil {
		outcome.Verdict = VerdictError
		outcome.Detail = fmt.Sprintf("probe %q failed unexpectedly: %s", unknown.Command, failureReason(*unknown))
		return outcome
	}
	if corrupt != nil {
		outcome.Verdict = VerdictCorruption
		outcome.Detail = fmt.Sprintf("probe %q reported corrupted state: %s", corrupt.Command, failureReason(*corrupt))
		return outcome
	}
	observed, err := observe(r)
	if err != nil {
		outcome.Verdict = VerdictError
		outcome.Detail = fmt.Sprintf("could not interpret probes: %v", err)
		return outcome
	}
	outcome.Observed = observed
	if observed == intent {
		outcome.Verdict = VerdictOK
		return outcome
	}
	outcome.Verdict = VerdictCollision
	outcome.Detail = fmt.Sprintf("observed %q, intended %q (clobbered by a concurrent session)", observed, intent)
	return outcome
}

// failureReason prefers the non-exec Err (timeout, spawn failure); otherwise excerpts stderr.
func failureReason(inv Invocation) string {
	if inv.Err != "" {
		return inv.Err
	}
	return fmt.Sprintf("exit %d: %s", inv.ExitCode, excerpt(inv.Stderr, 200))
}

func excerpt(s string, n int) string {
	return utils.Abbreviate(strings.TrimSpace(s), n)
}

// GradeTrial grades one concurrent trial using the scenario's own per-session grader.
func GradeTrial(trial int, results []SessionResult, grade func([]SessionResult) []SessionOutcome) TrialResult {
	sessions := grade(results)
	allPassed := len(sessions) > 0 // a trial that graded nothing measured nothing
	for _, s := range sessions {
		if s.Verdict != VerdictOK {
			allPassed = false
			break
		}
	}
	return TrialResult{Trial: trial, Sessions: sessions, AllPassed: allPassed}
}

// TipExpectation is what a scenario's shared cell should show on the stack tip. The zero value is
// report-only so an unset expectation never asserts a guess.
type TipExpectation int

const (
	TipUnmeasured TipExpectation = iota
	TipFixed
	TipStillBroken
)

func (e TipExpectation) String() string {
	switch e {
	case TipFixed:
		return "fixed"
	case TipStillBroken:
		return "still broken"
	default:
		return "unmeasured"
	}
}

// AssertIsolatedClean: per-session state must never collide, corrupt, or error.
func AssertIsolatedClean(m CellMetrics) []string {
	var v []string
	if m.CollisionRate != 0 {
		v = append(v, fmt.Sprintf("expected zero collisions under isolated state, got %.3f", m.CollisionRate))
	}
	if m.CorruptionRate != 0 {
		v = append(v, fmt.Sprintf("expected zero corruptions under isolated state, got %.3f", m.CorruptionRate))
	}
	if m.ErrorRate != 0 {
		v = append(v, fmt.Sprintf("expected zero errors under isolated state, got %.3f", m.ErrorRate))
	}
	if m.PassCaretK != 1.0 {
		v = append(v, fmt.Sprintf("expected isolated pass^k = 1.0, got %.3f", m.PassCaretK))
	}
	return v
}

// AssertSharedDamaged: shared state must show a collision or corruption; an error-only run doesn't
// demonstrate crosstalk.
func AssertSharedDamaged(m CellMetrics) []string {
	if m.CollisionRate == 0 && m.CorruptionRate == 0 {
		return []string{"expected collisions or corruptions under shared state, got none (crosstalk not demonstrated)"}
	}
	return nil
}

// AssertSharedClean: a fixed scenario's shared cell must pass every trial.
func AssertSharedClean(m CellMetrics) []string {
	if m.PassCaretK != 1.0 {
		return []string{fmt.Sprintf("expected shared pass^k = 1.0 on the tip, got %.3f (collisions %.3f, corruptions %.3f, errors %.3f)",
			m.PassCaretK, m.CollisionRate, m.CorruptionRate, m.ErrorRate)}
	}
	return nil
}

func AssertTip(e TipExpectation, shared CellMetrics) []string {
	switch e {
	case TipFixed:
		return AssertSharedClean(shared)
	case TipStillBroken:
		return AssertSharedDamaged(shared)
	default:
		return nil
	}
}

// EndpointRoles returns the baseline and tip build indexes; a single build has no tip.
func EndpointRoles(n int) (int, int) {
	if n < 2 {
		return 0, -1
	}
	return 0, n - 1
}

// Aggregate rolls graded trials into per-cell rates.
func Aggregate(trials []TrialResult) CellMetrics {
	m := CellMetrics{Trials: len(trials)}
	if len(trials) == 0 {
		return m
	}

	var totalSessions, collisions, corruptions, errored, passed int
	for _, t := range trials {
		totalSessions += len(t.Sessions)
		for _, s := range t.Sessions {
			switch s.Verdict {
			case VerdictCollision:
				collisions++
			case VerdictCorruption:
				corruptions++
			case VerdictError:
				errored++
			}
		}
		if t.AllPassed {
			passed++
		}
	}
	if totalSessions > 0 {
		m.CollisionRate = float64(collisions) / float64(totalSessions)
		m.CorruptionRate = float64(corruptions) / float64(totalSessions)
		m.ErrorRate = float64(errored) / float64(totalSessions)
	}
	m.PassCaretK = float64(passed) / float64(len(trials))
	return m
}
