//go:build eval && !windows

package eval_test

import (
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

	report := eval.Report{GeneratedAt: time.Now().UTC().Format(time.RFC3339)}
	for _, b := range builds {
		preflightLogin(t, b, cloudURL, run)
		br := eval.BuildReport{Label: b.Label, Ref: b.Ref, SHA: b.SHA}
		for _, ac := range auditCommands {
			br.Health.Audit = append(br.Health.Audit, auditOne(t, b, cloudURL, run, ac.Cmd, ac.Expected))
		}
		report.Builds = append(report.Builds, br)
	}

	t.Log("\n" + report.HealthSummary())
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
	return eval.AuditRow{Command: cmd, Expected: expected, ExitCode: inv.ExitCode, Changed: eval.ChangedFiles(before, after)}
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
