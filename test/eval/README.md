# CLI Agent Eval Harness

The eval harness measures the impact of state isolation on CLI robustness under concurrent multi-agent usage. It compares CLI builds (the current tree, or a stack of git refs) to show which state-corruption failures each build still has when sessions share one `~/.confluent/` configuration directory, and that isolating each session's home removes them.

## What It Proves

In multi-agent scenarios where concurrent sessions share one home directory, a last-writer-wins race on shared state causes damage: collisions (an agent intends one outcome - e.g. active environment `env-596` - but reads another written by a concurrent peer), lost updates (one session's write silently overwrites another's, including stored API-key secrets), and torn-write config corruption. Isolation - giving each session its own home directory - eliminates these failure modes. In this README, `shared` means every session uses the same `HOME`, and `isolated` means each session gets its own `HOME`.

Eight scenarios exercise this, each defined in its own file under `scenarios/` and collected in the `scenarios.All` registry. Each one declares a **tip expectation**: what its `shared` cell should show on the last build in a run (the stack tip). `fixed` means every shared trial must be clean, `still broken` means the shared cell must still show damage (only isolation fixes it), and `unmeasured` (the zero value) only reports.

Concurrent scenarios (two or three sessions released together):

- **environment-crosstalk** (tip: still broken) - two logged-in sessions racing `environment use` over the active environment.
- **selection-cross-field** (tip: fixed) - two sessions set different `current_*` fields (`kafka cluster use` vs `flink compute-pool use`) on one shared context.
- **crud-lost-update** (tip: fixed) - two sessions each `api-key create --resource global`; a lockless whole-file save drops one.
- **auth-race** (tip: still broken) - one session keeps working while another `logout`s on the shared context.
- **mixed-workload** (tip: still broken) - three sessions doing unrelated real work (select an env; create an api-key; use a cluster then log out) on one shared context.
- **secret-vs-selection** (tip: fixed) - one session `api-key store`s a cluster secret while another runs `kafka cluster use`.
- **cluster-secret-pair** (tip: fixed) - two sessions each `api-key create` for the same cached cluster, so both secrets land in one cluster's key map.
- **logout-vs-secret** (tip: fixed) - one session `logout`s while another runs `api-key store`; a clean "must log in" refusal is acceptable, a dropped or resurrected state is not. Needs re-login calibration (see below).

Single-session state checks (`TestStateChecks`, not concurrent) audit one build at a time:

- **Write audit** - which files each read-style command (`environment list`, `kafka cluster describe`, `api-key use`, and so on) changes in a fresh logged-in home, next to a few commands that are expected to write.
- **Stale-cache check** - whether a stored cluster secret survives a refresh of an aged cluster cache, with a no-aging control run alongside.

Scope: the CLI is exercised against the mock backend with coverage-instrumented `isTest` builds, on macOS and Linux (see "Known Limits"). "No damage" means no damage in 10 trials per cell; it is a measured rate, not a proof of absence.

## How to Run

Single build (the current checkout, built with `make build-for-integration-test`):

```bash
go test -tags eval ./test/eval/... -run 'TestEval|TestStateChecks'
```

Build matrix (one binary per git ref, compared side by side). `buildrefs` builds each `label=ref` from a `git archive` extraction (the checkout is untouched), writes `test/bin/eval/<label>/confluent` plus `test/bin/eval/manifest.json`, and prints a ready-to-use `EVAL_BUILDS="label=/abs/path,..."` line. Labels must match `[A-Za-z0-9._-]+` and must not be `.`, `..` or `manifest.json`. The first build is the baseline and the last is the tip. The `label=ref` pairs below are this stack's branch names; substitute your own refs. Paste the printed line as the prefix of the test command:

```bash
go run ./test/eval/buildrefs main=main 1627=djs/channel-state-dir 1621=djs/config-write-safety \
  split-1=djs/split-1-cache-store split-2=djs/split-2-secret-store split-3=djs/split-3-config-store split-4=djs/split-4-migration
<printed EVAL_BUILDS line> go test -tags eval ./test/eval/ -run 'TestEval|TestStateChecks' -count=1 -v
```

Note: in single-build mode `TestEval` builds the checkout first. In matrix mode it builds nothing, and it preflights every build up front (a `login --url` against the mock), so a binary that isn't a `build-for-integration-test` build fails the run before any matrix time is spent.

`TestEval` then:

1. Starts a mock Confluent Cloud backend on a fixed port
2. For each build, runs a re-login calibration, then for each scenario runs both the `shared` and `isolated` provisioners across 10 trials
3. Each trial runs every session's `Setup` steps one session at a time, so shared-home setup can't race, then releases all sessions together to run their `Contend` steps (the racing writes), so any damage comes from the measured writes
4. Runs each session's `Probe` commands, grades the session (see "How Grading Works"), and applies the endpoint assertions: `AssertIsolatedClean` on every build, `AssertSharedDamaged` on the baseline, and `AssertTip` (which maps `AssertSharedClean` or `AssertSharedDamaged` from the scenario's tip expectation) on the tip. Middle builds are report-only for the shared cell. A single-build run is a baseline with no tip, so a single-build run on a checkout that already isolates state fails the shared-damaged assertion; use the matrix with an unfixed baseline for comparisons
5. Writes `test/eval/results/report.json` plus an HTML report under `test/eval/results/` (see "Reading the Report"). `TestEval` reports violations with `t.Errorf`, so a red run still writes `report.json` and the HTML; look there for the failing cell. Only a preflight or calibration failure (`t.Fatalf`) produces no report

`TestStateChecks` runs the write audit and stale-cache check per build and writes `test/eval/results/health.json` and `test/eval/results/health/`, so it never overwrites `TestEval`'s report. It also asserts that on the baseline the stale-cache check reports "wiped" with a surviving control.

`TestProbeContract` (run it by name; it always uses the current checkout's build, not `EVAL_BUILDS`) pins the CLI output shapes the probes depend on, so a drift in `-o json` output or error text fails there instead of grading as damage.

Note that `-run TestEval` also matches the compile smoke test `TestEvalHarnessTagCompiles`.

## Running Against Another Build

Set `EVAL_BUILDS` to a comma-separated `label=/path/to/confluent` list instead of building the current checkout. Labels must be unique, and each binary must exist. Every binary must be a `build-for-integration-test` build (coverage-instrumented, `isTest=true`): a plain `make build` binary routes `login --url` to on-prem and won't take the mock backend's cloud path, which the preflight catches.

If `test/bin/eval/manifest.json` exists (written by `buildrefs`), each label's ref and commit SHA are read from it and shown in the report. Without a manifest the builds still run, unlabeled by ref. `buildrefs` deletes the manifest before it starts, so a failed run never leaves a manifest that describes binaries from an earlier one. Without `EVAL_BUILDS`, the single build is labeled with the checkout's short `HEAD` SHA.

## Why Behind the `eval` Build Tag

The harness is excluded from `make test` and runs only with `-tags eval` because:

- The mock backend (`test/test-server`) binds a fixed port and requires a `*testing.T`, so it cannot run as a standalone binary or alongside `make integration-test`
- Concurrent sessions writing to shared files create race conditions that are only observable under genuine concurrency, not in isolation
- These scenarios are specialized proofs that don't belong in the general test suite; they graduate to CI only once the real agent layer lands

Two pieces differ. The `buildrefs` helper has no build tag, so its tests run in the normal suite (they skip when `git`, `tar` or `sh` is missing). The statecheck files are tagged `eval && !windows` (see "Known Limits").

## How Grading Works

Each scenario session runs in three phases: **Setup** (serial, one session at a time), **Contend** (all sessions released together; the racing writes), then **Probe**. Probes are read-only-looking CLI commands that observe the session's final state; they run serially after all contention.

- **Probes run on a copy of the home.** `CopyHome` copies the session's home to a temp dir and the probes run there, so a probe that writes (as some reads do) never changes the state being graded. The copy is removed afterwards.
- **No state files are parsed.** The harness never reads `config.json`, `contexts.json`, or any other on-disk file to decide an outcome. It asks the CLI what it sees, so grading follows whatever file layout a build uses and a store-format change can't be misread as damage.
- **Classifier.** Every CLI failure exits 1, so `Classify` maps an invocation to a `Signal` using the exit code and stable stderr substrings:

  | Signal            | Meaning                                           | Matched by                                                  |
  | ----------------- | ------------------------------------------------- | ----------------------------------------------------------- |
  | `ok`              | the command succeeded                             | exit 0                                                      |
  | `corrupt`         | the config could not be read                      | `unable to read configuration file`, `corrupted CLI config` |
  | `logged out`      | the session has no login                          | `you must log in`                                           |
  | `missing`         | a stored secret is not in local state             | `stored in local CLI state`                                 |
  | `unknown failure` | anything else, including a spawn error or timeout | (fallback)                                                  |

  Corruption is matched first because a corrupt config can also fail the login check. Anything unrecognized is `unknown failure`, so a mock outage or a bad probe never reads as an observation.

- **Verdict ladder.** `GradeSession` applies `error` > `corruption` > `collision` > `ok`. A failed Setup or Contend step is an `error`. Then all probes are scanned (so the verdict doesn't depend on probe order): any `unknown failure` probe is an `error`, otherwise any `corrupt` probe is `corruption`. Then the scenario's `observe` function turns the probes into a value, and the session is `ok` when that equals its intent, else `collision`. An `observe` that can't interpret its probes returns an error, which grades as `error`, never as an empty `ok`.
- **Re-login calibration.** `logout-vs-secret` re-logs in to observe a stored secret. `CalibrateRelogin` first checks, on an uncontended home, that logout + login leaves a stored secret in place. Only a clean sequence ending in `missing` makes the build "not neutral", and scenarios marked `NeedsRelogin` are then skipped on that build (shown as `n/m` with the reason). A calibration step that fails any other way is a harness error that fails `TestEval`, so a broken mock can't pass as a skipped scenario.
- **Logout refusals.** A session whose workload was refused with a "must log in" error because a concurrent logout landed first (`RefusedForLogout`) is acceptable in `logout-vs-secret`, not a harness error.

## Adding a Scenario

1. Create `scenarios/<name>.go` defining an unexported `eval.Scenario` var, and append it to `All`
   in `scenarios/scenarios.go` (the order there is the report order).
2. `Sessions` returns one `eval.SessionScript` per concurrent session. Put login and any
   preconditions in `Setup`, and only the racing writes in `Contend`: setup runs one session at a
   time, so a write in `Setup` never races at all.
3. Add a `Probe` to each session: a function returning the CLI commands that observe the state the
   session cares about (for example `probes(probeEnvList)`, or `keyProbe` for a created api-key).
   Probes run on a home copy, so they may write.
4. `Grade` returns one `eval.GradeSession(result, intent, observe)` per session. Pick an `observe`
   helper from `scenarios.go`: `observeCurrent(prefix)` reads the `is_current` row of a `... list -o json` probe, and
   `observeKeyStored(useCmd)` reads an `api-key use` probe. Both return an error rather than an empty
   value when the probe result isn't one they handle, so a parsing miss shows up as `error`, not a false pass.
   Use a cluster id the mock lists (such as `lkc-123`) when the probe is a `kafka cluster list`, since
   `is_current` is only reported for listed clusters.
5. Set `Tip` to `eval.TipFixed` or `eval.TipStillBroken` once the tip's behavior is known; the
   default (`TipUnmeasured`) only reports. Set `NeedsRelogin: true` if a probe re-logs in.
6. Check every command exists and works against the mock backend's Cloud path before relying on
   it, then run the eval: a new scenario must be damaged under `shared` on the baseline and clean
   under `isolated` on every build.

## Reading the Report

`TestEval` writes `test/eval/results/report.json` and a multi-page, theme-aware HTML report
(follows the OS light/dark preference, no JavaScript). Start at `test/eval/results/index.html`; the matrix's shared column shows damage per build:

- `test/eval/results/index.html` - the **matrix**: one row per scenario, one column per build, each cell the shared
  cell's "clean runs" (N of total trials where every session graded ok). Each row also shows
  its tip expectation. A legend explains the badges: `clean` and `damaged` color the cell;
  on the tip column only, `REGRESSION` means a scenario expected fixed is damaged, `known` means a
  still-broken scenario is damaged as expected, `unexpected pass` means a still-broken scenario came
  out clean (update the expectation), and `no expectation` marks an unmeasured one; `n/m` means
  not measured (skipped or not run on that build); `iso!` flags a cell whose isolated control
  was not clean, which is a harness problem rather than a build finding. Below the matrix, each build has a collapsible section with its
  per-scenario table (sessions x trials, shared and isolated clean runs, and a plain-text summary of
  the shared damage).
- `test/eval/results/<build>--<scenario>.html` per build and scenario (both names run through the same slugify
  rule as the links) - the full cell-summary table plus the `<details>` drill-down: trial -> session
  -> invocation, with each invocation's phase, stdout and stderr.
- `test/eval/results/health/index.html` and `health.json` - the `TestStateChecks` report, with the Build health table and stale-cache result filled in.

**Build health** (only in `test/eval/results/health/index.html`, written by `TestStateChecks`) lists each audited command with its kind (`expected writer` or `suspect`) and the files it wrote. A suspect that wrote any
file is marked, and a command that exited nonzero is marked too, so a failed command that wrote nothing never reads as a clean measurement. The stale-cache line shows `survives`, `wiped`, `aging n/a` or
`error`, with the no-aging control's outcome. A control that did not survive makes the result `error`
("not attributable to staleness"), so a wipe is only reported when aging caused it.

**Captured transcripts:** each invocation's full stdout/stderr is captured verbatim into both
`report.json` and the HTML pages. That's safe today - the eval only runs against the mock backend,
`test/eval/results/` is gitignored, and this harness doesn't run in CI - but before pointing it at a
live backend (a later phase) or archiving `results/` as a CI artifact, add redaction of any auth
material from captured output first.

The JSON nests builds, scenarios, cells, trials and sessions, so a collision or corruption can be
traced back to the exact invocation that caused it (abridged):

```json
{
  "generated_at": "2026-09-16T00:00:00Z",
  "builds": [
    {
      "label": "main",
      "ref": "main",
      "sha": "a1b2c3d",
      "health": {
        "relogin_neutral": true,
        "audit": [],
        "stale_cache": {}
      },
      "scenarios": [
        {
          "name": "environment-crosstalk",
          "description": "...",
          "sessions": 2,
          "trials": 10,
          "tip": "still broken",
          "cells": [
            {
              "name": "shared",
              "metrics": {
                "trials": 10,
                "collision_rate": 0.5,
                "corruption_rate": 0,
                "error_rate": 0,
                "pass_caret_k": 0
              },
              "trials": [
                {
                  "trial": 0,
                  "all_passed": false,
                  "sessions": [
                    {
                      "session": 1,
                      "intent": "env-595",
                      "observed": "env-596",
                      "verdict": "collision",
                      "detail": "observed \"env-596\", intended \"env-595\" (clobbered by a concurrent session)",
                      "invocations": [
                        {
                          "command": "environment use env-595",
                          "exit_code": 0,
                          "phase": "contend"
                        },
                        {
                          "command": "environment list -o json",
                          "exit_code": 0,
                          "phase": "probe"
                        }
                      ]
                    }
                  ]
                }
              ]
            }
          ]
        }
      ]
    }
  ]
}
```

A scenario skipped on a build carries a `skipped` reason and no cells.

**Metrics (per cell):**

- **trials:** number of concurrent trials (independent test runs) in the cell
- **collision_rate:** fraction of sessions whose observed state didn't match what they intended (intended != observed) - e.g. the wrong active environment, a dropped api-key, or a lost selection, depending on the scenario
- **corruption_rate:** fraction of sessions where a probe reported unreadable config (e.g., torn write)
- **error_rate:** fraction of sessions where a `confluent` invocation itself failed (nonzero exit, timeout, or spawn error) or a probe could not be interpreted - graded separately from collisions so a broken run isn't miscounted as state damage. `AssertSharedDamaged` checks collision/corruption rates only: an error-only shared run does not prove crosstalk was demonstrated, so it fails the eval rather than passing by coincidence
- **pass_caret_k (pass^k):** fraction of trials where _every_ session graded "ok". The HTML report calls this "clean runs" and shows it as "N / total" - same number, plainer name; the glossary on the index page notes the pass^k formalism.

**Per-session verdicts** (in priority order - the first that applies wins): `error`, `corruption`, `collision`, `ok`. Each session's `detail` explains the verdict in plain text, and `invocations` carries the full transcript (command, phase, exit code, stdout, stderr, duration) for that session's run.

Each "session" within a trial represents one concurrent agent's home directory. Each "trial" is a full concurrent run under one provisioner. Rates are aggregated across all trials in a cell.

## Known Limits

- **mixed-workload under logout:** the key session's `api-key use` probe reads "logged out" under
  shared-mode logout, so it can't separate a dropped key from the logout. The scenario is
  `still broken` by design.
- **`isTest` builds:** some builds skip the update-check and feature-flag cache writes in `isTest`
  mode, so on those builds the write audit can't see those writers. Builds that do write them show
  the cache files in the Build health table.
- **State directory:** builds stacked on the channel-state-dir layer write under a channel-suffixed state directory
  (for example `.confluent-dev/`) instead of `.confluent/`. The harness never hardcodes either one (it copies and snapshots whole
  homes and grades through the CLI).
- **Write audit:** a read command that writes state isn't necessarily a `FindCluster` call.
  `kafka cluster describe` writes `config.json` but doesn't call `FindCluster`.
- **Stale-cache check:** the trigger is the `api-key use` probe itself (a command that looks the cluster up in the local cache, via `FindCluster`),
  run on a home whose `last_update` timestamps were backdated. A no-aging control must survive for
  "wiped" to count.
- **Windows:** the statecheck files are `eval && !windows`, and `buildrefs` needs `tar` and `git`.
  Windows (DPAPI) secret storage is not measured.
- **Port:** the mock binds `127.0.0.1:1024`, so don't run two evals at once.

## Snapshots

Older single-build reports saved under `results/` may use an earlier JSON schema; nothing reads them.

## Designed-for Growth

The harness varies along three independent dimensions: **build** (a git ref built into a binary), **provisioner** (`shared` or `isolated` homes) and **scenario**. Future work: provider-specific isolation strategies as agent layers land, a real headless agent layer (`claude -p` + `PostToolUse` hook), and live-CCloud smoke tests.

## Architecture

- `provisioner.go`: `Provisioner` interface - each session gets a HOME dir via `HomeDir(session int)`
- `scenario.go`: `Invocation` (one captured `confluent` run, tagged with its `Phase`), `SessionScript` (a session's `Setup`/`Contend` steps, its `Probe` function, and its descriptive `Label`), `RunScenario` runs setup serially, then every session's `Contend` steps concurrently from a shared start, then each session's probes on a home copy, and returns each session's captured `Invocations` in order, `Scenario` the contract every scenario implements (workload, grading, `Tip`, `NeedsRelogin`)
- `probe.go`: the `Signal` classifier (`Classify`), `CurrentID` (the `is_current` row of a list probe), `ProbeOf`, and `RefusedForLogout`
- `homecopy.go`: `CopyHome`, a faithful recursive copy used to run probes without touching graded state
- `metrics.go`: `GradeSession(r, intent, observe)` grades one session into a `Verdict` with a `Detail` (`observe` interprets the probes and is the only scenario-specific part); `GradeTrial` grades a trial's sessions; `Aggregate` rolls graded trials into `CellMetrics`; `TipExpectation`, `EndpointRoles`, and the endpoint assertions `AssertIsolatedClean`, `AssertSharedDamaged`, `AssertSharedClean` and `AssertTip`
- `builds.go`: `Build`, `ParseBuilds` (`EVAL_BUILDS`), and `Manifest` (ref and SHA per label, written by `buildrefs`)
- `calibrate.go`: `CalibrateRelogin`, the per-build check that logout + login preserves a stored secret
- `statecheck.go` (`eval && !windows`): the write-audit helpers `SnapshotHome` and `ChangedFiles`, and `AgeLastUpdate`, which backdates `last_update` keys so cached entries read as stale
- `report.go`: `Report`/`BuildReport`/`ScenarioReport`/`CellReport` nested types, `BuildHealth` (re-login calibration, write audit, stale-cache result), `WriteJSON`, `WriteHTMLReport` (renders the embedded `templates/*.tmpl` set into `index.html` + one page per build and scenario), `Matrix()` and its cell helpers, `Summary()` and `HealthSummary()` for human-readable output. Template helpers: `slugify`, `pageName`, `codeify` (renders backtick-delimited spans as `<code>`, HTML-escaping everything else first), `cleanRuns`/`sharedDamage`, `cellByName`.
- `templates/`: the committed HTML/CSS source - `styles.tmpl` (shared theme-aware CSS, light + `prefers-color-scheme: dark`), `index.tmpl` (matrix, legend, per-build tables, Build health), `scenario.tmpl` (per-scenario drill-down, including each session's role label and phase). Parsed once via `embed.FS` at package init; a malformed template fails at import time.
- `scenarios/`: package `scenarios`, one file per scenario (e.g. `auth_race.go`) plus `scenarios.go`, which holds the `All` registry and the helpers scenarios share (`loginStep`, the probe constants, `probes`, `observeCurrent`, `observeKeyStored`, `createdKey`, `keyProbe`)
- `buildrefs/`: `go run ./test/eval/buildrefs label=ref ...` builds one `isTest` binary per ref into `test/bin/eval/<label>/` and writes the manifest
- `eval_test.go`: `TestEval`, the flagship end-to-end eval, looping over builds x `scenarios.All` x provisioners x `evalTrials`; `realRun` captures each invocation's full transcript. It lives in the external `eval_test` package because `scenarios` imports `eval`, so an in-package test importing `scenarios` would be an import cycle
- `state_checks_test.go` (`eval && !windows`): `TestStateChecks`, the per-build write audit and stale-cache check
- `probe_contract_test.go`: `TestProbeContract`, the live contract for the probe commands against the mock
- `*_test.go`: unit tests for each module (scenario, provisioner, metrics, report, builds, probe, homecopy, calibrate, statecheck, scenarios)

All files carry `//go:build eval` (or `eval && !windows`) except the two `doc.go` files and `buildrefs/`.
