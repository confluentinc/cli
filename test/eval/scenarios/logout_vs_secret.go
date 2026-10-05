//go:build eval

package scenarios

import "github.com/confluentinc/cli/v4/test/eval"

var logoutVsSecret = eval.Scenario{
	Name:         "logout-vs-secret",
	Description:  "one session runs `logout` while another runs `api-key store`; a concurrent logout must not be resurrected and must not silently drop the stored secret (a clean \"must log in\" refusal is fine).",
	Tip:          eval.TipFixed,
	NeedsRelogin: true,
	Sessions: func(cloudURL string) []eval.SessionScript {
		return []eval.SessionScript{
			{Label: "logs out", Setup: []string{loginStep(cloudURL)}, Contend: []string{"logout"}, Probe: probes(probeEnvList)},
			{Label: "stores a cluster secret", Setup: []string{loginStep(cloudURL)}, Contend: []string{"api-key store " + storedKey + " " + storedSecret + " --resource " + storedCluster}, Probe: probes(loginStep(cloudURL), useStoredKey)},
		}
	},
	Grade: func(results []eval.SessionResult) []eval.SessionOutcome {
		storer := results[1]
		storeOut := eval.SessionOutcome{Session: storer.Session, Label: storer.Label, Intent: "stored", Observed: "refused: logged out", Verdict: eval.VerdictOK, Invocations: storer.Invocations}
		if !eval.RefusedForLogout(storer) {
			storeOut = eval.GradeSession(storer, "stored", observeKeyStored(useStoredKey))
		}
		return []eval.SessionOutcome{
			eval.GradeSession(results[0], "logged out", observeCurrent(probeEnvList)),
			storeOut,
		}
	},
}
