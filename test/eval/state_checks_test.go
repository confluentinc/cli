//go:build eval && !windows

package eval_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/confluentinc/cli/v4/test/eval"
	testserver "github.com/confluentinc/cli/v4/test/test-server"
)

// auditCommands are read-style commands; Expected marks the ones meant to write state. Some fail
// in a fresh logged-in home on purpose: a failing read that still writes state is a finding.
var auditCommands = []struct {
	Cmd      string
	Expected bool
}{
	{"environment list", false},
	{"environment describe env-596", false},
	{"kafka cluster list", false},
	{"kafka cluster describe lkc-cool1", false},
	{"kafka cluster describe", false},
	{"api-key list", false},
	{"flink compute-pool list", false},
	{"iam user list", false},
	{"api-key use UIAPIKEY100 --resource lkc-cool1", false},
	{"environment use env-596", true},
	{"kafka cluster use lkc-123", true},
}

func TestStateChecks(t *testing.T) {
	builds := evalBuilds(t)
	backend := testserver.StartTestBackend(t, false)
	t.Cleanup(backend.Close)
	cloudURL := backend.GetCloudUrl()
	run := realRun(t.TempDir())

	// preflight every build up front so a bad one fails the run before any audit time is spent.
	for _, b := range builds {
		preflightLogin(t, b, cloudURL, run)
	}

	report := eval.Report{GeneratedAt: time.Now().UTC().Format(time.RFC3339)}
	for _, b := range builds {
		br := eval.BuildReport{Label: b.Label, Ref: b.Ref, SHA: b.SHA}
		for _, ac := range auditCommands {
			br.Health.Audit = append(br.Health.Audit, auditOne(t, b, cloudURL, run, ac.Cmd, ac.Expected))
		}
		br.Health.StaleCache = staleCacheCheck(t, b, cloudURL, run)
		report.Builds = append(report.Builds, br)
	}

	t.Log("\n" + report.HealthSummary())
	for _, br := range report.Builds {
		t.Logf("build %s: stale cluster cache: %s (control %s) %s", br.Label, br.Health.StaleCache.Outcome, br.Health.StaleCache.Control, br.Health.StaleCache.Detail)
	}
	baseline, _ := eval.EndpointRoles(len(report.Builds))
	if got := report.Builds[baseline].Health.StaleCache; got.Outcome != "wiped" || got.Control != "survives" {
		t.Errorf("baseline %q: expected the stale-cache refresh to wipe the stored secret (spec reading of pkg/kafka/cluster.go) with a surviving no-aging control, got %s (control %s): %s",
			report.Builds[baseline].Label, got.Outcome, got.Control, got.Detail)
	}
	writeHealthReport(t, report)
}

// auditOne runs cmd once in a fresh logged-in home and records which files it changed.
func auditOne(t *testing.T, b eval.Build, cloudURL string, run eval.CommandFunc, cmd string, expected bool) eval.AuditRow {
	t.Helper()
	home := t.TempDir()
	env := sessionEnvForTest(home)
	if inv := run(b.Bin, env, "login --url "+cloudURL); inv.Failed() {
		t.Fatalf("build %q: login: %s", b.Label, inv.Stderr)
	}
	before, err := eval.SnapshotHome(home)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond) // mtime granularity

	inv := run(b.Bin, env, cmd)

	after, err := eval.SnapshotHome(home)
	if err != nil {
		t.Fatal(err)
	}
	exitCode := inv.ExitCode
	if inv.Failed() && exitCode == 0 {
		exitCode = -1 // a launch failure has no exit code and must never read as clean
	}
	return eval.AuditRow{Command: cmd, Expected: expected, ExitCode: exitCode, Changed: eval.ChangedFiles(before, after)}
}

// staleCacheCheck runs the stored-secret probe twice: with the cluster cache aged, and as a control
// without aging, so a wipe is only reported when staleness is what caused it.
func staleCacheCheck(t *testing.T, b eval.Build, cloudURL string, run eval.CommandFunc) eval.StaleCacheResult {
	t.Helper()
	aged := storedSecretProbe(t, b, cloudURL, run, true)
	control := storedSecretProbe(t, b, cloudURL, run, false)
	return eval.CombineStaleCache(aged, control)
}

// storedSecretProbe stores a cluster secret, optionally ages the cluster cache, then probes the
// secret on a copy. The `api-key use` probe is itself the FindCluster call that rebuilds an
// aged entry, so no separate refresh step runs.
func storedSecretProbe(t *testing.T, b eval.Build, cloudURL string, run eval.CommandFunc, age bool) eval.StaleCacheResult {
	t.Helper()
	home := t.TempDir()
	env := sessionEnvForTest(home)
	setup := []string{"login --url " + cloudURL, "kafka cluster use lkc-cool1", "api-key store UIAPIKEY100 UIAPISECRET100 --resource lkc-cool1"}
	for _, step := range setup {
		if inv := run(b.Bin, env, step); inv.Failed() {
			return eval.StaleCacheResult{Outcome: "error", Detail: fmt.Sprintf("%q: %s %s", step, inv.Err, inv.Stderr)}
		}
	}
	if age {
		n, err := eval.AgeLastUpdate(home, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
		if err != nil {
			return eval.StaleCacheResult{Outcome: "error", Detail: err.Error()}
		}
		if n == 0 {
			return eval.StaleCacheResult{Outcome: "aging n/a", Detail: "no last_update key found in this build's state"}
		}
	}
	copyDir := t.TempDir()
	if err := eval.CopyHome(home, copyDir); err != nil {
		return eval.StaleCacheResult{Outcome: "error", Detail: err.Error()}
	}

	inv := run(b.Bin, sessionEnvForTest(copyDir), "api-key use UIAPIKEY100 --resource lkc-cool1")

	switch eval.Classify(inv) {
	case eval.SignalOK:
		return eval.StaleCacheResult{Outcome: "survives"}
	case eval.SignalMissing:
		return eval.StaleCacheResult{Outcome: "wiped", Detail: "stored secret gone after a stale-cache refresh"}
	}
	return eval.StaleCacheResult{Outcome: "error", Detail: inv.Err + inv.Stderr}
}

// writeHealthReport writes into its own paths so it never overwrites TestEval's report.json and
// index.html.
func writeHealthReport(t *testing.T, r eval.Report) {
	t.Helper()
	dir := filepath.Join(repoRootFromTest(t), "test", "eval", "results")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteJSON(filepath.Join(dir, "health.json")); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteHTMLReport(filepath.Join(dir, "health")); err != nil {
		t.Fatal(err)
	}
}
