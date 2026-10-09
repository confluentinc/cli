//go:build eval

package scenarios

import "github.com/confluentinc/cli/v4/test/eval"

const clusterKeySuffix = " --resource " + eval.StoredCluster

func useCreatedClusterKey(r eval.SessionResult) []string { return keyProbeOn(r, clusterKeySuffix) }

var clusterSecretPair = eval.Scenario{
	Name:        "cluster-secret-pair",
	Description: "two sessions each `api-key create` for the same cached cluster; both secrets land in one cluster's key map, so a lockless whole-file save drops one.",
	Tip:         eval.TipUnmeasured,
	Sessions: func(cloudURL string) []eval.SessionScript {
		setup := []string{loginStep(cloudURL), "kafka cluster use " + eval.StoredCluster}
		create := []string{"api-key create" + clusterKeySuffix}
		return []eval.SessionScript{
			{Label: "creates key A", Setup: setup, Contend: create, Probe: useCreatedClusterKey},
			{Label: "creates key B", Setup: setup, Contend: create, Probe: useCreatedClusterKey},
		}
	},
	Grade: func(results []eval.SessionResult) []eval.SessionOutcome {
		outs := make([]eval.SessionOutcome, len(results))
		for i, r := range results {
			outs[i] = gradeKeyStoredOn(r, clusterKeySuffix)
		}
		return outs
	},
}
