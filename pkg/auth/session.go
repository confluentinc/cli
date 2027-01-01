package auth

import (
	"fmt"

	ccloudv1 "github.com/confluentinc/ccloud-sdk-go-v1-public"

	"github.com/confluentinc/cli/v4/pkg/auth/mfa"
	"github.com/confluentinc/cli/v4/pkg/auth/sso"
	"github.com/confluentinc/cli/v4/pkg/config"
)

// SessionProviders exchanges an SSO or MFA refresh token with its identity provider
// for an ID token and a replacement refresh token. A field is a func so tests can
// stub the call to a provider, whose host is fixed per environment.
type SessionProviders struct {
	SSO func(baseURL, refreshToken string) (idToken, newRefreshToken string, err error)
	MFA func(baseURL, refreshToken, email string) (idToken, newRefreshToken string, err error)
}

// DefaultSessionProviders returns the real identity providers. RenewSession uses them
// for any field left nil.
func DefaultSessionProviders() SessionProviders {
	return SessionProviders{SSO: sso.RefreshTokens, MFA: mfa.RefreshTokens}
}

// withDefaults fills any nil field with the real provider, so a zero or partly filled
// SessionProviders cannot panic on a nil func.
func (p SessionProviders) withDefaults() SessionProviders {
	defaults := DefaultSessionProviders()
	if p.SSO == nil {
		p.SSO = defaults.SSO
	}
	if p.MFA == nil {
		p.MFA = defaults.MFA
	}
	return p
}

// RenewSession renews ctx's session with its stored refresh token, the way a command
// start does (AuthTokenHandler.GetCCloudTokens), but never falls back to saved or
// keychain credentials. A password login sends the refresh token to the platform
// (Context.RefreshSession). An SSO or MFA refresh token belongs to the identity
// provider, so it is first exchanged there for an ID token, which then logs in.
//
// On success ctx holds the new session token and refresh token. The caller decides
// whether to save the refresh token to the config file (see
// Config.SaveRotatedRefreshToken); this only updates ctx in memory.
//
// For SSO and MFA the provider spends the stored refresh token before the login is
// attempted, so ctx keeps the replacement even when the login then fails: it is the
// only live token, and the caller can still save it. It is empty only if the
// provider itself failed.
func RenewSession(ctx *config.Context, client *ccloudv1.Client, providers SessionProviders) error {
	providers = providers.withDefaults()

	// SSO first, as GetCCloudTokens checks it before MFA.
	switch {
	case ctx.IsSso():
		return renewSessionViaProvider(ctx, client, func(refreshToken string) (string, string, error) {
			return providers.SSO(client.BaseURL, refreshToken)
		})
	case ctx.IsMFA:
		return renewSessionViaProvider(ctx, client, func(refreshToken string) (string, string, error) {
			return providers.MFA(client.BaseURL, refreshToken, ctx.GetUser().GetEmail())
		})
	default:
		return ctx.RefreshSession(client)
	}
}

func renewSessionViaProvider(ctx *config.Context, client *ccloudv1.Client, refresh func(refreshToken string) (idToken, newRefreshToken string, err error)) error {
	idToken, refreshToken, err := refresh(ctx.GetAuthRefreshToken())
	if err != nil {
		return err
	}
	ctx.State.AuthRefreshToken = refreshToken

	res, err := login(client, &ccloudv1.AuthenticateRequest{
		IdToken:       idToken,
		OrgResourceId: ctx.GetCurrentOrganization(),
	})
	if err != nil {
		return err
	}
	if res.GetToken() == "" {
		return fmt.Errorf("session renewal returned no session token")
	}

	ctx.State.AuthToken = res.GetToken()
	return nil
}
