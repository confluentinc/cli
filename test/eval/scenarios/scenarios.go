//go:build eval

package scenarios

import (
	"fmt"
	"regexp"

	"github.com/confluentinc/cli/v4/test/eval"
)

// All is the eval matrix's scenario registry, in report order.
var All = []eval.Scenario{
	environmentCrosstalk,
	selectionCrossField,
	crudLostUpdate,
	authRace,
	mixedWorkload,
	secretVsSelection,
	clusterSecretPair,
	logoutVsSecret,
}

const (
	envA = "env-596"
	envB = "env-595"
)

// loginStep builds the login command for the mock backend URL, so the "--url" format string is not
// restated across scenario closures.
func loginStep(cloudURL string) string {
	return "login --url " + cloudURL
}

const (
	probeEnvList     = "environment list -o json"
	probeClusterList = "kafka cluster list -o json"
	probePoolList    = "flink compute-pool list -o json"
)

// probes returns a fixed probe list for a session.
func probes(cmds ...string) func(eval.SessionResult) []string {
	return func(eval.SessionResult) []string { return cmds }
}

// observeCurrent reads the current resource id from a list probe, or "logged out".
func observeCurrent(prefix string) func(eval.SessionResult) (string, error) {
	return func(r eval.SessionResult) (string, error) {
		inv, ok := eval.ProbeOf(r, prefix)
		if !ok {
			return "", fmt.Errorf("probe %q did not run", prefix)
		}
		switch eval.Classify(inv) {
		case eval.SignalOK:
			return eval.CurrentID(inv.Stdout)
		case eval.SignalLoggedOut:
			return "logged out", nil
		}
		return "", fmt.Errorf("probe %q: unexpected result %q", prefix, eval.Classify(inv))
	}
}

// observeKeyStored reports whether an `api-key use` probe found the key's secret stored locally.
func observeKeyStored(useCmd string) func(eval.SessionResult) (string, error) {
	return func(r eval.SessionResult) (string, error) {
		inv, ok := eval.ProbeOf(r, useCmd)
		if !ok {
			return "", fmt.Errorf("probe %q did not run", useCmd)
		}
		switch eval.Classify(inv) {
		case eval.SignalOK:
			return "stored", nil
		case eval.SignalMissing:
			return "missing", nil
		case eval.SignalLoggedOut:
			return "logged out", nil
		}
		return "", fmt.Errorf("probe %q: unexpected result %q", useCmd, eval.Classify(inv))
	}
}

var apiKeyPattern = regexp.MustCompile(`MYKEY[0-9]+`)

// createdKey extracts the mock-assigned key id this session's `api-key create` printed.
func createdKey(r eval.SessionResult) string {
	for _, inv := range r.Invocations {
		if m := apiKeyPattern.FindString(inv.Stdout); m != "" {
			return m
		}
	}
	return ""
}

// keyProbeOn probes the session's own created key, with suffix (e.g. " --resource lkc-1") appended
// to the `api-key use`; with no parsed key there is nothing to probe.
func keyProbeOn(r eval.SessionResult, suffix string) []string {
	if key := createdKey(r); key != "" {
		return []string{"api-key use " + key + suffix}
	}
	return nil
}

func keyProbe(r eval.SessionResult) []string { return keyProbeOn(r, "") }

// gradeKeyStored grades a key-creating session. A key that never parsed from stdout is an error, so
// a stdout-format change can't mask a dropped key as OK.
func gradeKeyStoredOn(r eval.SessionResult, suffix string) eval.SessionOutcome {
	key := createdKey(r)
	if key == "" {
		return eval.GradeSession(r, "stored", func(eval.SessionResult) (string, error) {
			return "", fmt.Errorf("no created api-key parsed from stdout")
		})
	}
	return eval.GradeSession(r, "stored", observeKeyStored("api-key use "+key+suffix))
}

func gradeKeyStored(r eval.SessionResult) eval.SessionOutcome { return gradeKeyStoredOn(r, "") }
