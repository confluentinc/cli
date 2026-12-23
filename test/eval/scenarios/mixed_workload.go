//go:build eval

package scenarios

import "github.com/confluentinc/cli/v4/test/eval"

var mixedWorkload = eval.Scenario{
	Name:        "mixed-workload",
	Description: "three sessions doing unrelated real work on one shared context (select an env; create an api-key; use a cluster then log out); under shared state one session's work clobbers another's.",
	Tip:         eval.TipStillBroken,
	Sessions: func(cloudURL string) []eval.SessionScript {
		return []eval.SessionScript{
			{Label: "selects an environment", Setup: []string{eval.LoginCmd(cloudURL)}, Contend: []string{"environment use " + envA}, Probe: probes(probeEnvList)},
			{Label: "creates an api-key", Setup: []string{eval.LoginCmd(cloudURL)}, Contend: []string{"api-key create --resource global"}, Probe: keyProbe},
			{Label: "uses a cluster then logs out", Setup: []string{eval.LoginCmd(cloudURL), "environment use " + envA}, Contend: []string{"kafka cluster use lkc-123", "logout"}, Probe: probes(probeEnvList)},
		}
	},
	Grade: func(results []eval.SessionResult) []eval.SessionOutcome {
		return []eval.SessionOutcome{
			eval.GradeSession(results[0], envA, observeCurrent(probeEnvList)),
			gradeKeyStored(results[1]),
			eval.GradeSession(results[2], "logged out", observeCurrent(probeEnvList)),
		}
	},
}
