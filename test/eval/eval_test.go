//go:build eval

package eval_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/confluentinc/cli/v4/test/eval"
	"github.com/confluentinc/cli/v4/test/eval/scenarios"
	testserver "github.com/confluentinc/cli/v4/test/test-server"
)

const evalTrials = 10

// realRun executes one confluent invocation with the given per-session env and space-split args,
// bounded by a timeout so a hung subprocess can't hang the whole eval, and captures the full
// transcript (exit code, stdout, stderr, duration) instead of collapsing it to a bare error.
func realRun(coverDir string) eval.CommandFunc {
	return func(bin string, env []string, args string) eval.Invocation {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		cmd := exec.CommandContext(ctx, bin, strings.Fields(args)...)
		// bin is built coverage-instrumented (build-for-integration-test), so it warns
		// "GOCOVERDIR not set" on stderr unless pointed somewhere; coverDir is a throwaway temp dir
		// that exists purely to silence that warning in captured transcripts. This eval's coverage is
		// intentionally NOT merged into `make coverage` - the eval package is excluded from the
		// normal suite by its `eval` build tag, so nothing else reads these coverage files.
		cmd.Env = append(append([]string{}, env...), "GOCOVERDIR="+coverDir)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		err := cmd.Run()
		inv := eval.Invocation{
			Command:    args,
			Stdout:     stdout.String(),
			Stderr:     stderr.String(),
			DurationMs: time.Since(start).Milliseconds(),
		}
		if cmd.ProcessState != nil {
			inv.ExitCode = cmd.ProcessState.ExitCode()
		}
		switch {
		case ctx.Err() != nil:
			inv.Err = "timeout: " + ctx.Err().Error()
		case cmd.ProcessState == nil && err != nil:
			inv.Err = err.Error() // spawn failure - the process never ran
			inv.ExitCode = -1     // no real exit code exists; avoid rendering a misleading "exit 0"
		case err != nil && !errors.As(err, new(*exec.ExitError)):
			inv.Err = err.Error()
		}
		return inv
	}
}

func TestEval(t *testing.T) {
	builds := evalBuilds(t)
	backend := testserver.StartTestBackend(t, false)
	t.Cleanup(backend.Close)
	cloudURL := backend.GetCloudUrl()
	run := realRun(t.TempDir())

	// preflight every build up front so a bad one fails the run before any matrix time is spent.
	for _, b := range builds {
		preflightLogin(t, b, cloudURL, run)
	}

	baseline, tip := eval.EndpointRoles(len(builds))
	report := eval.Report{GeneratedAt: time.Now().UTC().Format(time.RFC3339)}
	for bi, b := range builds {
		neutral, detail, err := eval.CalibrateRelogin(b.Bin, cloudURL, run, t.TempDir())
		if err != nil {
			t.Fatalf("build %q: re-login calibration: %v", b.Label, err)
		}
		br := eval.BuildReport{Label: b.Label, Ref: b.Ref, SHA: b.SHA, Health: eval.BuildHealth{ReloginNeutral: &neutral, ReloginDetail: detail}}
		for _, sc := range scenarios.All {
			scripts := sc.Sessions(cloudURL)
			sr := eval.ScenarioReport{Name: sc.Name, Description: sc.Description, Sessions: len(scripts), Tip: sc.Tip.String()}
			if sc.NeedsRelogin && !neutral {
				sr.Skipped = "re-login is not neutral on this build: " + detail
				br.Scenarios = append(br.Scenarios, sr)
				continue
			}
			var cells []eval.CellReport
			for _, cell := range []struct {
				name string
				make func(root string) eval.Provisioner
			}{{eval.CellShared, eval.NewSharedProvisioner}, {eval.CellIsolated, eval.NewIsolatedProvisioner}} {
				var trials []eval.TrialResult
				for trial := 0; trial < evalTrials; trial++ {
					p := cell.make(t.TempDir())
					results := eval.RunScenario(b.Bin, p, scripts, run)
					trials = append(trials, eval.GradeTrial(trial, results, sc.Grade))
				}
				m := eval.Aggregate(trials)
				cells = append(cells, eval.CellReport{Name: cell.name, Metrics: m, Trials: trials})
			}
			shared, _ := eval.FindCell(cells, eval.CellShared)
			isolated, _ := eval.FindCell(cells, eval.CellIsolated)
			violations := eval.AssertIsolatedClean(isolated.Metrics)
			if bi == baseline {
				violations = append(violations, eval.AssertSharedDamaged(shared.Metrics)...)
			}
			if bi == tip {
				violations = append(violations, eval.AssertTip(sc.Tip, shared.Metrics)...)
			}
			for _, v := range violations {
				t.Errorf("build %q scenario %q: %s", b.Label, sc.Name, v)
			}
			sr.Trials, sr.Cells = evalTrials, cells
			br.Scenarios = append(br.Scenarios, sr)
		}
		report.Builds = append(report.Builds, br)
	}

	t.Log("\n" + report.Summary())
	writeReport(t, report, "report.json", filepath.Join(repoRootFromTest(t), "test", "eval", "results"))
}

// evalBuilds returns EVAL_BUILDS annotated from the buildrefs manifest, or the current checkout as
// a single build.
func evalBuilds(t *testing.T) []eval.Build {
	t.Helper()
	spec := os.Getenv("EVAL_BUILDS")
	if spec == "" {
		root := repoRootFromTest(t)
		return []eval.Build{{Label: gitShortSHA(root), Bin: buildCLI(t), SHA: gitShortSHA(root)}}
	}
	builds, err := eval.ParseBuilds(spec)
	if err != nil {
		t.Fatal(err)
	}
	m, err := eval.ReadManifest(filepath.Join(repoRootFromTest(t), "test", "bin", "eval", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m.Annotate(builds)
}

// fataler is the slice of testing.TB that preflight needs, so a test can observe the failure.
type fataler interface {
	Helper()
	TempDir() string
	Fatalf(format string, args ...any)
}

// preflightLogin fails fast when a build can't log in to the mock, which almost always means it
// isn't a build-for-integration-test (isTest) binary.
func preflightLogin(t *testing.T, b eval.Build, cloudURL string, run eval.CommandFunc) {
	t.Helper()
	preflightLoginTB(t, b, cloudURL, run)
}

func preflightLoginTB(tb fataler, b eval.Build, cloudURL string, run eval.CommandFunc) {
	tb.Helper()
	home := tb.TempDir()
	inv := run(b.Bin, eval.SessionEnv(home), eval.LoginCmd(cloudURL))
	if inv.Failed() {
		tb.Fatalf("build %q: login against the mock failed; is it a `make build-for-integration-test` binary?\n%s", b.Label, inv.Stderr)
	}
}

func buildCLI(t *testing.T) string {
	t.Helper()
	// build-for-integration-test runs from the repo root and emits test/bin/confluent.
	repoRoot := repoRootFromTest(t)
	target := "build-for-integration-test"
	if runtime.GOOS == "windows" {
		target += "-windows"
	}
	cmd := exec.Command("make", target)
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make %s failed: %v\n%s", target, err, out)
	}
	bin := filepath.Join(repoRoot, "test", "bin", "confluent")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("built binary missing at %s: %v", bin, err)
	}
	return bin
}

// gitShortSHA resolves the current checkout's short SHA to label the default single-build run.
// Falls back to "unknown" rather than failing the eval over a missing SHA.
func gitShortSHA(repoRoot string) string {
	cmd := exec.Command("git", "rev-parse", "--short", "HEAD")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func repoRootFromTest(t *testing.T) string {
	t.Helper()
	// tests run from test/eval/, so the repo root is two levels up.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

// writeReport writes the JSON under results/ and the HTML into htmlDir. TestStateChecks passes its
// own names and subdirectory so it never overwrites TestEval's report.json and index.html.
func writeReport(t *testing.T, r eval.Report, jsonName, htmlDir string) {
	t.Helper()
	dir := filepath.Join(repoRootFromTest(t), "test", "eval", "results")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteJSON(filepath.Join(dir, jsonName)); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteHTMLReport(htmlDir); err != nil {
		t.Fatal(err)
	}
}

// fatalRecorder records Fatalf instead of stopping the test.
type fatalRecorder struct {
	*testing.T
	msg string
}

func (f *fatalRecorder) Fatalf(format string, args ...any) {
	f.msg = fmt.Sprintf(format, args...)
}

func TestPreflightRejectsABinaryThatCannotLogIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake binary")
	}
	fake := filepath.Join(t.TempDir(), "confluent")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho 'Error: mds login failed' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ft := &fatalRecorder{T: t}

	preflightLoginTB(ft, eval.Build{Label: "plain-build", Bin: fake}, "http://127.0.0.1:1", realRun(t.TempDir()))

	if !strings.Contains(ft.msg, `build "plain-build"`) {
		t.Errorf("preflight message = %q, want it to name the build", ft.msg)
	}
}
