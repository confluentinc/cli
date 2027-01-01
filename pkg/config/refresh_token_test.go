package config

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	ccloudv1 "github.com/confluentinc/ccloud-sdk-go-v1-public"

	"github.com/confluentinc/cli/v4/pkg/log"
)

const (
	usedRefreshToken    = "v1.used-refresh-token"
	rotatedRefreshToken = "v1.rotated-refresh-token"
)

// savedConfig writes a logged-in cloud config, holding refreshToken, to a temp file.
func savedConfig(t *testing.T, refreshToken string) *Config {
	t.Helper()
	cfg := AuthenticatedCloudConfigMock()
	cfg.Filename = filepath.Join(t.TempDir(), "config.json")
	cfg.Context().State.AuthToken = "old.session.token"
	cfg.Context().State.AuthRefreshToken = refreshToken
	require.NoError(t, cfg.Save())
	return cfg
}

// loadSaved loads the file the way a new command does, decrypting the current context.
func loadSaved(t *testing.T, filename string) *Config {
	t.Helper()
	cfg := New()
	cfg.Filename = filename
	cfg.IsTest = true
	require.NoError(t, cfg.Load())
	require.NoError(t, cfg.DecryptContextStates())
	return cfg
}

func TestConfig_SaveRotatedRefreshToken(t *testing.T) {
	t.Run("replaces the refresh token and leaves the session token", func(t *testing.T) {
		cfg := savedConfig(t, usedRefreshToken)

		require.NoError(t, cfg.SaveRotatedRefreshToken(cfg.Context().Name, usedRefreshToken, rotatedRefreshToken))

		state := loadSaved(t, cfg.Filename).Context().GetState()
		require.Equal(t, rotatedRefreshToken, state.AuthRefreshToken)
		require.Equal(t, "old.session.token", state.AuthToken)
	})

	t.Run("a refresh token another command already rotated is not overwritten", func(t *testing.T) {
		cfg := savedConfig(t, "v1.newer-from-another-command")

		err := cfg.SaveRotatedRefreshToken(cfg.Context().Name, usedRefreshToken, rotatedRefreshToken)
		require.ErrorContains(t, err, "has changed")

		require.Equal(t, "v1.newer-from-another-command", loadSaved(t, cfg.Filename).Context().GetState().AuthRefreshToken)
	})

	t.Run("a context that is not the current one is left alone", func(t *testing.T) {
		cfg := savedConfig(t, usedRefreshToken)
		current := cfg.CurrentContext

		// Add a second context to the file, then make the first current again.
		other := *cfg.Context()
		other.Name = "other-context"
		other.State = &ContextState{AuthToken: "old.session.token", AuthRefreshToken: usedRefreshToken}
		cfg.Contexts[other.Name] = &other
		cfg.ContextStates[other.Name] = other.State
		cfg.CurrentContext = other.Name
		require.NoError(t, cfg.Save())
		reloaded := loadSaved(t, cfg.Filename)
		reloaded.CurrentContext = current
		require.NoError(t, reloaded.DecryptContextStates())
		require.NoError(t, reloaded.Save())
		before, err := os.ReadFile(cfg.Filename)
		require.NoError(t, err)

		err = cfg.SaveRotatedRefreshToken(other.Name, usedRefreshToken, rotatedRefreshToken)
		require.ErrorIs(t, err, ErrNotCurrentContext)

		after, err := os.ReadFile(cfg.Filename)
		require.NoError(t, err)
		require.Equal(t, string(before), string(after), "nothing may be written, current_context included")
	})

	t.Run("a context that no longer exists is left alone", func(t *testing.T) {
		cfg := savedConfig(t, usedRefreshToken)

		err := cfg.SaveRotatedRefreshToken("no-such-context", usedRefreshToken, rotatedRefreshToken)
		require.ErrorContains(t, err, "no longer exists")

		require.Equal(t, usedRefreshToken, loadSaved(t, cfg.Filename).Context().GetState().AuthRefreshToken)
	})

	t.Run("changes made by another command since it was loaded are kept", func(t *testing.T) {
		cfg := savedConfig(t, usedRefreshToken)

		other := loadSaved(t, cfg.Filename)
		other.DisableUpdateCheck = true
		require.NoError(t, other.Save())

		require.NoError(t, cfg.SaveRotatedRefreshToken(cfg.Context().Name, usedRefreshToken, rotatedRefreshToken))

		reloaded := loadSaved(t, cfg.Filename)
		require.True(t, reloaded.DisableUpdateCheck, "the save must not write back the config loaded at startup")
		require.Equal(t, rotatedRefreshToken, reloaded.Context().GetState().AuthRefreshToken)
	})

	t.Run("a missing config file is not created", func(t *testing.T) {
		cfg := AuthenticatedCloudConfigMock()
		cfg.Filename = filepath.Join(t.TempDir(), "config.json")

		require.Error(t, cfg.SaveRotatedRefreshToken(cfg.Context().Name, usedRefreshToken, rotatedRefreshToken))
		_, err := os.Stat(cfg.Filename)
		require.True(t, os.IsNotExist(err))
	})
}

func newSessionsClient(t *testing.T, status int, body string) *ccloudv1.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return ccloudv1.NewClient(&ccloudv1.Params{BaseURL: server.URL, HttpClient: http.DefaultClient, Logger: log.New(log.ERROR, io.Discard)})
}

func refreshableContext() *Context {
	return &Context{State: &ContextState{AuthToken: "old.session.token", AuthRefreshToken: "old-refresh"}}
}

// The platform spends the stored refresh token when it issues a new one, so a reply
// that carries a replacement must not lose it just because the session token is missing.
func TestContext_RefreshSessionKeepsARotatedRefreshToken(t *testing.T) {
	t.Run("a reply with a refresh token and no session token is an error that keeps the new refresh token", func(t *testing.T) {
		ctx := refreshableContext()

		err := ctx.RefreshSession(newSessionsClient(t, 200, `{"refresh_token":"new-refresh"}`))

		require.ErrorContains(t, err, "no session token")
		require.Equal(t, "new-refresh", ctx.GetAuthRefreshToken())
		require.Equal(t, "old.session.token", ctx.GetAuthToken())
	})

	t.Run("a reply with no refresh token keeps the stored one", func(t *testing.T) {
		ctx := refreshableContext()

		require.NoError(t, ctx.RefreshSession(newSessionsClient(t, 200, `{"token":"new.session.token"}`)))

		require.Equal(t, "new.session.token", ctx.GetAuthToken())
		require.Equal(t, "old-refresh", ctx.GetAuthRefreshToken())
	})
}

// For SSO the identity provider, not the platform, spends the stored refresh token and
// issues the replacement, before the platform login is even attempted.
func TestContext_RefreshSessionSSO(t *testing.T) {
	ssoContext := func() *Context {
		ctx := refreshableContext()
		ctx.State.Auth = &AuthConfig{User: &ccloudv1.User{AuthType: ccloudv1.AuthType_AUTH_TYPE_SSO}}
		return ctx
	}
	stubProvider := func(t *testing.T) {
		orig := refreshSSOTokens
		refreshSSOTokens = func(_, refreshToken string) (string, string, error) {
			require.Equal(t, "old-refresh", refreshToken)
			return "sso-id-token", "rotated-refresh", nil
		}
		t.Cleanup(func() { refreshSSOTokens = orig })
	}

	t.Run("a renewal stores the new session token and the provider's refresh token", func(t *testing.T) {
		stubProvider(t)
		ctx := ssoContext()

		require.NoError(t, ctx.RefreshSession(newSessionsClient(t, 200, `{"token":"new.session.token"}`)))

		require.Equal(t, "new.session.token", ctx.GetAuthToken())
		require.Equal(t, "rotated-refresh", ctx.GetAuthRefreshToken())
	})

	t.Run("a failed login keeps the provider's refresh token", func(t *testing.T) {
		stubProvider(t)
		ctx := ssoContext()

		require.Error(t, ctx.RefreshSession(newSessionsClient(t, 403, `{}`)))

		require.Equal(t, "rotated-refresh", ctx.GetAuthRefreshToken(), "the provider spent the old one")
		require.Equal(t, "old.session.token", ctx.GetAuthToken())
	})

	t.Run("a login with no session token is an error that keeps the provider's refresh token", func(t *testing.T) {
		stubProvider(t)
		ctx := ssoContext()

		require.ErrorContains(t, ctx.RefreshSession(newSessionsClient(t, 200, `{}`)), "no session token")

		require.Equal(t, "rotated-refresh", ctx.GetAuthRefreshToken())
		require.Equal(t, "old.session.token", ctx.GetAuthToken())
	})
}
