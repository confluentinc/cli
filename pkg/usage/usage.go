package usage

import (
	"runtime"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	cliv1 "github.com/confluentinc/ccloud-sdk-go-v2/cli/v1"

	"github.com/confluentinc/cli/v4/pkg/agentdetect"
	"github.com/confluentinc/cli/v4/pkg/ccloudv2"
	"github.com/confluentinc/cli/v4/pkg/httpclient"
	"github.com/confluentinc/cli/v4/pkg/log"
)

type Usage cliv1.CliV1Usage

func New(version string) *Usage {
	return &Usage{
		Os:      cliv1.PtrString(runtime.GOOS),
		Arch:    cliv1.PtrString(runtime.GOARCH),
		Version: cliv1.PtrString(version),
	}
}

// Collect is a post-run function that collects the command name and flag names. The error boolean is collected later.
func (u *Usage) Collect(cmd *cobra.Command, _ []string) {
	u.Command = cliv1.PtrString(cmd.CommandPath())

	var flags []string
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		if flag.Changed {
			flags = append(flags, flag.Name)
		}
	})
	u.Flags = &flags
}

// CollectAgentDetect runs agent detection and assigns the results onto this
// Usage's agent-detect fields.
func (u *Usage) CollectAgentDetect() {
	defer func() {
		if r := recover(); r != nil {
			// Log only the panic's type, not its value: a panic surfacing from deep in a
			// dependency (e.g. gopsutil) could carry a raw process path or arg as its message.
			log.CliLogger.Tracef("agent detection panicked: %T", r)
		}
	}()

	attrs := agentdetect.Detect(agentdetect.Options{}).Attributes()

	u.AgentEnvVars = optionalStrings(attrs.AgentEnvVars)
	u.AgentProc = attrs.AgentProc
	u.AgentArgv = attrs.AgentArgv
	u.IdeHost = attrs.IDEHost
	u.Interactive = optionalString(attrs.Interactive)
	u.ChainShape = optionalString(attrs.ChainShape)
	u.CmdWrappers = optionalStrings(attrs.CmdWrappers)
	u.CiProviders = optionalStrings(attrs.CiProviders)
	u.AgentTables = optionalString(attrs.Tables)
}

// takeRetries is a variable so tests can supply retries without making requests.
var takeRetries = httpclient.TakeRetries

// CollectRetries assigns a summary of how the Confluent Cloud API requests made since the last report were
// retried. Nothing is set when no request was retried, as from CLI versions that predate these fields.
func (u *Usage) CollectRetries() {
	retries := takeRetries()
	if retries.Count > 0 {
		u.RetryCount = cliv1.PtrInt32(int32(retries.Count))
	}
	if retries.Exhausted {
		u.RetriesExhausted = cliv1.PtrBool(true)
	}
	if retries.RetryAfterTooLong {
		u.RetryAfterTooLong = cliv1.PtrBool(true)
	}
	// The status is 0 when the reported request got no response, so it's set along with the endpoint.
	if retries.Endpoint != "" {
		u.RetryStatusCode = cliv1.PtrInt32(int32(retries.StatusCode))
		u.RetryEndpoint = cliv1.PtrString(retries.Endpoint)
	}
}

// optionalString and optionalStrings force an unset value to a nil pointer, never a pointer
// to an empty value. Unlike Flags (always sent, even empty), an empty agent-detect field
// means detection produced nothing, which is a meaningfully different signal from "ran and
// found zero" — so these are omitted from the wire rather than sent empty.
func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optionalStrings(s []string) *[]string {
	if len(s) == 0 {
		return nil
	}
	return &s
}

// Report sends usage data to cc-cli-usage-service.
func (u *Usage) Report(client *ccloudv2.Client) {
	if err := client.CreateCliUsage(cliv1.CliV1Usage(*u)); err != nil {
		log.CliLogger.Warnf("Failed to report CLI usage: %v", err)
	}
}
