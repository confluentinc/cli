package ccloudv2

import (
	aiv1 "github.com/confluentinc/ccloud-sdk-go-v2/ai/v1"
	apikeysv2 "github.com/confluentinc/ccloud-sdk-go-v2/apikeys/v2"
	billingv1 "github.com/confluentinc/ccloud-sdk-go-v2/billing/v1"
	budgetv1 "github.com/confluentinc/ccloud-sdk-go-v2/budget/v1"
	byokv1 "github.com/confluentinc/ccloud-sdk-go-v2/byok/v1"
	camv1 "github.com/confluentinc/ccloud-sdk-go-v2/cam/v1"
	ccpmv1 "github.com/confluentinc/ccloud-sdk-go-v2/ccpm/v1"
	cdxv1 "github.com/confluentinc/ccloud-sdk-go-v2/cdx/v1"
	certificateauthorityv2 "github.com/confluentinc/ccloud-sdk-go-v2/certificate-authority/v2"
	cliv1 "github.com/confluentinc/ccloud-sdk-go-v2/cli/v1"
	cmkv2 "github.com/confluentinc/ccloud-sdk-go-v2/cmk/v2"
	configurationcontrolv1 "github.com/confluentinc/ccloud-sdk-go-v2/configurationcontrol/v1"
	connectcustompluginv1 "github.com/confluentinc/ccloud-sdk-go-v2/connect-custom-plugin/v1"
	connectv1 "github.com/confluentinc/ccloud-sdk-go-v2/connect/v1"
	endpointv1 "github.com/confluentinc/ccloud-sdk-go-v2/endpoint/v1"
	flinkartifactv1 "github.com/confluentinc/ccloud-sdk-go-v2/flink-artifact/v1"
	flinkv2 "github.com/confluentinc/ccloud-sdk-go-v2/flink/v2"
	iamIpFilter "github.com/confluentinc/ccloud-sdk-go-v2/iam-ip-filtering/v2"
	iamv2 "github.com/confluentinc/ccloud-sdk-go-v2/iam/v2"
	identityproviderv2 "github.com/confluentinc/ccloud-sdk-go-v2/identity-provider/v2"
	kafkaquotasv1 "github.com/confluentinc/ccloud-sdk-go-v2/kafka-quotas/v1"
	ksqlv2 "github.com/confluentinc/ccloud-sdk-go-v2/ksql/v2"
	mdsv2 "github.com/confluentinc/ccloud-sdk-go-v2/mds/v2"
	networkingaccesspointv1 "github.com/confluentinc/ccloud-sdk-go-v2/networking-access-point/v1"
	networkingdnsforwarderv1 "github.com/confluentinc/ccloud-sdk-go-v2/networking-dnsforwarder/v1"
	networkinggatewayv1 "github.com/confluentinc/ccloud-sdk-go-v2/networking-gateway/v1"
	networkingipv1 "github.com/confluentinc/ccloud-sdk-go-v2/networking-ip/v1"
	networkingprivatelinkv1 "github.com/confluentinc/ccloud-sdk-go-v2/networking-privatelink/v1"
	networkingv1 "github.com/confluentinc/ccloud-sdk-go-v2/networking/v1"
	notificationsv1 "github.com/confluentinc/ccloud-sdk-go-v2/notifications/v1"
	orgv2 "github.com/confluentinc/ccloud-sdk-go-v2/org/v2"
	pi "github.com/confluentinc/ccloud-sdk-go-v2/provider-integration/v1"
	piv2 "github.com/confluentinc/ccloud-sdk-go-v2/provider-integration/v2"
	rtcev1 "github.com/confluentinc/ccloud-sdk-go-v2/rtce/v1"
	servicequotav1 "github.com/confluentinc/ccloud-sdk-go-v2/service-quota/v1"
	srcmv3 "github.com/confluentinc/ccloud-sdk-go-v2/srcm/v3"
	ssov2 "github.com/confluentinc/ccloud-sdk-go-v2/sso/v2"
	switchoverv1 "github.com/confluentinc/ccloud-sdk-go-v2/switchover/v1"
	tableflowv1 "github.com/confluentinc/ccloud-sdk-go-v2/tableflow/v1"
	usmv1 "github.com/confluentinc/ccloud-sdk-go-v2/usm/v1"

	"github.com/confluentinc/cli/v4/pkg/config"
	"github.com/confluentinc/cli/v4/pkg/httpclient"
	testserver "github.com/confluentinc/cli/v4/test/test-server"
)

// Client represents a Confluent Cloud Client as defined by ccloud-sdk-go-v2
type Client struct {
	cfg         *config.Config
	unsafeTrace bool

	AiClient                     *aiv1.APIClient
	ApiKeysClient                *apikeysv2.APIClient
	BillingClient                *billingv1.APIClient
	BudgetClient                 *budgetv1.APIClient
	ByokClient                   *byokv1.APIClient
	CcpmClient                   *ccpmv1.APIClient
	CdxClient                    *cdxv1.APIClient
	CertificateAuthorityClient   *certificateauthorityv2.APIClient
	CliClient                    *cliv1.APIClient
	CmkClient                    *cmkv2.APIClient
	ConfigurationcontrolClient   *configurationcontrolv1.APIClient
	ConnectArtifactClient        *camv1.APIClient
	ConnectClient                *connectv1.APIClient
	ConnectCustomPluginClient    *connectcustompluginv1.APIClient
	EndpointClient               *endpointv1.APIClient
	FlinkArtifactClient          *flinkartifactv1.APIClient
	FlinkClient                  *flinkv2.APIClient
	IamClient                    *iamv2.APIClient
	IamIpFilteringClient         *iamIpFilter.APIClient
	IdentityProviderClient       *identityproviderv2.APIClient
	KafkaQuotasClient            *kafkaquotasv1.APIClient
	KsqlClient                   *ksqlv2.APIClient
	MdsClient                    *mdsv2.APIClient
	NetworkingAccessPointClient  *networkingaccesspointv1.APIClient
	NetworkingClient             *networkingv1.APIClient
	NetworkingDnsForwarderClient *networkingdnsforwarderv1.APIClient
	NetworkingGatewayClient      *networkinggatewayv1.APIClient
	NetworkingIpClient           *networkingipv1.APIClient
	NetworkingPrivateLinkClient  *networkingprivatelinkv1.APIClient
	NotificationsClient          *notificationsv1.APIClient
	OrgClient                    *orgv2.APIClient
	ProviderIntegrationClient    *pi.APIClient
	ProviderIntegrationV2Client  *piv2.APIClient
	RtceClient                   *rtcev1.APIClient
	ServiceQuotaClient           *servicequotav1.APIClient
	SrcmClient                   *srcmv3.APIClient
	SsoClient                    *ssov2.APIClient
	SwitchoverClient             *switchoverv1.APIClient
	TableflowClient              *tableflowv1.APIClient
	UsmClient                    *usmv1.APIClient
	// cli-tfgen:cli-client-fields — DO NOT REMOVE (verified by TestCliTfgenMarkers)
}

func NewClient(cfg *config.Config, unsafeTrace bool) *Client {
	httpClient := httpclient.New(httpclient.Default)

	url := getServerUrl(cfg.Context().GetPlatformServer())
	if cfg.IsTest {
		url = testserver.TestV2CloudUrl.String()
	}

	userAgent := cfg.Version.UserAgent

	return &Client{
		cfg:         cfg,
		unsafeTrace: unsafeTrace,

		AiClient:                     newAiClient(httpClient, url, userAgent, unsafeTrace),
		ApiKeysClient:                newApiKeysClient(httpClient, url, userAgent, unsafeTrace),
		BillingClient:                newBillingClient(httpClient, url, userAgent, unsafeTrace),
		BudgetClient:                 newBudgetClient(httpClient, url, userAgent, unsafeTrace),
		ByokClient:                   newByokV1Client(httpClient, url, userAgent, unsafeTrace),
		CcpmClient:                   newCcpmClient(httpClient, url, userAgent, unsafeTrace),
		CdxClient:                    newCdxClient(httpClient, url, userAgent, unsafeTrace),
		CertificateAuthorityClient:   newCertificateAuthorityClient(httpClient, url, userAgent, unsafeTrace),
		CliClient:                    newCliClient(url, userAgent, unsafeTrace),
		CmkClient:                    newCmkClient(httpClient, url, userAgent, unsafeTrace),
		ConfigurationcontrolClient:   newConfigurationcontrolClient(httpClient, url, userAgent, unsafeTrace),
		ConnectArtifactClient:        newConnectArtifactClient(httpClient, url, userAgent, unsafeTrace),
		ConnectClient:                newConnectClient(httpClient, url, userAgent, unsafeTrace),
		ConnectCustomPluginClient:    newConnectCustomPluginClient(httpClient, url, userAgent, unsafeTrace),
		EndpointClient:               newEndpointClient(httpClient, url, userAgent, unsafeTrace),
		FlinkArtifactClient:          newFlinkArtifactClient(httpClient, url, userAgent, unsafeTrace),
		FlinkClient:                  newFlinkClient(httpClient, url, userAgent, unsafeTrace),
		IamClient:                    newIamClient(httpClient, url, userAgent, unsafeTrace),
		IamIpFilteringClient:         newIamIpFilteringClient(httpClient, url, userAgent, unsafeTrace),
		IdentityProviderClient:       newIdentityProviderClient(httpClient, url, userAgent, unsafeTrace),
		KafkaQuotasClient:            newKafkaQuotasClient(httpClient, url, userAgent, unsafeTrace),
		KsqlClient:                   newKsqlClient(httpClient, url, userAgent, unsafeTrace),
		MdsClient:                    newMdsClient(httpClient, url, userAgent, unsafeTrace),
		NetworkingAccessPointClient:  newNetworkingAccessPointClient(httpClient, url, userAgent, unsafeTrace),
		NetworkingClient:             newNetworkingClient(httpClient, url, userAgent, unsafeTrace),
		NetworkingDnsForwarderClient: newNetworkingDnsForwarderClient(httpClient, url, userAgent, unsafeTrace),
		NetworkingGatewayClient:      newNetworkingGatewayClient(httpClient, url, userAgent, unsafeTrace),
		NetworkingIpClient:           newNetworkingIpClient(httpClient, url, userAgent, unsafeTrace),
		NetworkingPrivateLinkClient:  newNetworkingPrivateLinkClient(httpClient, url, userAgent, unsafeTrace),
		NotificationsClient:          newNotificationsClient(httpClient, url, userAgent, unsafeTrace),
		OrgClient:                    newOrgClient(httpClient, url, userAgent, unsafeTrace),
		ProviderIntegrationClient:    newProviderIntegrationClient(httpClient, url, userAgent, unsafeTrace),
		ProviderIntegrationV2Client:  newProviderIntegrationV2Client(httpClient, url, userAgent, unsafeTrace),
		RtceClient:                   newRtceClient(httpClient, url, userAgent, unsafeTrace),
		ServiceQuotaClient:           newServiceQuotaClient(httpClient, url, userAgent, unsafeTrace),
		SrcmClient:                   newSrcmClient(httpClient, url, userAgent, unsafeTrace),
		SsoClient:                    newSsoClient(httpClient, url, userAgent, unsafeTrace),
		SwitchoverClient:             newSwitchoverClient(httpClient, url, userAgent, unsafeTrace),
		TableflowClient:              newTableflowClient(httpClient, url, userAgent, unsafeTrace),
		UsmClient:                    newUsmClient(httpClient, url, userAgent, unsafeTrace),
		// cli-tfgen:cli-client-init — DO NOT REMOVE (verified by TestCliTfgenMarkers)
	}
}
