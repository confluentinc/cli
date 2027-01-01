package internal

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	ccloudv1 "github.com/confluentinc/ccloud-sdk-go-v1-public"

	pcmd "github.com/confluentinc/cli/v4/pkg/cmd"
	"github.com/confluentinc/cli/v4/pkg/config"
	"github.com/confluentinc/cli/v4/pkg/usage"
	pversion "github.com/confluentinc/cli/v4/pkg/version"
	testserver "github.com/confluentinc/cli/v4/test/test-server"
)

var (
	regularOrgContextState   = &config.ContextState{Auth: &config.AuthConfig{Organization: testserver.RegularOrg}}
	suspendedOrgContextState = func(eventType ccloudv1.SuspensionEventType) *config.ContextState {
		return &config.ContextState{Auth: &config.AuthConfig{Organization: testserver.SuspendedOrg(eventType)}}
	}
)

func TestHelp_NoContext(t *testing.T) {
	cfg := new(config.Config)

	out, err := runWithConfig(cfg)
	require.NoError(t, err)

	commands := []string{
		"cloud-signup", "completion", "context", "help", "kafka", "local", "login", "logout", "secret", "update",
		"version",
	}
	if runtime.GOOS == "windows" {
		commands = slices.DeleteFunc(commands, func(s string) bool { return s == "local" })
	}

	for _, command := range commands {
		require.Contains(t, out, command)
	}
}

func TestHelp_CloudSuspendedOrg(t *testing.T) {
	cfg := &config.Config{
		Contexts: map[string]*config.Context{"cloud": {
			PlatformName: "confluent.cloud",
			State:        suspendedOrgContextState(ccloudv1.SuspensionEventType_SUSPENSION_EVENT_CUSTOMER_INITIATED_ORG_DEACTIVATION),
		}},
		CurrentContext: "cloud",
	}

	out, err := runWithConfig(cfg)
	require.NoError(t, err)

	commands := []string{
		"cloud-signup", "completion", "context", "help", "kafka", "local", "login", "logout", "prompt", "shell", "update", "version",
	}
	if runtime.GOOS == "windows" {
		commands = slices.DeleteFunc(commands, func(s string) bool { return s == "local" })
	}

	for _, command := range commands {
		require.Contains(t, out, command)
	}
}

func TestHelp_CloudEndOfFreeTrialSuspendedOrg(t *testing.T) {
	cfg := &config.Config{
		Contexts: map[string]*config.Context{"cloud": {
			PlatformName: "confluent.cloud",
			State:        suspendedOrgContextState(ccloudv1.SuspensionEventType_SUSPENSION_EVENT_END_OF_FREE_TRIAL),
		}},
		CurrentContext: "cloud",
	}

	out, err := runWithConfig(cfg)
	require.NoError(t, err)

	// Note that users can still run `confluent billing payment update` or `confluent billing promo add` if their organization is suspended
	// but only due to end of free trial
	commands := []string{
		"billing", "cloud-signup", "completion", "context", "help", "kafka", "local", "login", "logout", "prompt", "shell", "update", "version",
	}
	if runtime.GOOS == "windows" {
		commands = slices.DeleteFunc(commands, func(s string) bool { return s == "local" })
	}

	for _, command := range commands {
		require.Contains(t, out, command)
	}

	// check that some top level cloud commands are not included (each of these top level command corresponds to a
	// different run requirement)
	cloudCommands := []string{"api-key", "audit-log", "cluster", "connect", "service-quota"}
	for _, command := range cloudCommands {
		require.NotContains(t, out, command)
	}

	cmd := NewConfluentCommand(cfg)

	out, err = pcmd.ExecuteCommand(cmd, "billing", "payment", "--help")
	require.NoError(t, err)
	require.Contains(t, out, "update")
	require.Contains(t, out, "describe")

	out, err = pcmd.ExecuteCommand(cmd, "billing", "promo", "--help")
	require.NoError(t, err)
	require.Contains(t, out, "add")
	require.Contains(t, out, "list")

	out, err = pcmd.ExecuteCommand(cmd, "billing", "--help")
	require.NoError(t, err)
	require.NotContains(t, out, "cost")
	require.NotContains(t, out, "price")
}

func TestHelp_Cloud(t *testing.T) {
	cfg := &config.Config{
		Contexts: map[string]*config.Context{"cloud": {
			PlatformName: "confluent.cloud",
			State:        regularOrgContextState,
		}},
		CurrentContext: "cloud",
	}

	out, err := runWithConfig(cfg)
	require.NoError(t, err)

	commands := []string{
		"ai", "api-key", "audit-log", "billing", "cloud-signup", "completion", "context", "connect", "environment", "help",
		"iam", "kafka", "ksql", "login", "logout", "prompt", "schema-registry", "shell", "update", "version",
	}

	for _, command := range commands {
		require.Contains(t, out, command)
	}

	cmd := NewConfluentCommand(cfg)

	out, err = pcmd.ExecuteCommand(cmd, "billing", "--help")
	require.NoError(t, err)
	require.Contains(t, out, "cost")
	require.Contains(t, out, "payment")
	require.Contains(t, out, "price")
	require.Contains(t, out, "promo")
}

func TestHelp_CloudWithAPIKey(t *testing.T) {
	cfg := &config.Config{
		Contexts: map[string]*config.Context{
			"cloud-with-api-key": {
				PlatformName: "confluent.cloud",
				Credential:   &config.Credential{CredentialType: config.APIKey},
				State:        regularOrgContextState,
			},
		},
		CurrentContext: "cloud-with-api-key",
	}

	out, err := runWithConfig(cfg)
	require.NoError(t, err)

	commands := []string{
		"audit-log", "billing", "cloud-signup", "completion", "context", "help", "kafka", "login", "logout", "update",
		"version",
	}

	for _, command := range commands {
		require.Contains(t, out, command)
	}

	cmd := NewConfluentCommand(cfg)

	out, err = pcmd.ExecuteCommand(cmd, "billing", "--help")
	require.NoError(t, err)
	require.Contains(t, out, "payment")
	require.Contains(t, out, "promo")
	require.NotContains(t, out, "cost")
	require.NotContains(t, out, "price")
}

func TestHelp_OnPrem(t *testing.T) {
	cfg := &config.Config{
		Contexts:       map[string]*config.Context{"on-prem": {PlatformName: "https://example.com"}},
		CurrentContext: "on-prem",
	}

	out, err := runWithConfig(cfg)
	require.NoError(t, err)

	commands := []string{
		"audit-log", "cloud-signup", "cluster", "completion", "context", "connect", "help", "iam", "kafka", "ksql",
		"local", "login", "logout", "schema-registry", "secret", "update", "version",
	}
	if runtime.GOOS == "windows" {
		commands = slices.DeleteFunc(commands, func(s string) bool { return s == "local" })
	}

	for _, command := range commands {
		require.Contains(t, out, command)
	}
}

// TestCliTfgenMarkers verifies that the cli-tfgen marker comments are present
// in command.go, client.go, test/test-server/ccloudv2_router.go, and
// cmd/lint/main.go. These markers are used by cli-terraform-generator's merge
// mode (--cli-dir) to insert generated code at the correct locations. Import
// markers are not needed — imports are inserted via Go AST-aware addImport()
// to avoid breaking gci/goimports linters.
func TestCliTfgenMarkers(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)

	// command.go marker
	commandGoPath := filepath.Join(filepath.Dir(thisFile), "command.go")
	commandContent, err := os.ReadFile(commandGoPath)
	require.NoError(t, err)
	commandText := string(commandContent)

	require.True(t, strings.Contains(commandText, "// cli-tfgen:cli-commands"),
		"command.go is missing required marker %q (needed by cli-terraform-generator --cli-dir)", "// cli-tfgen:cli-commands")

	// client.go markers
	clientGoPath := filepath.Join(filepath.Dir(thisFile), "..", "pkg", "ccloudv2", "client.go")
	clientContent, err := os.ReadFile(clientGoPath)
	require.NoError(t, err)
	clientText := string(clientContent)

	for _, marker := range []string{
		"// cli-tfgen:cli-client-fields",
		"// cli-tfgen:cli-client-init",
	} {
		require.True(t, strings.Contains(clientText, marker),
			"client.go is missing required marker %q (needed by cli-terraform-generator --cli-dir)", marker)
	}

	// cmd/lint/main.go markers
	lintGoPath := filepath.Join(filepath.Dir(thisFile), "..", "cmd", "lint", "main.go")
	lintContent, err := os.ReadFile(lintGoPath)
	require.NoError(t, err)
	lintText := string(lintContent)

	for _, marker := range []string{
		"// cli-tfgen:lint-properNouns",
		"// cli-tfgen:lint-vocabWords",
	} {
		require.True(t, strings.Contains(lintText, marker),
			"cmd/lint/main.go is missing required marker %q (needed by cli-terraform-generator --cli-dir)", marker)
	}

	// test/test-server/ccloudv2_router.go marker
	routerGoPath := filepath.Join(filepath.Dir(thisFile), "..", "test", "test-server", "ccloudv2_router.go")
	routerContent, err := os.ReadFile(routerGoPath)
	require.NoError(t, err)
	routerText := string(routerContent)

	require.True(t, strings.Contains(routerText, "// cli-tfgen:cli-api-routes"),
		"test/test-server/ccloudv2_router.go is missing required marker %q (needed by cli-terraform-generator --cli-dir)", "// cli-tfgen:cli-api-routes")
}

func runWithConfig(cfg *config.Config) (string, error) {
	cfg.IsTest = true
	cfg.Version = new(pversion.Version)

	cmd := NewConfluentCommand(cfg)
	return pcmd.ExecuteCommand(cmd, "help")
}

func TestCollectFailedCommand(t *testing.T) {
	newRoot := func(u *usage.Usage) *cobra.Command {
		root := &cobra.Command{Use: "confluent"}
		group := &cobra.Command{Use: "kafka"}
		group.AddCommand(&cobra.Command{
			Use:  "list",
			RunE: func(*cobra.Command, []string) error { return fmt.Errorf("ran out of retries") },
		})
		group.AddCommand(&cobra.Command{Use: "describe", RunE: func(*cobra.Command, []string) error { return nil }})
		root.AddCommand(group)
		root.PersistentPostRun = u.Collect
		root.SilenceErrors, root.SilenceUsage = true, true
		return root
	}

	tests := []struct {
		name    string
		args    []string
		wantErr bool
		want    string // "" when no command is collected
	}{
		{"a failed command is collected", []string{"kafka", "list"}, true, "confluent kafka list"},
		{"a successful command is collected once, by PersistentPostRun", []string{"kafka", "describe"}, false, "confluent kafka describe"},
		{"an unknown subcommand of a group is not", []string{"kafka", "bogus"}, false, ""},
		{"an unknown top-level command is not", []string{"bogus"}, true, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			u := usage.New("v4.0.0")
			root := newRoot(u)
			root.SetArgs(test.args)

			executed, err := root.ExecuteC()
			require.Equal(t, test.wantErr, err != nil)
			collectFailedCommand(u, executed)

			if test.want == "" {
				require.Nil(t, u.Command)
				return
			}
			require.NotNil(t, u.Command)
			require.Equal(t, test.want, *u.Command)
		})
	}
}
