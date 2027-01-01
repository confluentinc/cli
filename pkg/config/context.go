package config

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	ccloudv1 "github.com/confluentinc/ccloud-sdk-go-v1-public"

	"github.com/confluentinc/cli/v4/pkg/auth/sso"
	"github.com/confluentinc/cli/v4/pkg/errors"
	"github.com/confluentinc/cli/v4/pkg/output"
	testserver "github.com/confluentinc/cli/v4/test/test-server"
)

// Context represents a specific CLI context.
type Context struct {
	Name                string                         `json:"name"`
	MachineName         string                         `json:"machine_name"`
	PlatformName        string                         `json:"platform"`
	CredentialName      string                         `json:"credential"`
	CurrentEnvironment  string                         `json:"current_environment,omitempty"`
	Environments        map[string]*EnvironmentContext `json:"environments,omitempty"`
	KafkaClusterContext *KafkaClusterContext           `json:"kafka_cluster_context"`
	LastOrgId           string                         `json:"last_org_id,omitempty"`
	FeatureFlags        *FeatureFlags                  `json:"feature_flags,omitempty"`
	IsMFA               bool                           `json:"is_mfa,omitempty"`
	// GlobalAPIKeys stores org-scoped (Global) API key pairs that are not tied to a single resource.
	GlobalAPIKeys map[string]*APIKeyPair `json:"global_api_keys,omitempty"`
	// ActiveGlobalAPIKey is the Global API key chosen via `confluent api-key use`; used as a fallback when no
	// resource-scoped API key is set on the active cluster.
	ActiveGlobalAPIKey string `json:"active_global_api_key,omitempty"`
	// LogsDiscoveryCache holds the log sources `confluent logs` discovered, to save repeated discovery calls.
	LogsDiscoveryCache *LogsDiscoveryCache `json:"logs_discovery,omitempty"`
	// LogsQueryState remembers the last `confluent logs fetch` query, so that `--next` can continue it. The query's
	// key already includes its CRN, so one state per context is enough.
	LogsQueryState *LogsQueryState `json:"logs_state,omitempty"`

	// Deprecated
	NetrcMachineName       string                            `json:"netrc_machine_name,omitempty"`
	SchemaRegistryClusters map[string]*SchemaRegistryCluster `json:"schema_registry_clusters,omitempty"`

	Platform   *Platform     `json:"-"`
	Credential *Credential   `json:"-"`
	State      *ContextState `json:"-"`
	Config     *Config       `json:"-"`
}

var noEnvError = "no environment found"

const noEnvSuggestions = "If the active environment was deleted, list your environments with `confluent environment list` and select one with `confluent environment use`.\nThis issue may also occur if this user has no valid role bindings. Contact an Organization Admin to create a role binding for this user."

func newContext(name string, platform *Platform, credential *Credential, kafkaClusters map[string]*KafkaClusterConfig, kafka string, kafkaEndpoint string, state *ContextState, config *Config, organizationId, environmentId string, isMFA bool) (*Context, error) {
	ctx := &Context{
		Name:               name,
		MachineName:        name,
		Platform:           platform,
		PlatformName:       platform.Name,
		Credential:         credential,
		CredentialName:     credential.Name,
		CurrentEnvironment: environmentId,
		Environments:       map[string]*EnvironmentContext{},
		State:              state,
		Config:             config,
		LastOrgId:          organizationId,
		IsMFA:              isMFA,
	}
	ctx.KafkaClusterContext = NewKafkaClusterContext(ctx, kafka, kafkaEndpoint, kafkaClusters)

	if err := ctx.validate(); err != nil {
		return nil, err
	}
	return ctx, nil
}

func (c *Context) validate() error {
	if c.Name == "" {
		return errors.NewCorruptedConfigError(errors.NoNameContextErrorMsg, "", c.Config.Filename)
	}
	if c.CredentialName == "" || c.Credential == nil {
		return errors.NewCorruptedConfigError(errors.UnspecifiedCredentialErrorMsg, c.Name, c.Config.Filename)
	}
	if c.PlatformName == "" || c.Platform == nil {
		return errors.NewCorruptedConfigError(errors.UnspecifiedPlatformErrorMsg, c.Name, c.Config.Filename)
	}
	if c.Environments == nil {
		c.Environments = map[string]*EnvironmentContext{}
	}
	if c.State == nil {
		c.State = new(ContextState)
	}
	if c.GlobalAPIKeys == nil {
		c.GlobalAPIKeys = map[string]*APIKeyPair{}
	}
	c.validateGlobalAPIKeys()
	c.KafkaClusterContext.Validate()
	return nil
}

func (c *Context) validateGlobalAPIKeys() {
	missingKey := false
	mismatchKey := false
	missingSecret := false
	for key, pair := range c.GlobalAPIKeys {
		if pair == nil || pair.Key == "" {
			delete(c.GlobalAPIKeys, key)
			missingKey = true
			continue
		}
		if key != pair.Key {
			delete(c.GlobalAPIKeys, key)
			mismatchKey = true
			continue
		}
		if pair.Secret == "" {
			delete(c.GlobalAPIKeys, key)
			missingSecret = true
		}
	}
	if missingKey || mismatchKey || missingSecret {
		var problems []string
		if missingKey {
			problems = append(problems, "API key missing")
		}
		if mismatchKey {
			problems = append(problems, "key of the dictionary does not match API key of the pair")
		}
		if missingSecret {
			problems = append(problems, "API secret missing")
		}
		output.ErrPrintf(false, "There are malformed Global API key pair entries under context \"%s\". Issues: %s. Deleting the malformed entries.\n", c.Name, strings.Join(problems, ", "))
	}
	if c.ActiveGlobalAPIKey != "" {
		if _, ok := c.GlobalAPIKeys[c.ActiveGlobalAPIKey]; !ok {
			output.ErrPrintf(false, "Active Global API key \"%s\" has no info stored for context \"%s\". Removing active setting.\n", c.ActiveGlobalAPIKey, c.Name)
			c.ActiveGlobalAPIKey = ""
		}
	}
}

func (c *Context) Save() error {
	return c.Config.Save()
}

func (c *Context) HasLogin() bool {
	return c.GetCredentialType() == Username && c.GetAuthToken() != ""
}

func (c *Context) DeleteUserAuth() error {
	if c.State == nil {
		return nil
	}

	c.State.Auth = nil
	c.State.AuthToken = ""
	c.State.AuthRefreshToken = ""

	if err := c.Save(); err != nil {
		return fmt.Errorf("unable to delete user auth: %w", err)
	}

	return nil
}

func (c *Context) UpdateAuthTokens(token, refreshToken string) error {
	c.State.AuthToken = token
	c.State.AuthRefreshToken = refreshToken
	return c.Save()
}

func (c *Context) IsCloud(isTest bool) bool {
	if isTest && c.PlatformName == testserver.TestCloudUrl.String() {
		return true
	}

	for _, hostname := range []string{"confluent.cloud", "confluentgov-internal.com", "confluentgov.com", "cpdev.cloud"} {
		if strings.Contains(c.PlatformName, hostname) {
			return true
		}
	}
	return false
}

func (c *Context) GetCredentialType() CredentialType {
	if c != nil && c.Credential != nil {
		return c.Credential.CredentialType
	}
	return None
}

func (c *Context) GetPlatform() *Platform {
	if c != nil {
		return c.Platform
	}
	return nil
}

func (c *Context) GetPlatformServer() string {
	if platform := c.GetPlatform(); platform != nil {
		return platform.Server
	}
	return ""
}

func (c *Context) GetState() *ContextState {
	if c != nil {
		return c.State
	}
	return nil
}

func (c *Context) GetAuth() *AuthConfig {
	if c.GetState() != nil {
		return c.State.Auth
	}
	return nil
}

func (c *Context) SetAuth(auth *AuthConfig) {
	if c.GetState() == nil {
		c.State = new(ContextState)
	}
	c.GetState().Auth = auth
}

func (c *Context) GetUser() *ccloudv1.User {
	if auth := c.GetAuth(); auth != nil {
		return auth.User
	}
	return nil
}

func (c *Context) GetCurrentOrganization() string {
	if c != nil {
		return c.LastOrgId
	}
	return ""
}

func (c *Context) GetOrganization() *ccloudv1.Organization {
	if auth := c.GetAuth(); auth != nil {
		return auth.Organization
	}
	return nil
}

func (c *Context) GetSuspensionStatus() *ccloudv1.SuspensionStatus {
	return c.GetOrganization().GetSuspensionStatus()
}

func (c *Context) EnvironmentId() (string, error) {
	if id := c.GetCurrentEnvironment(); id != "" {
		return id, nil
	}

	return "", errors.NewErrorWithSuggestions(noEnvError, noEnvSuggestions)
}

func (c *Context) GetCurrentEnvironment() string {
	if c != nil && c.CurrentEnvironment != "" {
		return c.CurrentEnvironment
	}

	if auth := c.GetAuth(); auth != nil {
		return auth.Account.GetId()
	}

	return ""
}

func (c *Context) GetCurrentEnvironmentContext() *EnvironmentContext {
	if id := c.GetCurrentEnvironment(); id != "" {
		return c.Environments[id]
	}
	return nil
}

func (c *Context) SetCurrentEnvironment(id string) {
	c.CurrentEnvironment = id

	if id != "" {
		c.AddEnvironment(id)
	}

	if auth := c.GetAuth(); auth != nil {
		auth.Account = nil
		auth.Accounts = nil
	}
}

func (c *Context) AddEnvironment(id string) {
	if _, ok := c.Environments[id]; !ok {
		c.Environments[id] = &EnvironmentContext{}
	}
}

func (c *Context) DeleteEnvironment(id string) {
	delete(c.Environments, id)
}

func (c *Context) GetCurrentFlinkComputePool() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentFlinkComputePool
	}
	return ""
}

func (c *Context) SetCurrentFlinkComputePool(id string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentFlinkComputePool = id
	return nil
}

func (c *Context) SetCurrentFlinkEndpoint(endpoint string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentFlinkEndpoint = endpoint
	return nil
}

func (c *Context) SetSchemaRegistryEndpoint(endpoint string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentSchemaRegistryEndpoint = endpoint
	return nil
}

func (c *Context) GetSchemaRegistryEndpoint() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentSchemaRegistryEndpoint
	}
	return ""
}

func (c *Context) SetCurrentFlinkAccessType(name string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentFlinkAccessType = name
	return nil
}

func (c *Context) GetCurrentFlinkCloudProvider() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentFlinkCloudProvider
	}
	return ""
}

func (c *Context) SetCurrentFlinkCloudProvider(cloud string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentFlinkCloudProvider = cloud
	return nil
}
func (c *Context) GetCurrentFlinkRegion() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentFlinkRegion
	}
	return ""
}

func (c *Context) SetCurrentFlinkRegion(id string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentFlinkRegion = id
	return nil
}

func (c *Context) GetCurrentFlinkCatalog() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentFlinkCatalog
	}
	return ""
}

func (c *Context) SetCurrentFlinkCatalog(id string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentFlinkCatalog = id
	return nil
}

func (c *Context) GetCurrentFlinkDatabase() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentFlinkDatabase
	}
	return ""
}

func (c *Context) SetCurrentFlinkDatabase(id string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentFlinkDatabase = id
	return nil
}

func (c *Context) GetCurrentFlinkAccessType() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentFlinkAccessType
	}
	return ""
}

func (c *Context) GetCurrentFlinkEndpoint() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentFlinkEndpoint
	}
	return ""
}

func (c *Context) GetCurrentServiceAccount() string {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.CurrentServiceAccount
	}
	return ""
}

func (c *Context) SetCurrentServiceAccount(id string) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.CurrentServiceAccount = id
	return nil
}

func (c *Context) GetConnectLogsQueryState() *ConnectLogsQueryState {
	if ctx := c.GetCurrentEnvironmentContext(); ctx != nil {
		return ctx.ConnectLogsQueryState
	}
	return nil
}

func (c *Context) SetConnectLogsQueryState(state *ConnectLogsQueryState) error {
	ctx := c.GetCurrentEnvironmentContext()
	if ctx == nil {
		return errors.New(noEnvError)
	}

	ctx.ConnectLogsQueryState = state
	return nil
}

func (c *Context) GetLogsQueryState() *LogsQueryState {
	return c.LogsQueryState
}

func (c *Context) SetLogsQueryState(state *LogsQueryState) {
	c.LogsQueryState = state
}

func (c *Context) GetLogsDiscoveryCache() *LogsDiscoveryCache {
	return c.LogsDiscoveryCache
}

func (c *Context) SetLogsDiscoveryCache(cache *LogsDiscoveryCache) {
	c.LogsDiscoveryCache = cache
}

func (c *Context) GetAuthToken() string {
	if state := c.GetState(); state != nil {
		return state.AuthToken
	}
	return ""
}

func (c *Context) GetAuthRefreshToken() string {
	if state := c.GetState(); state != nil {
		return state.AuthRefreshToken
	}
	return ""
}

func (c *Context) GetLDFlags(client LaunchDarklyClient) map[string]any {
	if c.FeatureFlags == nil {
		return map[string]any{}
	}

	switch client {
	case CcloudDevelLaunchDarklyClient, CcloudStagLaunchDarklyClient, CcloudProdLaunchDarklyClient:
		return c.FeatureFlags.CcloudValues
	default:
		return c.FeatureFlags.CliValues
	}
}

func (c *Context) GetMachineName() string {
	if c != nil {
		return c.MachineName
	}
	return ""
}

// refreshSSOTokens is sso.RefreshTokens: a var so tests can stub the call to the
// identity provider, whose host is fixed per environment.
var refreshSSOTokens = sso.RefreshTokens

func (c *Context) RefreshSession(client *ccloudv1.Client) error {
	if c.IsSso() {
		idToken, refreshToken, err := refreshSSOTokens(client.BaseURL, c.GetAuthRefreshToken())
		if err != nil {
			return err
		}
		// The SSO provider has spent the stored refresh token and issued this one, not
		// the platform. Keep it even if the login below fails, or the only live token is lost.
		if refreshToken != "" {
			c.State.AuthRefreshToken = refreshToken
		}

		req := &ccloudv1.AuthenticateRequest{
			IdToken:       idToken,
			OrgResourceId: c.GetCurrentOrganization(),
		}

		var res *ccloudv1.AuthenticateReply
		if sso.IsOkta(client.BaseURL) {
			res, err = client.Auth.OktaLogin(req)
		} else {
			res, err = client.Auth.Login(req)
		}
		if err != nil {
			return err
		}

		if res.GetToken() == "" {
			return fmt.Errorf("session renewal returned no session token")
		}
		c.State.AuthToken = res.GetToken()
	} else {
		req := &ccloudv1.AuthenticateRequest{
			RefreshToken:  c.GetAuthRefreshToken(),
			OrgResourceId: c.GetCurrentOrganization(),
		}

		res, err := client.Auth.Login(req)
		if err != nil {
			return err
		}

		// Keep a rotated refresh token even if the reply has no session token.
		if rt := res.GetRefreshToken(); rt != "" {
			c.State.AuthRefreshToken = rt
		}
		if res.GetToken() == "" {
			return fmt.Errorf("session renewal returned no session token")
		}
		c.State.AuthToken = res.GetToken()
	}

	return nil
}

func (c *Context) IsSso() bool {
	return c.GetUser().GetAuthType() == ccloudv1.AuthType_AUTH_TYPE_SSO || c.GetUser().GetSocialConnection() != ""
}

func printApiKeysDictErrorMessage(missingKey, mismatchKey, missingSecret bool, cluster *KafkaClusterConfig, contextName string) {
	var problems []string
	if missingKey {
		problems = append(problems, "API key missing")
	}
	if mismatchKey {
		problems = append(problems, "key of the dictionary does not match API key of the pair")
	}
	if missingSecret {
		problems = append(problems, "API secret missing")
	}

	output.ErrPrintf(false, "There are malformed API key pair entries in the dictionary for cluster \"%s\" under context \"%s\".\n", cluster.ID, contextName)
	output.ErrPrintf(false, "The issues are the following: %s.\n", strings.Join(problems, ", "))
	output.ErrPrintln(false, "Deleting the malformed entries.")
	output.ErrPrintf(false, "You can re-add the API key pair with `confluent api-key store --resource %s`\n", cluster.ID)
}

// EncryptGlobalAPIKeys encrypts every stored Global API key secret in place. Idempotent: pairs that are
// already encrypted are skipped (matching APIKeyPair.EncryptSecret semantics).
func (c *Context) EncryptGlobalAPIKeys() error {
	for _, pair := range c.GlobalAPIKeys {
		if err := pair.EncryptSecret(); err != nil {
			return err
		}
	}
	return nil
}

// DecryptGlobalAPIKeys decrypts every stored Global API key secret in place.
func (c *Context) DecryptGlobalAPIKeys() error {
	for _, pair := range c.GlobalAPIKeys {
		if err := pair.DecryptSecret(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Context) HasGlobalAPIKey(key string) bool {
	if c == nil || c.GlobalAPIKeys == nil {
		return false
	}
	_, ok := c.GlobalAPIKeys[key]
	return ok
}

// StoreGlobalAPIKey inserts a Global API key pair into the org-level keystore and encrypts it.
// Callers must persist the Context (Config.Save) after this returns.
func (c *Context) StoreGlobalAPIKey(pair *APIKeyPair) error {
	if pair == nil || pair.Key == "" || pair.Secret == "" {
		return fmt.Errorf("Global API key pair must include both key and secret")
	}
	if c.GlobalAPIKeys == nil {
		c.GlobalAPIKeys = map[string]*APIKeyPair{}
	}
	c.GlobalAPIKeys[pair.Key] = pair
	return c.EncryptGlobalAPIKeys()
}

func (c *Context) DeleteGlobalAPIKey(key string) {
	if c == nil || c.GlobalAPIKeys == nil {
		return
	}
	delete(c.GlobalAPIKeys, key)
	if c.ActiveGlobalAPIKey == key {
		c.ActiveGlobalAPIKey = ""
	}
}

func (c *Context) GetActiveGlobalAPIKey() string {
	if c == nil {
		return ""
	}
	return c.ActiveGlobalAPIKey
}

// SetActiveGlobalAPIKey selects the given key as the active Global key. Returns an error if the key
// is not stored locally.
func (c *Context) SetActiveGlobalAPIKey(key string) error {
	if !c.HasGlobalAPIKey(key) {
		return fmt.Errorf("Global API key %q is not stored in local CLI state", key)
	}
	c.ActiveGlobalAPIKey = key
	return nil
}

// GetActiveGlobalAPIKeyPair returns the active Global API key pair, or nil if none is set.
func (c *Context) GetActiveGlobalAPIKeyPair() *APIKeyPair {
	if c == nil || c.ActiveGlobalAPIKey == "" {
		return nil
	}
	return c.GlobalAPIKeys[c.ActiveGlobalAPIKey]
}

// ResolveKafkaAPIKey returns the API key/secret to use against the given Kafka cluster: prefer the
// cluster-scoped active key, falling back to the active Global key only when no cluster-scoped key is
// set. Returned secret is decrypted. Returns ("", "", nil) if neither is set, and an error if the
// cluster's active key is set but its secret is missing locally (a broken cluster-scoped config that
// must not be silently masked by the Global fallback).
func (c *Context) ResolveKafkaAPIKey(kcc *KafkaClusterConfig) (string, string, error) {
	if kcc != nil && kcc.APIKey != "" {
		pair, ok := kcc.APIKeys[kcc.APIKey]
		if !ok {
			return "", "", fmt.Errorf("current Kafka API key %q is set for cluster %q but no secret is stored locally", kcc.APIKey, kcc.ID)
		}
		if err := pair.DecryptSecret(); err != nil {
			return "", "", err
		}
		return pair.Key, pair.Secret, nil
	}
	if pair := c.GetActiveGlobalAPIKeyPair(); pair != nil {
		if err := pair.DecryptSecret(); err != nil {
			return "", "", err
		}
		return pair.Key, pair.Secret, nil
	}
	return "", "", nil
}

func (c *Context) ParseFlagsIntoContext(cmd *cobra.Command) error {
	if environment, _ := cmd.Flags().GetString("environment"); environment != "" {
		if c.GetCredentialType() == APIKey {
			output.ErrPrintln(c.Config.EnableColor, "[WARN] The `--environment` flag is ignored when using API key credentials.")
		} else {
			c.Config.SetOverwrittenCurrentEnvironment(c.CurrentEnvironment)
			c.SetCurrentEnvironment(environment)
		}
	}

	if cluster, _ := cmd.Flags().GetString("cluster"); cluster != "" {
		if c.GetCredentialType() == APIKey {
			output.ErrPrintln(c.Config.EnableColor, "[WARN] The `--cluster` flag is ignored when using API key credentials.")
		} else {
			c.Config.SetOverwrittenCurrentKafkaCluster(c.KafkaClusterContext.GetActiveKafkaClusterId())
			c.KafkaClusterContext.SetActiveKafkaCluster(cluster)
		}
	}

	if computePool, _ := cmd.Flags().GetString("compute-pool"); computePool != "" {
		if err := c.SetCurrentFlinkComputePool(computePool); err != nil {
			return err
		}
	}

	if region, _ := cmd.Flags().GetString("region"); region != "" {
		if err := c.SetCurrentFlinkRegion(region); err != nil {
			return err
		}
	}

	if cloud, _ := cmd.Flags().GetString("cloud"); cloud != "" {
		if err := c.SetCurrentFlinkCloudProvider(cloud); err != nil {
			return err
		}
	}

	return nil
}
