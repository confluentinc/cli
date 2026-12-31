//go:build eval

package eval

import (
	"errors"
	"math"
	"testing"
)

func probeResult(invs ...Invocation) SessionResult { return SessionResult{Invocations: invs} }

func observeConst(v string) func(SessionResult) (string, error) {
	return func(SessionResult) (string, error) { return v, nil }
}

const (
	tornFileStderr  = "unable to read configuration file \"x\": eof"
	loggedOutStderr = "you must log in to Confluent Cloud to use this command"
	probeEnvListCmd = "environment list -o json"
)

func TestGradeSessionOKWhenObservedMatchesIntended(t *testing.T) {
	r := SessionResult{
		Session:     0,
		Invocations: []Invocation{{Command: "login --url http://mock", ExitCode: 0}},
	}

	got := GradeSession(r, "env-596", observeConst("env-596"))

	if got.Verdict != VerdictOK {
		t.Fatalf("verdict = %q, want ok", got.Verdict)
	}
	if got.Observed != "env-596" {
		t.Fatalf("observed env = %q, want env-596", got.Observed)
	}
	if got.Detail != "" {
		t.Fatalf("detail = %q, want empty for ok verdict", got.Detail)
	}
}

func TestGradeSessionCollisionWhenObservedDiffersFromIntended(t *testing.T) {
	// env-595 was clobbered in by a peer session
	got := GradeSession(SessionResult{Session: 1}, "env-596", observeConst("env-595"))

	if got.Verdict != VerdictCollision {
		t.Fatalf("verdict = %q, want collision", got.Verdict)
	}
	if got.Observed != "env-595" {
		t.Fatalf("observed env = %q, want env-595", got.Observed)
	}
	if got.Detail == "" {
		t.Fatalf("expected a non-empty detail explaining the collision")
	}
}

func TestGradeSessionCorruptionWhenProbeReportsTornConfig(t *testing.T) {
	torn := Invocation{Phase: PhaseProbe, Command: probeEnvListCmd, ExitCode: 1, Stderr: tornFileStderr}

	got := GradeSession(probeResult(torn), "env-596", observeConst("env-596"))

	if got.Verdict != VerdictCorruption {
		t.Fatalf("verdict = %q, want corruption", got.Verdict)
	}
	if got.Observed != "" {
		t.Fatalf("observed env = %q, want empty on corruption", got.Observed)
	}
}

func TestGradeSessionErrorWhenInvocationFailedDoesNotCountAsCollision(t *testing.T) {
	// the observed value genuinely disagrees with intent - without the error short-circuit this would
	// grade as a real collision, so this proves error wins priority rather than merely absence of "ok".
	got := GradeSession(SessionResult{
		Session:     0,
		Invocations: []Invocation{{Command: "login --url http://mock", ExitCode: 1, Stderr: "connection refused"}},
	}, "env-596", observeConst("env-595"))

	if got.Verdict != VerdictError {
		t.Fatalf("verdict = %q, want error", got.Verdict)
	}
	if got.Observed != "" {
		t.Fatalf("observed env = %q, want empty on error (never got to observe)", got.Observed)
	}
	if got.Detail == "" {
		t.Fatalf("expected a non-empty detail explaining the failing invocation")
	}
}

func TestGradeSessionReadsProbes(t *testing.T) {
	ok := Invocation{Phase: PhaseProbe, Command: probeEnvListCmd}
	torn := Invocation{Phase: PhaseProbe, Command: probeEnvListCmd, ExitCode: 1, Stderr: tornFileStderr}
	outage := Invocation{Phase: PhaseProbe, Command: probeEnvListCmd, ExitCode: 1, Stderr: "connection refused"}
	loggedOut := Invocation{Phase: PhaseProbe, Command: probeEnvListCmd, ExitCode: 1, Stderr: loggedOutStderr}
	contendFail := Invocation{Phase: PhaseContend, Command: "environment use env-1", ExitCode: 1, Stderr: "boom"}
	tests := []struct {
		name   string
		r      SessionResult
		obs    string
		obsErr error
		want   Verdict
	}{
		{"match", probeResult(ok), "env-1", nil, VerdictOK},
		{"mismatch", probeResult(ok), "env-2", nil, VerdictCollision},
		{"torn file", probeResult(torn), "env-1", nil, VerdictCorruption},
		{"mock outage is not an observation", probeResult(outage), "env-1", nil, VerdictError},
		{"logged-out probe is an observation", probeResult(loggedOut), "logged out", nil, VerdictCollision},
		{"failed contend step", probeResult(contendFail, ok), "env-1", nil, VerdictError},
		{"observe error", probeResult(ok), "", errors.New("bad json"), VerdictError},
		{"failed contend step beats corrupt probe", probeResult(contendFail, torn), "env-1", nil, VerdictError},
		{"unknown probe beats earlier corrupt probe", probeResult(torn, outage), "env-1", nil, VerdictError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			observe := func(SessionResult) (string, error) { return tc.obs, tc.obsErr }

			got := GradeSession(tc.r, "env-1", observe)

			if got.Verdict != tc.want {
				t.Errorf("verdict = %s (%s), want %s", got.Verdict, got.Detail, tc.want)
			}
		})
	}
}

func TestRefusedForLogout(t *testing.T) {
	refused := probeResult(Invocation{Phase: PhaseContend, ExitCode: 1, Stderr: loggedOutStderr})
	other := probeResult(Invocation{Phase: PhaseContend, ExitCode: 1, Stderr: "boom"})
	clean := probeResult(Invocation{Phase: PhaseContend})

	if !RefusedForLogout(refused) || RefusedForLogout(other) || RefusedForLogout(clean) {
		t.Error("RefusedForLogout should be true only for a contend step refused with the login error")
	}
}

func TestGradeTrialAllPassedOnlyWhenEverySessionOK(t *testing.T) {
	// the grade closure always grades against an empty intent, so an empty observed env is what
	// "passes" here; a non-empty one collides.
	observed := []string{"", "env-595"}
	grade := func(results []SessionResult) []SessionOutcome {
		outs := make([]SessionOutcome, len(results))
		for i, r := range results {
			outs[i] = GradeSession(r, "", func(r SessionResult) (string, error) { return observed[r.Session], nil })
		}
		return outs
	}
	trial := GradeTrial(0, []SessionResult{{Session: 0}, {Session: 1}}, grade)

	if trial.AllPassed {
		t.Fatalf("expected AllPassed = false when one session collided")
	}
	if trial.Sessions[0].Verdict != VerdictOK || trial.Sessions[1].Verdict != VerdictCollision {
		t.Fatalf("unexpected verdicts: %+v", trial.Sessions)
	}
}

func TestGradeTrialWithNoSessionsIsNotAllPassed(t *testing.T) {
	grade := func([]SessionResult) []SessionOutcome { return nil }

	trial := GradeTrial(0, nil, grade)

	if trial.AllPassed {
		t.Error("a trial that graded no sessions measured nothing and must not read as clean")
	}
}

func TestAggregateComputesRatesIncludingErrorRate(t *testing.T) {
	trials := []TrialResult{
		{
			Trial: 0,
			Sessions: []SessionOutcome{
				{Verdict: VerdictOK},
				{Verdict: VerdictCollision},
			},
			AllPassed: false,
		},
		{
			Trial: 1,
			Sessions: []SessionOutcome{
				{Verdict: VerdictOK},
				{Verdict: VerdictError},
			},
			AllPassed: false,
		},
	}

	m := Aggregate(trials)

	if m.Trials != 2 {
		t.Fatalf("trials = %d, want 2", m.Trials)
	}
	if want := 1.0 / 4.0; math.Abs(m.CollisionRate-want) > 1e-9 {
		t.Fatalf("collision rate = %v, want %v", m.CollisionRate, want)
	}
	if want := 1.0 / 4.0; math.Abs(m.ErrorRate-want) > 1e-9 {
		t.Fatalf("error rate = %v, want %v", m.ErrorRate, want)
	}
	if m.CorruptionRate != 0 {
		t.Fatalf("corruption rate = %v, want 0", m.CorruptionRate)
	}
	if m.PassCaretK != 0 {
		t.Fatalf("pass^k = %v, want 0 (no trial had every session ok)", m.PassCaretK)
	}
}

func TestAggregateAllOKTrialsPassCaretKIsOne(t *testing.T) {
	trials := []TrialResult{
		{Sessions: []SessionOutcome{{Verdict: VerdictOK}, {Verdict: VerdictOK}}, AllPassed: true},
		{Sessions: []SessionOutcome{{Verdict: VerdictOK}, {Verdict: VerdictOK}}, AllPassed: true},
	}

	m := Aggregate(trials)

	if m.PassCaretK != 1.0 {
		t.Fatalf("pass^k = %v, want 1.0", m.PassCaretK)
	}
	if m.CollisionRate != 0 || m.CorruptionRate != 0 || m.ErrorRate != 0 {
		t.Fatalf("expected all rates 0, got %+v", m)
	}
}

func TestEndpointAssertions(t *testing.T) {
	damaged := CellMetrics{CollisionRate: 0.5}
	clean := CellMetrics{PassCaretK: 1.0}
	errorOnly := CellMetrics{ErrorRate: 1.0}
	tests := []struct {
		name string
		got  []string
		want int
	}{
		{"isolated clean", AssertIsolatedClean(clean), 0},
		{"isolated collision", AssertIsolatedClean(CellMetrics{CollisionRate: 0.1, PassCaretK: 1}), 1},
		{"isolated error", AssertIsolatedClean(CellMetrics{ErrorRate: 0.1, PassCaretK: 1}), 1},
		{"isolated flaky", AssertIsolatedClean(CellMetrics{PassCaretK: 0.9}), 1},
		{"shared damaged", AssertSharedDamaged(damaged), 0},
		{"shared corruption counts", AssertSharedDamaged(CellMetrics{CorruptionRate: 0.2}), 0},
		{"shared error-only is not damage", AssertSharedDamaged(errorOnly), 1},
		{"shared clean", AssertSharedClean(clean), 0},
		{"shared clean rejects damage", AssertSharedClean(damaged), 1},
		{"shared clean rejects errors", AssertSharedClean(CellMetrics{ErrorRate: 0.1, PassCaretK: 0.9}), 1},
		{"tip fixed", AssertTip(TipFixed, damaged), 1},
		{"tip still broken", AssertTip(TipStillBroken, clean), 1},
		{"tip unmeasured is report-only", AssertTip(TipUnmeasured, damaged), 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.got) != tc.want {
				t.Errorf("got %d violation(s) %q, want %d", len(tc.got), tc.got, tc.want)
			}
		})
	}
}

func TestTipExpectationZeroValueIsReportOnly(t *testing.T) {
	var e TipExpectation

	if e != TipUnmeasured || e.String() != "unmeasured" {
		t.Errorf("zero TipExpectation = %v (%s), want TipUnmeasured", e, e)
	}
}

func TestEndpointRolesSkipTipForSingleBuild(t *testing.T) {
	if b, tip := EndpointRoles(1); b != 0 || tip != -1 {
		t.Errorf("single build roles = %d, %d; want 0, -1", b, tip)
	}
	if b, tip := EndpointRoles(6); b != 0 || tip != 5 {
		t.Errorf("six builds roles = %d, %d; want 0, 5", b, tip)
	}
}
