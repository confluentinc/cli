//go:build eval

package scenarios

import (
	"testing"

	"github.com/confluentinc/cli/v4/test/eval"
)

func probe(cmd, stdout, stderr string, exit int) eval.Invocation {
	return eval.Invocation{Phase: eval.PhaseProbe, Command: cmd, Stdout: stdout, Stderr: stderr, ExitCode: exit}
}

const loggedOutStderr = "Error: you must log in to Confluent Cloud to use this command"

func TestLoginStepCarriesURL(t *testing.T) {
	if got := loginStep("http://127.0.0.1:9000"); got != "login --url http://127.0.0.1:9000" {
		t.Errorf("loginStep built %q", got)
	}
}

func TestObserveCurrent(t *testing.T) {
	selected := eval.SessionResult{Invocations: []eval.Invocation{probe(probeEnvList, `[{"id":"env-596","is_current":true}]`, "", 0)}}
	loggedOut := eval.SessionResult{Invocations: []eval.Invocation{probe(probeEnvList, "", loggedOutStderr, 1)}}

	got, err := observeCurrent(probeEnvList)(selected)
	if err != nil || got != "env-596" {
		t.Errorf("selected = %q, %v", got, err)
	}
	got, err = observeCurrent(probeEnvList)(loggedOut)
	if err != nil || got != "logged out" {
		t.Errorf("logged out = %q, %v", got, err)
	}
	if _, err := observeCurrent(probeEnvList)(eval.SessionResult{}); err == nil {
		t.Error("expected an error when the probe never ran")
	}
}

func TestObserveKeyStored(t *testing.T) {
	use := "api-key use K --resource lkc-cool1"
	cases := map[string]eval.Invocation{
		"stored":     probe(use, "", "", 0),
		"missing":    probe(use, "", `Error: no API secret for API key "K" of resource "lkc-cool1" stored in local CLI state`, 1),
		"logged out": probe(use, "", loggedOutStderr, 1),
	}
	for want, inv := range cases {
		got, err := observeKeyStored(use)(eval.SessionResult{Invocations: []eval.Invocation{inv}})

		if err != nil || got != want {
			t.Errorf("%s: got %q, %v", want, got, err)
		}
	}
}

func TestAuthRaceWorkerLoggedOutIsNotOK(t *testing.T) {
	worker := eval.SessionResult{Session: 0, Invocations: []eval.Invocation{probe(probeEnvList, "", loggedOutStderr, 1)}}
	leaver := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{probe(probeEnvList, "", loggedOutStderr, 1)}}

	outs := authRace.Grade([]eval.SessionResult{worker, leaver})

	if outs[0].Verdict == eval.VerdictOK {
		t.Errorf("worker lost its login; want non-ok, got %s", outs[0].Verdict)
	}
	if outs[1].Verdict != eval.VerdictOK {
		t.Errorf("logout session ended logged out; want ok, got %s (%s)", outs[1].Verdict, outs[1].Detail)
	}
}

func TestMixedWorkloadEnvSessionLoggedOutIsNotOK(t *testing.T) {
	const useKey = "api-key use MYKEY1"
	envSession := eval.SessionResult{Session: 0, Invocations: []eval.Invocation{probe(probeEnvList, "", loggedOutStderr, 1)}}
	keySession := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{
		{Phase: eval.PhaseContend, Command: "api-key create --resource global", Stdout: "API Key: MYKEY1\n"},
		probe(useKey, "", "", 0),
	}}
	leaver := eval.SessionResult{Session: 2, Invocations: []eval.Invocation{probe(probeEnvList, "", loggedOutStderr, 1)}}

	outs := mixedWorkload.Grade([]eval.SessionResult{envSession, keySession, leaver})

	if outs[0].Verdict == eval.VerdictOK {
		t.Errorf("env session lost its login; want non-ok, got %s", outs[0].Verdict)
	}
	if outs[1].Verdict != eval.VerdictOK {
		t.Errorf("key session kept its key; want ok, got %s (%s)", outs[1].Verdict, outs[1].Detail)
	}
	if outs[2].Verdict != eval.VerdictOK {
		t.Errorf("logout session ended logged out; want ok, got %s (%s)", outs[2].Verdict, outs[2].Detail)
	}
}

func TestSelectionCrossFieldGradesFromClusterAndPoolLists(t *testing.T) {
	cluster := eval.SessionResult{Session: 0, Invocations: []eval.Invocation{probe(probeClusterList, `[{"id":"lkc-123","is_current":true}]`, "", 0)}}
	pool := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{probe(probePoolList, `[{"id":"lfcp-123456","is_current":false}]`, "", 0)}}

	outs := selectionCrossField.Grade([]eval.SessionResult{cluster, pool})

	if outs[0].Verdict != eval.VerdictOK {
		t.Errorf("cluster selection kept; want ok, got %s (%s)", outs[0].Verdict, outs[0].Detail)
	}
	if outs[1].Verdict != eval.VerdictCollision {
		t.Errorf("pool selection dropped; want collision, got %s (%s)", outs[1].Verdict, outs[1].Detail)
	}
}

func TestCreatedKeyParsesStdout(t *testing.T) {
	r := eval.SessionResult{Invocations: []eval.Invocation{
		{Command: "login --url x"},
		{Command: "api-key create --resource global", Stdout: "It may take a couple of minutes...\nAPI Key: MYKEY2\nAPI Secret: MYSECRET2\n"},
	}}
	if got := createdKey(r); got != "MYKEY2" {
		t.Errorf("parsed %q", got)
	}
}

func TestKeyProbeUsesCreatedKey(t *testing.T) {
	created := eval.SessionResult{Invocations: []eval.Invocation{{Command: "api-key create --resource global", Stdout: "API Key: MYKEY3\n"}}}

	got := keyProbe(created)

	if len(got) != 1 || got[0] != "api-key use MYKEY3" {
		t.Errorf("keyProbe = %v", got)
	}
	if got := keyProbe(eval.SessionResult{}); got != nil {
		t.Errorf("no created key should probe nothing, got %v", got)
	}
}

func TestCrudEmptyKeyIsNotSilentlyOK(t *testing.T) {
	r := eval.SessionResult{Invocations: []eval.Invocation{{Phase: eval.PhaseContend, Command: "api-key create --resource global", Stdout: "no key here"}}}

	outs := crudLostUpdate.Grade([]eval.SessionResult{r, r})

	if outs[0].Verdict == eval.VerdictOK {
		t.Fatalf("an unparsed key must not grade ok; got %s", outs[0].Verdict)
	}
}

const (
	useStored  = "api-key use UIAPIKEY100 --resource lkc-cool1"
	missingErr = `Error: no API secret for API key "UIAPIKEY100" of resource "lkc-cool1" stored in local CLI state`
)

func TestLogoutVsSecretGrading(t *testing.T) {
	leaver := eval.SessionResult{Session: 0, Invocations: []eval.Invocation{probe(probeEnvList, "", loggedOutStderr, 1)}}
	resurrected := eval.SessionResult{Session: 0, Invocations: []eval.Invocation{probe(probeEnvList, `[{"id":"env-596","is_current":true}]`, "", 0)}}
	stored := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{probe("login --url", "", "", 0), probe(useStored, "", "", 0)}}
	refused := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{{Phase: eval.PhaseContend, Command: "api-key store", ExitCode: 1, Stderr: loggedOutStderr}}}
	lost := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{probe("login --url", "", "", 0), probe(useStored, "", missingErr, 1)}}
	storeBroke := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{{Phase: eval.PhaseContend, Command: "api-key store", ExitCode: 1, Stderr: "Error: mock unavailable"}}}

	tests := []struct {
		name       string
		results    []eval.SessionResult
		wantLeaver eval.Verdict
		wantStorer eval.Verdict
	}{
		{"logout won, secret kept", []eval.SessionResult{leaver, stored}, eval.VerdictOK, eval.VerdictOK},
		{"store cleanly refused", []eval.SessionResult{leaver, refused}, eval.VerdictOK, eval.VerdictOK},
		{"login resurrected", []eval.SessionResult{resurrected, stored}, eval.VerdictCollision, eval.VerdictOK},
		{"secret silently lost", []eval.SessionResult{leaver, lost}, eval.VerdictOK, eval.VerdictCollision},
		{"store failed for another reason", []eval.SessionResult{leaver, storeBroke}, eval.VerdictOK, eval.VerdictError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			outs := logoutVsSecret.Grade(tc.results)

			if outs[0].Verdict != tc.wantLeaver || outs[1].Verdict != tc.wantStorer {
				t.Errorf("verdicts = %s (%s), %s (%s); want %s, %s", outs[0].Verdict, outs[0].Detail, outs[1].Verdict, outs[1].Detail, tc.wantLeaver, tc.wantStorer)
			}
		})
	}
}

func TestLogoutVsSecretNeedsRelogin(t *testing.T) {
	if !logoutVsSecret.NeedsRelogin {
		t.Error("logout-vs-secret probes re-login to observe the secret, so it must be skipped on non-neutral builds")
	}
}

func TestSecretVsSelectionGrading(t *testing.T) {
	kept := eval.SessionResult{Session: 0, Invocations: []eval.Invocation{probe(useStored, "", "", 0)}}
	droppedSecret := eval.SessionResult{Session: 0, Invocations: []eval.Invocation{probe(useStored, "", missingErr, 1)}}
	selected := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{probe(probeClusterList, `[{"id":"lkc-123","is_current":true},{"id":"lkc-456"}]`, "", 0)}}
	droppedSelection := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{probe(probeClusterList, `[{"id":"lkc-123"},{"id":"lkc-456"}]`, "", 0)}}

	clean := secretVsSelection.Grade([]eval.SessionResult{kept, selected})
	lostSecret := secretVsSelection.Grade([]eval.SessionResult{droppedSecret, selected})
	lostSelection := secretVsSelection.Grade([]eval.SessionResult{kept, droppedSelection})

	if clean[0].Verdict != eval.VerdictOK || clean[1].Verdict != eval.VerdictOK {
		t.Errorf("both kept = %s, %s; want ok, ok", clean[0].Verdict, clean[1].Verdict)
	}
	if lostSecret[0].Verdict != eval.VerdictCollision {
		t.Errorf("dropped secret = %s (%s); want collision", lostSecret[0].Verdict, lostSecret[0].Detail)
	}
	if lostSelection[1].Verdict != eval.VerdictCollision {
		t.Errorf("dropped selection = %s (%s); want collision", lostSelection[1].Verdict, lostSelection[1].Detail)
	}
}

func TestSecretVsSelectionSelectsAClusterTheMockLists(t *testing.T) {
	scripts := secretVsSelection.Sessions("http://mock")
	if len(scripts) != 2 {
		t.Fatalf("got %d sessions, want 2", len(scripts))
	}

	if got := scripts[1].Contend; len(got) != 1 || got[0] != "kafka cluster use lkc-123" {
		t.Errorf("selector contends with %v; want `kafka cluster use lkc-123` (listed by the mock's cluster list)", got)
	}
}

func TestClusterSecretPairGrading(t *testing.T) {
	create := eval.Invocation{Phase: eval.PhaseContend, Command: "api-key create --resource lkc-cool1", Stdout: "| API Key    | MYKEY7 |\n"}
	keepA := eval.SessionResult{Session: 0, Invocations: []eval.Invocation{create, probe("api-key use MYKEY7 --resource lkc-cool1", "", "", 0)}}
	lostB := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{create, probe("api-key use MYKEY7 --resource lkc-cool1", "", `no API secret for API key "MYKEY7" of resource "lkc-cool1" stored in local CLI state`, 1)}}
	unparsed := eval.SessionResult{Session: 1, Invocations: []eval.Invocation{{Phase: eval.PhaseContend, Command: "api-key create --resource lkc-cool1", Stdout: "no key"}}}

	lost := clusterSecretPair.Grade([]eval.SessionResult{keepA, lostB})
	empty := clusterSecretPair.Grade([]eval.SessionResult{keepA, unparsed})

	if lost[0].Verdict != eval.VerdictOK || lost[1].Verdict != eval.VerdictCollision {
		t.Errorf("verdicts = %s, %s; want ok, collision", lost[0].Verdict, lost[1].Verdict)
	}
	if empty[1].Verdict == eval.VerdictOK {
		t.Errorf("an unparsed key must not grade ok; got %s", empty[1].Verdict)
	}
}

func TestClusterSecretPairProbesTheCreatedClusterKey(t *testing.T) {
	scripts := clusterSecretPair.Sessions("http://mock")
	if len(scripts) != 2 {
		t.Fatalf("got %d sessions, want 2", len(scripts))
	}
	created := eval.SessionResult{Invocations: []eval.Invocation{{Command: "api-key create --resource lkc-cool1", Stdout: "API Key: MYKEY9\n"}}}

	got := scripts[0].Probe(created)

	if len(got) != 1 || got[0] != "api-key use MYKEY9 --resource lkc-cool1" {
		t.Errorf("probe = %v", got)
	}
	if got := scripts[0].Probe(eval.SessionResult{}); got != nil {
		t.Errorf("no created key should probe nothing, got %v", got)
	}
}

func TestSecretScenariosAreRegistered(t *testing.T) {
	names := map[string]bool{}
	for _, sc := range All {
		names[sc.Name] = true
	}
	for _, want := range []string{"secret-vs-selection", "cluster-secret-pair", "logout-vs-secret"} {
		if !names[want] {
			t.Errorf("scenario %q missing from All", want)
		}
	}
}
