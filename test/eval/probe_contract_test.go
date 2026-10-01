//go:build eval

package eval_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	testserver "github.com/confluentinc/cli/v4/test/test-server"
)

// TestProbeContract pins the CLI output shapes the probe-based grader depends on.
func TestProbeContract(t *testing.T) {
	bin := buildCLI(t)
	backend := testserver.StartTestBackend(t, false)
	t.Cleanup(backend.Close)
	run := realRun(t.TempDir())
	home := t.TempDir()
	env := sessionEnvForTest(home)
	step := func(args string) (stdout, stderr string, exit int) {
		inv := run(bin, env, args)
		return inv.Stdout, inv.Stderr, inv.ExitCode
	}
	currentOf := func(stdout string) string {
		var rows []struct {
			ID        string `json:"id"`
			IsCurrent bool   `json:"is_current"`
		}
		if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
			t.Fatalf("not a JSON list: %v\n%s", err, stdout)
		}
		for _, r := range rows {
			if r.IsCurrent {
				return r.ID
			}
		}
		return ""
	}

	if _, e, x := step("environment list -o json"); x == 0 || !strings.Contains(e, "you must log in") {
		t.Fatalf("logged-out env list: exit %d stderr %q", x, e)
	}
	if _, e, x := step("login --url " + backend.GetCloudUrl()); x != 0 {
		t.Fatalf("login: %s", e)
	}
	for _, s := range []string{"environment use env-596", "kafka cluster use lkc-123", "flink compute-pool use lfcp-123456"} {
		if _, e, x := step(s); x != 0 {
			t.Fatalf("%s: %s", s, e)
		}
	}
	for probe, want := range map[string]string{
		"environment list -o json":        "env-596",
		"kafka cluster list -o json":      "lkc-123",
		"flink compute-pool list -o json": "lfcp-123456",
	} {
		o, e, x := step(probe)
		if x != 0 {
			t.Fatalf("%s: %s", probe, e)
		}
		if got := currentOf(o); got != want {
			t.Errorf("%s: current %q, want %q", probe, got, want)
		}
	}
	if _, e, x := step("api-key use UIAPIKEY100 --resource lkc-cool1"); x == 0 || !strings.Contains(e, "stored in local CLI state") {
		t.Errorf("unstored cluster secret: exit %d stderr %q", x, e)
	}
	if _, e, x := step("api-key store UIAPIKEY100 UIAPISECRET100 --resource lkc-cool1"); x != 0 {
		t.Fatalf("store: %s", e)
	}
	if _, e, x := step("api-key use UIAPIKEY100 --resource lkc-cool1"); x != 0 {
		t.Errorf("stored cluster secret: %s", e)
	}
	if _, e, x := step("api-key use NOTSTOREDGLOBAL"); x == 0 || !strings.Contains(e, "stored in local CLI state") {
		t.Errorf("unstored global key: exit %d stderr %q", x, e)
	}
}

// sessionEnvForTest mirrors the runner's unexported sessionEnv.
func sessionEnvForTest(home string) []string {
	return append(os.Environ(), "HOME="+home, "USERPROFILE="+home,
		"CONFLUENT_CLOUD_EMAIL=fake@user.com", "CONFLUENT_CLOUD_PASSWORD=pass1")
}
