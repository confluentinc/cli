package apikey

import (
	"fmt"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	apikeysv2 "github.com/confluentinc/ccloud-sdk-go-v2/apikeys/v2"

	pcmd "github.com/confluentinc/cli/v4/pkg/cmd"
	"github.com/confluentinc/cli/v4/pkg/config"
	"github.com/confluentinc/cli/v4/pkg/errors"
	"github.com/confluentinc/cli/v4/pkg/examples"
	"github.com/confluentinc/cli/v4/pkg/output"
	"github.com/confluentinc/cli/v4/pkg/resource"
)

type createOut struct {
	ApiKey    string `human:"API Key" serialized:"api_key"`
	ApiSecret string `human:"API Secret" serialized:"api_secret"`
	// ExpiresAt is what the server returned, so it also shows a default the server applied (an
	// organization's maximum expiration when --expires-at was omitted).
	ExpiresAt string `human:"Expires At,omitempty" serialized:"expires_at,omitempty"`
}

func (c *command) newCreateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create API keys for a given resource.",
		Long:  `Create API keys for a given resource. A resource is a Confluent product or service for which an API key can be created. Specify a Kafka cluster ID (for example, lkc-abc123) for the --resource parameter to create a Kafka cluster API key, a Schema Registry cluster ID (for example, lsrc-abc123) to create a Schema Registry API key, or a ksqlDB cluster ID (for example, lksqlc-abc123) to create a ksqlDB API key. To create a Flink region API key, specify "flink" along with the --environment and --region flags. To create a Tableflow API key, specify "tableflow", or specify "cloud" to create a Cloud resource management API key. To create a Global API key that can be used across all supported Confluent Cloud resources, specify "global".`,
		Args:  cobra.NoArgs,
		RunE:  c.create,
		Example: examples.BuildExampleString(
			examples.Example{
				Text: "Create a Cloud API key:",
				Code: "confluent api-key create --resource cloud",
			},
			examples.Example{
				Text: "Create a Global API key:",
				Code: "confluent api-key create --resource global",
			},
			examples.Example{
				Text: `Create a Flink API key for region "N. Virginia (us-east-1)":`,
				Code: "confluent api-key create --resource flink --cloud aws --region us-east-1",
			},
			examples.Example{
				Text: `Create an API key with full access to Kafka cluster "lkc-123456":`,
				Code: "confluent api-key create --resource lkc-123456",
			},
			examples.Example{
				Text: `Create an API key for Kafka cluster "lkc-123456" and service account "sa-123456":`,
				Code: "confluent api-key create --resource lkc-123456 --service-account sa-123456",
			},
			examples.Example{
				Text: `Create an API key for Schema Registry cluster "lsrc-123456":`,
				Code: "confluent api-key create --resource lsrc-123456",
			},
			examples.Example{
				Text: `Create an API key for KSQL cluster "lksqlc-123456":`,
				Code: "confluent api-key create --resource lksqlc-123456",
			},
			examples.Example{
				Text: `Create a Tableflow API key:`,
				Code: "confluent api-key create --resource tableflow",
			},
		),
	}

	c.addResourceFlag(cmd, false)
	cmd.Flags().String("description", "", "Description of API key.")
	cmd.Flags().String("expires-at", "", `Date the API key expires, in UTC (for example, "2026-12-31").`)
	pcmd.AddCloudFlag(cmd)
	pcmd.AddRegionFlagFlink(cmd, c.AuthenticatedCLICommand)
	cmd.Flags().Bool("use", false, "Use the created API key for the provided resource.")
	pcmd.AddContextFlag(cmd, c.CLICommand)
	pcmd.AddEnvironmentFlag(cmd, c.AuthenticatedCLICommand)
	pcmd.AddServiceAccountFlag(cmd, c.AuthenticatedCLICommand)
	pcmd.AddOutputFlag(cmd)

	cobra.CheckErr(cmd.MarkFlagRequired("resource"))
	cmd.MarkFlagsRequiredTogether("cloud", "region")

	return cmd
}

func (c *command) create(cmd *cobra.Command, _ []string) error {
	c.setKeyStoreIfNil()

	description, err := cmd.Flags().GetString("description")
	if err != nil {
		return err
	}

	expiresAt, err := getExpiresAt(cmd)
	if err != nil {
		return err
	}

	serviceAccount, principalId, err := c.getPrincipal(cmd)
	if err != nil {
		return err
	}

	resourceType, resourceId, _, err := c.resolveResourceId(cmd, c.V2Client)
	if err != nil {
		return err
	}

	resourceRef, err := c.buildResourceRef(cmd, resourceType, resourceId)
	if err != nil {
		return err
	}

	key := apikeysv2.IamV2ApiKey{Spec: &apikeysv2.IamV2ApiKeySpec{
		Description: apikeysv2.PtrString(description),
		Owner:       &apikeysv2.TypedGlobalObjectReference{Id: principalId},
		Resource:    *apikeysv2.NewNullableTypedEnvScopedObjectReference(resourceRef),
	}}
	if expiresAt != "" {
		key.Spec.ExpiresAt = apikeysv2.PtrString(expiresAt)
	}

	v2Key, httpResp, err := c.V2Client.CreateApiKey(key)
	if err != nil {
		return c.catchServiceAccountNotValidError(err, httpResp, resourceId, serviceAccount)
	}

	userKey := &config.APIKeyPair{
		Key:    v2Key.GetId(),
		Secret: v2Key.Spec.GetSecret(),
	}

	if output.GetFormat(cmd) == output.Human {
		output.ErrPrintln(c.Config.EnableColor, "It may take a couple of minutes for the API key to be ready.")
		output.ErrPrintln(c.Config.EnableColor, "Save the API key and secret. The secret is not retrievable later.")
	}

	table := output.NewTable(cmd)
	table.Add(&createOut{
		ApiKey:    userKey.Key,
		ApiSecret: userKey.Secret,
		ExpiresAt: v2Key.Spec.GetExpiresAt(),
	})
	if err := table.Print(); err != nil {
		return err
	}

	if err := c.storeCreatedKey(userKey, resourceType, resourceId); err != nil {
		return err
	}

	use, err := cmd.Flags().GetBool("use")
	if err != nil {
		return err
	}
	if use {
		return c.useCreatedKey(userKey.Key, resourceType, resourceId)
	}

	return nil
}

// getExpiresAt returns the --expires-at date (YYYY-MM-DD, in UTC), or "" when the flag is omitted.
//
// The key remains valid through the end of that date. When the flag is omitted, no expiration is sent and the
// server decides: the key never expires, unless the organization sets a maximum API key expiration, in which
// case the key expires at that maximum (create prints the date the server applied).
//
// An explicitly empty value (e.g. --expires-at "$UNSET_VAR") is rejected like any other invalid date, rather
// than silently creating a key that never expires; this matches the API, which rejects an empty expires_at.
func getExpiresAt(cmd *cobra.Command) (string, error) {
	expiresAt, err := cmd.Flags().GetString("expires-at")
	if err != nil {
		return "", err
	}
	if !cmd.Flags().Changed("expires-at") {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", expiresAt); err != nil {
		return "", errors.NewErrorWithSuggestions(
			fmt.Sprintf(`invalid expiration date "%s"`, expiresAt),
			"Specify the expiration date in UTC (for example, \"2026-12-31\"), or omit `--expires-at` to use the default: no expiration, or your organization's maximum expiration if it sets one.",
		)
	}
	return expiresAt, nil
}

// getPrincipal returns the service account (from the flag or the current context, possibly empty) and the
// principal ID that will own the key, which falls back to the current user when no service account is set.
func (c *command) getPrincipal(cmd *cobra.Command) (string, string, error) {
	serviceAccount, err := cmd.Flags().GetString("service-account")
	if err != nil {
		return "", "", err
	}
	if serviceAccount == "" {
		serviceAccount = c.Context.GetCurrentServiceAccount()
	}
	if serviceAccount != "" {
		return serviceAccount, serviceAccount, nil
	}

	userId, err := c.getCurrentUserId()
	if err != nil {
		return "", "", err
	}
	return serviceAccount, userId, nil
}

func (c *command) buildResourceRef(cmd *cobra.Command, resourceType, resourceId string) (*apikeysv2.TypedEnvScopedObjectReference, error) {
	resourceRef := &apikeysv2.TypedEnvScopedObjectReference{Id: resourceId}

	switch resourceType {
	case resource.Cloud:
		resourceRef.Id = resource.Cloud
	case resource.Global:
		resourceRef.Id = resource.Global
	case resource.Flink:
		environmentId, err := c.Context.EnvironmentId()
		if err != nil {
			return nil, err
		}

		cloud, err := cmd.Flags().GetString("cloud")
		if err != nil {
			return nil, err
		}

		region, err := cmd.Flags().GetString("region")
		if err != nil {
			return nil, err
		}

		if cloud == "" || region == "" {
			return nil, fmt.Errorf("must provide both `--cloud` and `--region`")
		}

		resourceRef.Id = fmt.Sprintf("%s.%s", cloud, region)
		resourceRef.Environment = &environmentId
	case resource.Tableflow:
		resourceRef.Id = resource.Tableflow
	}

	return resourceRef, nil
}

func (c *command) storeCreatedKey(userKey *config.APIKeyPair, resourceType, resourceId string) error {
	switch resourceType {
	case resource.KafkaCluster:
		if err := c.keystore.StoreAPIKey(c.V2Client, userKey, resourceId); err != nil {
			return fmt.Errorf(unableToStoreApiKeyErrorMsg, err)
		}
	case resource.Global:
		// Global keys' secrets are irretrievable after creation, so always store them locally — same
		// rationale as Kafka cluster keys. The user can still copy the printed secret if they want.
		if err := c.keystore.StoreGlobalAPIKey(userKey); err != nil {
			return fmt.Errorf(unableToStoreApiKeyErrorMsg, err)
		}
	}
	return nil
}

func (c *command) useCreatedKey(key, resourceType, resourceId string) error {
	switch resourceType {
	case resource.KafkaCluster:
		if err := c.useAPIKey(key, resourceId); err != nil {
			return errors.NewWrapErrorWithSuggestions(err, apiKeyUseFailedErrorMsg, fmt.Sprintf(apiKeyUseFailedSuggestions, key))
		}
		output.Printf(c.Config.EnableColor, useAPIKeyMsg, key)
	case resource.Global:
		if err := c.Context.SetActiveGlobalAPIKey(key); err != nil {
			return errors.NewWrapErrorWithSuggestions(err, apiKeyUseFailedErrorMsg, fmt.Sprintf(apiKeyUseFailedSuggestions, key))
		}
		if err := c.Config.Save(); err != nil {
			return err
		}
		output.Printf(c.Config.EnableColor, useGlobalAPIKeyMsg, key)
	default:
		return fmt.Errorf("`--use` set but ineffective: %s", nonKafkaNotImplementedErrorMsg)
	}
	return nil
}

func (c *command) getCurrentUserId() (string, error) {
	users, err := c.getAllUsers()
	if err != nil {
		return "", err
	}
	for _, user := range users {
		if user.GetId() == c.Context.GetUser().GetId() {
			return user.GetResourceId(), nil
		}
	}
	return "", fmt.Errorf("unable to find authenticated user")
}

// CLI-1544: Warn users if they try to create an API key with the predefined audit log Kafka cluster, but without the
// predefined audit log service account
func (c *command) catchServiceAccountNotValidError(err error, httpResp *http.Response, clusterId, serviceAccountId string) error {
	if err == nil {
		return nil
	}

	if err.Error() == "error creating api key: service account is not valid" || err.Error() == "403 Forbidden" {
		user, err := c.Client.Auth.User()
		if err != nil {
			return err
		}

		auditLog := user.GetOrganization().GetAuditLog()
		if clusterId == auditLog.GetClusterId() && serviceAccountId != auditLog.GetServiceAccountResourceId() {
			return fmt.Errorf(`API keys for audit logs (limit of 2) must be created using the predefined service account, "%s"`, auditLog.GetServiceAccountResourceId())
		}
	}

	if httpResp == nil {
		return err
	}

	return errors.CatchCCloudV2Error(err, httpResp)
}
