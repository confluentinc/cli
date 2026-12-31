//go:build eval

package scenarios

import "github.com/confluentinc/cli/v4/test/eval"

var secretVsSelection = eval.Scenario{
	Name:        "secret-vs-selection",
	Description: "one session runs `api-key store` for a cluster while another runs `kafka cluster use`; the stored secret and the selection live side by side, so a whole-file save drops one.",
	Tip:         eval.TipFixed,
	Sessions: func(cloudURL string) []eval.SessionScript {
		return []eval.SessionScript{
			{Label: "stores a cluster secret", Setup: []string{eval.LoginCmd(cloudURL)}, Contend: []string{eval.StoreStoredKeyCmd}, Probe: probes(eval.UseStoredKeyCmd)},
			// lkc-123 because the mock's cluster list only shows is_current for the clusters it lists
			{Label: "selects a cluster", Setup: []string{eval.LoginCmd(cloudURL)}, Contend: []string{"kafka cluster use lkc-123"}, Probe: probes(probeClusterList)},
		}
	},
	Grade: func(results []eval.SessionResult) []eval.SessionOutcome {
		return []eval.SessionOutcome{
			eval.GradeSession(results[0], "stored", observeKeyStored(eval.UseStoredKeyCmd)),
			eval.GradeSession(results[1], "lkc-123", observeCurrent(probeClusterList)),
		}
	},
}
