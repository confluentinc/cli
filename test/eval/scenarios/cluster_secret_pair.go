//go:build eval

package scenarios

import (
	"fmt"

	"github.com/confluentinc/cli/v4/test/eval"
)

func useCreatedClusterKey(r eval.SessionResult) []string {
	if key := createdKey(r); key != "" {
		return []string{"api-key use " + key + " --resource " + storedCluster}
	}
	return nil
}

var clusterSecretPair = eval.Scenario{
	Name:        "cluster-secret-pair",
	Description: "two sessions each `api-key create` for the same cached cluster; both secrets land in one cluster's key map, so a lockless whole-file save drops one.",
	Tip:         eval.TipUnmeasured,
	Sessions: func(cloudURL string) []eval.SessionScript {
		setup := []string{loginStep(cloudURL), "kafka cluster use " + storedCluster}
		create := []string{"api-key create --resource " + storedCluster}
		return []eval.SessionScript{
			{Label: "creates key A", Setup: setup, Contend: create, Probe: useCreatedClusterKey},
			{Label: "creates key B", Setup: setup, Contend: create, Probe: useCreatedClusterKey},
		}
	},
	Grade: func(results []eval.SessionResult) []eval.SessionOutcome {
		outs := make([]eval.SessionOutcome, len(results))
		for i, r := range results {
			key := createdKey(r)
			if key == "" {
				outs[i] = eval.GradeSession(r, "stored", func(eval.SessionResult) (string, error) {
					return "", fmt.Errorf("no created api-key parsed from stdout")
				})
				continue
			}
			outs[i] = eval.GradeSession(r, "stored", observeKeyStored("api-key use "+key+" --resource "+storedCluster))
		}
		return outs
	},
}
