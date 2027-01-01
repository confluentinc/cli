package auth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	ccloudv1 "github.com/confluentinc/ccloud-sdk-go-v1-public"

	"github.com/confluentinc/cli/v4/pkg/config"
)

// sessionsServer answers POST /api/sessions with status and body, and records the
// request bodies.
func sessionsServer(t *testing.T, status int, body string) (*httptest.Server, *[]string) {
	t.Helper()
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		bodies = append(bodies, string(buf[:n]))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, &bodies
}

func sessionContext() *config.Context {
	return &config.Context{
		State: &config.ContextState{AuthToken: "old.session.token", AuthRefreshToken: "old-refresh"},
	}
}

func TestRenewSession(t *testing.T) {
	failingProviders := SessionProviders{
		SSO: func(string, string) (string, string, error) {
			return "", "", fmt.Errorf("sso provider must not be called")
		},
		MFA: func(string, string, string) (string, string, error) {
			return "", "", fmt.Errorf("mfa provider must not be called")
		},
	}

	t.Run("a password login is renewed through the platform", func(t *testing.T) {
		server, bodies := sessionsServer(t, 200, `{"token":"new.session.token","refresh_token":"new-refresh"}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := sessionContext()

		require.NoError(t, RenewSession(ctx, client, failingProviders))

		require.Equal(t, "new.session.token", ctx.GetAuthToken())
		require.Equal(t, "new-refresh", ctx.GetAuthRefreshToken())
		require.Len(t, *bodies, 1)
		require.Contains(t, (*bodies)[0], "old-refresh")
	})

	t.Run("a password renewal with no session token is an error and keeps the old tokens", func(t *testing.T) {
		server, _ := sessionsServer(t, 200, `{}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := sessionContext()

		require.ErrorContains(t, RenewSession(ctx, client, failingProviders), "no session token")

		require.Equal(t, "old.session.token", ctx.GetAuthToken())
		require.Equal(t, "old-refresh", ctx.GetAuthRefreshToken(), "an empty reply must not blank the stored refresh token")
	})

	t.Run("a password renewal with no refresh token keeps the stored one", func(t *testing.T) {
		server, _ := sessionsServer(t, 200, `{"token":"new.session.token"}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := sessionContext()

		require.NoError(t, RenewSession(ctx, client, failingProviders))

		require.Equal(t, "new.session.token", ctx.GetAuthToken())
		require.Equal(t, "old-refresh", ctx.GetAuthRefreshToken())
	})

	ssoContext := func() *config.Context {
		ctx := sessionContext()
		ctx.State.Auth = &config.AuthConfig{User: &ccloudv1.User{AuthType: ccloudv1.AuthType_AUTH_TYPE_SSO}}
		return ctx
	}

	t.Run("an SSO login is renewed through the SSO provider", func(t *testing.T) {
		server, bodies := sessionsServer(t, 200, `{"token":"new.session.token"}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := ssoContext()

		var gotRefresh string
		providers := failingProviders
		providers.SSO = func(_, refreshToken string) (string, string, error) {
			gotRefresh = refreshToken
			return "sso-id-token", "rotated-refresh", nil
		}

		require.NoError(t, RenewSession(ctx, client, providers))

		require.Equal(t, "old-refresh", gotRefresh)
		require.Equal(t, "new.session.token", ctx.GetAuthToken())
		require.Equal(t, "rotated-refresh", ctx.GetAuthRefreshToken())
		require.Contains(t, (*bodies)[0], "sso-id-token")
	})

	t.Run("a failed login after the SSO provider refresh keeps the rotated refresh token", func(t *testing.T) {
		server, _ := sessionsServer(t, 403, `{}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := ssoContext()

		providers := failingProviders
		providers.SSO = func(string, string) (string, string, error) { return "sso-id-token", "rotated-refresh", nil }

		require.Error(t, RenewSession(ctx, client, providers))

		require.Equal(t, "rotated-refresh", ctx.GetAuthRefreshToken(), "the provider spent the old one, so the new one is the only live token")
		require.Equal(t, "old.session.token", ctx.GetAuthToken())
	})

	// Not run through RenewSession: the real providers would call out to an identity
	// provider.
	t.Run("a provider left nil falls back to the default instead of panicking", func(t *testing.T) {
		filled := SessionProviders{}.withDefaults()
		require.NotNil(t, filled.SSO)
		require.NotNil(t, filled.MFA)

		custom := func(string, string, string) (string, string, error) { return "id", "refresh", nil }
		kept := SessionProviders{MFA: custom}.withDefaults()
		require.NotNil(t, kept.SSO)
		idToken, _, _ := kept.MFA("", "", "")
		require.Equal(t, "id", idToken, "a provider that is set must not be replaced")
	})

	t.Run("an MFA login is renewed through the MFA provider", func(t *testing.T) {
		server, bodies := sessionsServer(t, 200, `{"token":"new.session.token"}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := sessionContext()
		ctx.IsMFA = true
		ctx.State.Auth = &config.AuthConfig{User: &ccloudv1.User{Email: "user@example.com"}}

		var gotRefresh, gotEmail string
		providers := failingProviders
		providers.MFA = func(_, refreshToken, email string) (string, string, error) {
			gotRefresh, gotEmail = refreshToken, email
			return "mfa-id-token", "rotated-refresh", nil
		}

		require.NoError(t, RenewSession(ctx, client, providers))

		require.Equal(t, "old-refresh", gotRefresh)
		require.Equal(t, "user@example.com", gotEmail)
		require.Equal(t, "new.session.token", ctx.GetAuthToken())
		require.Equal(t, "rotated-refresh", ctx.GetAuthRefreshToken())
		require.Contains(t, (*bodies)[0], "mfa-id-token")
	})

	t.Run("a failed login after the MFA provider refresh keeps the rotated refresh token", func(t *testing.T) {
		server, _ := sessionsServer(t, 403, `{}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := sessionContext()
		ctx.IsMFA = true

		providers := failingProviders
		providers.MFA = func(string, string, string) (string, string, error) { return "mfa-id-token", "rotated-refresh", nil }

		require.Error(t, RenewSession(ctx, client, providers))

		require.Equal(t, "rotated-refresh", ctx.GetAuthRefreshToken(), "the provider spent the old one, so the new one is the only live token")
		require.Equal(t, "old.session.token", ctx.GetAuthToken())
	})

	t.Run("a provider failure leaves the stored tokens alone", func(t *testing.T) {
		server, bodies := sessionsServer(t, 200, `{}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := sessionContext()
		ctx.IsMFA = true

		providers := failingProviders
		providers.MFA = func(string, string, string) (string, string, error) { return "", "", fmt.Errorf("refresh rejected") }

		require.ErrorContains(t, RenewSession(ctx, client, providers), "refresh rejected")

		require.Equal(t, "old-refresh", ctx.GetAuthRefreshToken())
		require.Empty(t, *bodies, "no login may be attempted without an ID token")
	})

	t.Run("an empty session token from a provider login is an error", func(t *testing.T) {
		server, _ := sessionsServer(t, 200, `{}`)
		client := NewCCloudClientFactory("test").AnonHTTPClientFactory(server.URL)
		ctx := sessionContext()
		ctx.IsMFA = true

		providers := failingProviders
		providers.MFA = func(string, string, string) (string, string, error) { return "mfa-id-token", "rotated-refresh", nil }

		require.ErrorContains(t, RenewSession(ctx, client, providers), "no session token")
		require.Equal(t, "old.session.token", ctx.GetAuthToken())
		require.Equal(t, "rotated-refresh", ctx.GetAuthRefreshToken())
	})
}
