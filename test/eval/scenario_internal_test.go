//go:build eval

package eval

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunScenarioBarrierReleasesContendAfterAllSetup(t *testing.T) {
	// Arrange: session 0 has a slow setup; without the barrier, session 1's contend
	// step would run before session 0 finished setup.
	root := t.TempDir()
	p := NewIsolatedProvisioner(root)
	scripts := []SessionScript{
		{Setup: []string{"setup slow"}, Contend: []string{"contend a"}},
		{Setup: []string{"setup fast"}, Contend: []string{"contend b"}},
	}
	var setupDone, violations atomic.Int32
	run := func(bin string, env []string, args string) Invocation {
		switch {
		case strings.HasPrefix(args, "setup"):
			if strings.Contains(args, "slow") {
				time.Sleep(50 * time.Millisecond)
			}
			setupDone.Add(1)
		default: // a contend step must not start until every setup step is done
			if setupDone.Load() != int32(len(scripts)) {
				violations.Add(1)
			}
		}
		return Invocation{Command: args, ExitCode: 0}
	}

	// Act
	results := RunScenario("bin", p, scripts, run)

	// Assert
	if violations.Load() != 0 {
		t.Errorf("a contend step ran before all setup completed (barrier not holding)")
	}
	for i, r := range results {
		if len(r.Invocations) != 2 {
			t.Errorf("session %d: expected 2 invocations, got %d", i, len(r.Invocations))
		}
	}
}

func TestRunScenarioSerializesSetupAcrossSessions(t *testing.T) {
	// Arrange: each setup step lingers long enough that concurrent setups would overlap.
	p := NewSharedProvisioner(t.TempDir())
	scripts := []SessionScript{
		{Setup: []string{"setup a"}, Contend: []string{"contend a"}},
		{Setup: []string{"setup b"}, Contend: []string{"contend b"}},
		{Setup: []string{"setup c"}, Contend: []string{"contend c"}},
	}
	var inSetup, overlaps atomic.Int32
	run := func(bin string, env []string, args string) Invocation {
		if strings.HasPrefix(args, "setup") {
			if inSetup.Add(1) > 1 {
				overlaps.Add(1)
			}
			time.Sleep(20 * time.Millisecond)
			inSetup.Add(-1)
		}
		return Invocation{Command: args, ExitCode: 0}
	}

	// Act
	RunScenario("bin", p, scripts, run)

	// Assert
	if overlaps.Load() != 0 {
		t.Errorf("setup steps from different sessions overlapped %d time(s); shared-home setup must not race", overlaps.Load())
	}
}

func TestRunScenarioHaltsSessionOnFailedSetupStep(t *testing.T) {
	// Arrange
	root := t.TempDir()
	p := NewIsolatedProvisioner(root)
	scripts := []SessionScript{
		{Setup: []string{"login --url x", "environment use env-a"}, Contend: []string{"kafka cluster use lkc-1"}},
	}
	run := func(bin string, env []string, args string) Invocation {
		if args == "login --url x" {
			return Invocation{Command: args, ExitCode: 1, Stderr: "boom"}
		}
		return Invocation{Command: args, ExitCode: 0}
	}

	// Act
	results := RunScenario("bin", p, scripts, run)

	// Assert: only the failed login ran; env-use and the contend step were skipped.
	if n := len(results[0].Invocations); n != 1 {
		t.Fatalf("expected the session to stop after the failed setup step, ran %d steps", n)
	}
}

// writeEnvConfig writes a config.json with the given context/environment. Named distinctly from
// grader_test.go's writeConfig(t, home, body), which takes a raw JSON body instead.
func writeEnvConfig(t *testing.T, home, ctx, env string) {
	t.Helper()
	dir := filepath.Join(home, ".confluent")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"current_context":%q,"contexts":{%q:{"current_environment":%q}}}`, ctx, ctx, env)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// observeEnv adapts the homeDir-based reader to the observe(SessionResult) shape.
func observeEnv(r SessionResult) (string, error) { return ReadActiveEnvironment(r.HomeDir) }

func TestGradeSessionLadder(t *testing.T) {
	home := t.TempDir()
	writeEnvConfig(t, home, "ctx", "env-a")

	ok := GradeSession(SessionResult{Session: 0, HomeDir: home}, "env-a", observeEnv)
	if ok.Verdict != VerdictOK || ok.Observed != "env-a" {
		t.Errorf("expected ok/env-a, got %s/%q", ok.Verdict, ok.Observed)
	}

	col := GradeSession(SessionResult{Session: 1, HomeDir: home}, "env-b", observeEnv)
	if col.Verdict != VerdictCollision {
		t.Errorf("expected collision, got %s", col.Verdict)
	}

	errRes := SessionResult{Session: 2, HomeDir: home, Invocations: []Invocation{{Command: "login", ExitCode: 1, Stderr: "no"}}}
	if e := GradeSession(errRes, "env-a", observeEnv); e.Verdict != VerdictError {
		t.Errorf("expected error to win the ladder, got %s", e.Verdict)
	}
}

func TestGradeSessionCorruptionOnBadConfig(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".confluent")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte("{not json"), 0o644)

	if out := GradeSession(SessionResult{Session: 0, HomeDir: home}, "env-a", observeEnv); out.Verdict != VerdictCorruption {
		t.Errorf("expected corruption on unparseable config, got %s", out.Verdict)
	}
}

func TestGradeSessionCarriesLabelFromSessionResult(t *testing.T) {
	home := t.TempDir()
	writeEnvConfig(t, home, "ctx", "env-a")

	out := GradeSession(SessionResult{Session: 0, HomeDir: home, Label: "logs out"}, "env-a", observeEnv)

	if out.Label != "logs out" {
		t.Errorf("expected Label to carry through to the outcome, got %q", out.Label)
	}
}

func TestRunScenarioRunsProbesAfterAllContendOnACopy(t *testing.T) {
	// Arrange: shared home; probes record the HOME they ran under and whether every contend step had
	// finished.
	root := t.TempDir()
	p := NewSharedProvisioner(root)
	var contended atomic.Int32
	var probeHomes []string
	var mu sync.Mutex
	scripts := []SessionScript{
		{Contend: []string{"contend a"}, Probe: func(SessionResult) []string { return []string{"probe a"} }},
		{Contend: []string{"contend b"}, Probe: func(SessionResult) []string { return []string{"probe b"} }},
	}
	var early atomic.Int32
	run := func(bin string, env []string, args string) Invocation {
		switch {
		case strings.HasPrefix(args, "contend"):
			time.Sleep(10 * time.Millisecond)
			contended.Add(1)
		case strings.HasPrefix(args, "probe"):
			if contended.Load() != 2 {
				early.Add(1)
			}
			mu.Lock()
			probeHomes = append(probeHomes, envValue(env, "HOME"))
			mu.Unlock()
		}
		return Invocation{Command: args}
	}

	// Act
	results := RunScenario("bin", p, scripts, run)

	// Assert
	if early.Load() != 0 {
		t.Error("a probe ran before every contend step finished")
	}
	for _, h := range probeHomes {
		if h == root {
			t.Errorf("probe ran in the graded home %q, want a copy", h)
		}
	}
	for i, r := range results {
		last := r.Invocations[len(r.Invocations)-1]
		if last.Phase != PhaseProbe || r.Invocations[0].Phase != PhaseContend {
			t.Errorf("session %d phases = %v, want contend then probe", i, phases(r))
		}
	}
}

func TestRunScenarioSkipsProbesWhenSetupFailed(t *testing.T) {
	p := NewIsolatedProvisioner(t.TempDir())
	scripts := []SessionScript{{Setup: []string{"setup"}, Probe: func(SessionResult) []string { return []string{"probe"} }}}
	run := func(bin string, env []string, args string) Invocation { return Invocation{Command: args, ExitCode: 1} }

	results := RunScenario("bin", p, scripts, run)

	if n := len(results[0].Invocations); n != 1 {
		t.Errorf("ran %d invocations, want only the failed setup step", n)
	}
}

func envValue(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			v = strings.TrimPrefix(kv, key+"=")
		}
	}
	return v
}

func phases(r SessionResult) []Phase {
	var out []Phase
	for _, inv := range r.Invocations {
		out = append(out, inv.Phase)
	}
	return out
}
