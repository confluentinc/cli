//go:build eval

package scenarios

import "github.com/confluentinc/cli/v4/test/eval"

var authRace = eval.Scenario{
	Name:        "auth-race",
	Description: "one session keeps working (`environment use`) while another `logout`s on the shared context; the logout can clobber the first session's auth, or be resurrected by it.",
	Tip:         eval.TipStillBroken,
	Sessions: func(cloudURL string) []eval.SessionScript {
		return []eval.SessionScript{
			{Label: "stays logged in, selects env", Setup: []string{eval.LoginCmd(cloudURL)}, Contend: []string{"environment use " + envA}, Probe: probes(probeEnvList)},
			{Label: "logs out", Setup: []string{eval.LoginCmd(cloudURL)}, Contend: []string{"logout"}, Probe: probes(probeEnvList)},
		}
	},
	Grade: func(results []eval.SessionResult) []eval.SessionOutcome {
		return []eval.SessionOutcome{
			eval.GradeSession(results[0], envA, observeCurrent(probeEnvList)),
			eval.GradeSession(results[1], "logged out", observeCurrent(probeEnvList)),
		}
	},
}
