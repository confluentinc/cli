//go:build eval

package eval

import (
	"os"
	"strings"
	"sync"

	pauth "github.com/confluentinc/cli/v4/pkg/auth"
)

// Phase is the part of a session's script an invocation belongs to.
type Phase string

const (
	PhaseSetup   Phase = "setup"
	PhaseContend Phase = "contend"
	PhaseProbe   Phase = "probe"
)

// Invocation is one captured `confluent` subprocess run.
type Invocation struct {
	Command    string `json:"command"` // args only, e.g. "environment use env-596" (never the bin path)
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMs int64  `json:"duration_ms"`
	Err        string `json:"err,omitempty"` // non-exec failure (timeout, spawn error)
	Phase      Phase  `json:"phase"`
}

// Failed reports whether the invocation should halt the session (nonzero exit or a non-exec error).
func (i Invocation) Failed() bool {
	return i.ExitCode != 0 || i.Err != ""
}

type CommandFunc func(bin string, env []string, args string) Invocation

type SessionResult struct {
	Session     int
	HomeDir     string
	Label       string       // descriptive role, carried from the script's SessionScript.Label
	Invocations []Invocation // in run order
	ProbeHome   string       // the copy dir probes ran in; removed after the run, kept for the report
}

// SessionScript is one concurrent session's ordered workload. Setup steps establish the session's
// starting state; then all sessions release together and run their Contend steps, so the contended
// writes overlap. A login step already carries "--url <cloudURL>".
type SessionScript struct {
	Label   string
	Setup   []string
	Contend []string
	// Probe returns the commands that observe this session's final state. They run serially after
	// all contention, against a copy of the session's home, so they may write.
	Probe func(r SessionResult) []string
}

// RunScenario runs every session's Setup steps one session at a time, then releases all sessions
// together to run their Contend steps. Serial setup keeps shared-home logins and selections from
// racing, so any damage comes from the measured Contend steps; isolated cells follow the same
// schedule so the home directory is the only difference between cells. A session halts on its first
// failed Setup or Contend step; one that fails in Setup runs no Contend steps and no probes. After
// all sessions finish, each session's Probe commands run serially against a copy of its home, so
// the graded on-disk state is never written.
func RunScenario(bin string, p Provisioner, scripts []SessionScript, run CommandFunc) []SessionResult {
	results := make([]SessionResult, len(scripts))
	setupOK := make([]bool, len(scripts))
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i, sc := range scripts {
		home := p.HomeDir(i)
		results[i] = SessionResult{Session: i, HomeDir: home, Label: sc.Label}
		env := sessionEnv(home)
		if !runSteps(bin, env, PhaseSetup, sc.Setup, run, &results[i], true) {
			continue
		}
		setupOK[i] = true
		wg.Add(1)
		go func(i int, sc SessionScript) {
			defer wg.Done()
			<-release // barrier: all sessions run Contend together, after every Setup
			runSteps(bin, env, PhaseContend, sc.Contend, run, &results[i], true)
		}(i, sc)
	}
	close(release)
	wg.Wait()

	for i, sc := range scripts {
		if !setupOK[i] || sc.Probe == nil {
			continue
		}
		runProbes(bin, sc.Probe(results[i]), run, &results[i])
	}
	return results
}

// runProbes copies the session's home and runs every probe there; probes don't halt on failure
// because a failed probe is an observation.
func runProbes(bin string, probes []string, run CommandFunc, result *SessionResult) {
	dir, err := os.MkdirTemp("", "eval-probe-*")
	if err != nil {
		result.Invocations = append(result.Invocations, Invocation{Phase: PhaseProbe, Command: "copy home", ExitCode: -1, Err: err.Error()})
		return
	}
	defer os.RemoveAll(dir)
	if err := CopyHome(result.HomeDir, dir); err != nil {
		result.Invocations = append(result.Invocations, Invocation{Phase: PhaseProbe, Command: "copy home", ExitCode: -1, Err: err.Error()})
		return
	}
	result.ProbeHome = dir
	runSteps(bin, sessionEnv(dir), PhaseProbe, probes, run, result, false)
}

// runSteps runs steps in order, tagging each with phase; with haltOnFailure it stops at the first
// failed step and reports whether all passed.
func runSteps(bin string, env []string, phase Phase, steps []string, run CommandFunc, result *SessionResult, haltOnFailure bool) bool {
	ok := true
	for _, step := range steps {
		inv := run(bin, env, step)
		inv.Phase = phase
		result.Invocations = append(result.Invocations, inv)
		if inv.Failed() {
			ok = false
			if haltOnFailure {
				return false
			}
		}
	}
	return ok
}

// sessionEnv builds the per-subprocess environment: the base environment with HOME/USERPROFILE
// overridden to the session's dir and mock credentials injected. Never mutates the global process
// env, so concurrent sessions stay isolated.
func sessionEnv(home string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		if strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "USERPROFILE=") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		// appended last so they win over any inherited values: os/exec keeps the last duplicate key.
		"HOME="+home,
		"USERPROFILE="+home,
		pauth.ConfluentCloudEmail+"=fake@user.com",
		pauth.ConfluentCloudPassword+"=pass1",
	)
	return out
}

// Scenario is one row in the eval matrix: a concurrent workload plus how to grade it.
type Scenario struct {
	Name        string
	Description string
	Sessions    func(cloudURL string) []SessionScript
	Grade       func(results []SessionResult) []SessionOutcome
	// Tip is what the shared cell should show on the stack tip; the zero value only reports.
	Tip TipExpectation
	// NeedsRelogin marks scenarios whose probes re-login to observe secrets; they are skipped on
	// builds whose re-login calibration fails.
	NeedsRelogin bool
}
