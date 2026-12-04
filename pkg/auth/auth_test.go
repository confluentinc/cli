package auth

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/confluentinc/cli/v4/pkg/config"
	"github.com/confluentinc/cli/v4/pkg/httpclient"
)

// newAccessTokensTestContext returns an authenticated cloud context whose
// platform server points at the given test server, so the /api/access_tokens
// exchange is served by the handler under test.
func newAccessTokensTestContext(t *testing.T, server *httptest.Server) *config.Context {
	t.Helper()
	ctx := config.AuthenticatedCloudConfigMock().Context()
	ctx.Platform.Server = server.URL
	ctx.GetState().AuthToken = "session-token"
	return ctx
}

func newAccessTokensServer(t *testing.T, response map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/access_tokens", r.URL.Path)
		require.Equal(t, "Bearer session-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(response))
	}))
}

func TestGetAccessTokens_ReturnsBothTokens(t *testing.T) {
	server := newAccessTokensServer(t, map[string]string{
		"token":          "dataplane-token",
		"regional_token": "regional-token",
	})
	defer server.Close()
	ctx := newAccessTokensTestContext(t, server)

	dataplaneToken, err := GetDataplaneToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "dataplane-token", dataplaneToken)

	regionalToken, err := GetRegionalToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "regional-token", regionalToken)
}

func TestGetRegionalToken_MissingRegionalToken(t *testing.T) {
	// A response without regional_token must still satisfy existing
	// GetDataplaneToken callers, but GetRegionalToken must fail explicitly
	// rather than return an empty credential.
	server := newAccessTokensServer(t, map[string]string{"token": "dataplane-token"})
	defer server.Close()
	ctx := newAccessTokensTestContext(t, server)

	dataplaneToken, err := GetDataplaneToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "dataplane-token", dataplaneToken)

	regionalToken, err := GetRegionalToken(ctx)
	require.ErrorContains(t, err, "no regional token")
	require.Empty(t, regionalToken)
}

func TestGetAccessTokens_ErrorResponse(t *testing.T) {
	server := newAccessTokensServer(t, map[string]string{"error": "token exchange failed"})
	defer server.Close()
	ctx := newAccessTokensTestContext(t, server)

	_, err := GetDataplaneToken(ctx)
	require.EqualError(t, err, "token exchange failed")

	_, err = GetRegionalToken(ctx)
	require.EqualError(t, err, "token exchange failed")
}

func newStatusServer(t *testing.T, requests *atomic.Int32, respond func(attempt int, w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// assert, not require: this runs off the test goroutine, where FailNow is not allowed.
		payload, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, "{}", string(payload), "every attempt must resend the request body")
		respond(int(requests.Add(1)), w)
	}))
}

func TestGetAccessTokens_NonOKStatusIsAnError(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		wantErr     string
	}{
		{"401 with a message", http.StatusUnauthorized, "application/json", `{"message":"token is expired"}`, "access token exchange failed with status 401: token is expired"},
		{"401 with an empty body", http.StatusUnauthorized, "", ``, "access token exchange failed with status 401"},
		{"403", http.StatusForbidden, "application/json", `{"message":"forbidden"}`, "access token exchange failed with status 403: forbidden"},
		// A proxy's error page is not JSON; the status must still be reported, not a decode error.
		{"404 with an HTML body", http.StatusNotFound, "text/html", `<html>not found</html>`, "access token exchange failed with status 404"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			server := newStatusServer(t, &requests, func(_ int, w http.ResponseWriter) {
				if tt.contentType != "" {
					w.Header().Set("Content-Type", tt.contentType)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			defer server.Close()
			ctx := newAccessTokensTestContext(t, server)

			token, err := GetDataplaneToken(ctx)
			require.EqualError(t, err, tt.wantErr)
			require.Empty(t, token)
			require.Equal(t, int32(1), requests.Load(), "a client error must not be retried")

			// The regional-token callers share the exchange and must see the same error.
			regionalToken, err := GetRegionalToken(ctx)
			require.EqualError(t, err, tt.wantErr)
			require.Empty(t, regionalToken)
			require.Equal(t, int32(2), requests.Load(), "the regional call must make one request and not retry a client error either")
		})
	}
}

// The exchange is marked read-only, so the shared client retries a transient failure
// on its own; this checks that wiring and that the body is resent.
func TestGetAccessTokens_RetriesATransientStatus(t *testing.T) {
	var requests atomic.Int32
	server := newStatusServer(t, &requests, func(attempt int, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		if attempt == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"message":"try later"}`))
			return
		}
		_, _ = w.Write([]byte(`{"token":"dataplane-token","regional_token":"regional-token"}`))
	})
	defer server.Close()
	ctx := newAccessTokensTestContext(t, server)

	token, err := GetDataplaneToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "dataplane-token", token)
	require.Equal(t, int32(2), requests.Load())
}

// Retry-After: 0 makes the shared client retry without its usual backoff (see
// pkg/httpclient/backoff.go), so the retries run out quickly; without it this test
// would take about 15s. The last 5xx must come back as an error with its status,
// never as an empty token.
func TestGetAccessTokens_ExhaustedRetriesReturnTheStatus(t *testing.T) {
	var requests atomic.Int32
	server := newStatusServer(t, &requests, func(_ int, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"message":"down"}`))
	})
	defer server.Close()
	ctx := newAccessTokensTestContext(t, server)

	token, err := GetDataplaneToken(ctx)
	require.EqualError(t, err, "access token exchange failed with status 503: down")
	require.Empty(t, token)
	require.Equal(t, int32(httpclient.Default.RetryMax+1), requests.Load(), "one attempt plus every retry")

	regionalToken, err := GetRegionalToken(ctx)
	require.EqualError(t, err, "access token exchange failed with status 503: down")
	require.Empty(t, regionalToken)
}

func TestGetDataplaneToken_EmptyTokenIsAnError(t *testing.T) {
	// A 200 that carries only a regional token must still fail for the dataplane
	// caller, but keep working for GetRegionalToken.
	server := newAccessTokensServer(t, map[string]string{"regional_token": "regional-token"})
	defer server.Close()
	ctx := newAccessTokensTestContext(t, server)

	token, err := GetDataplaneToken(ctx)
	require.ErrorContains(t, err, "no data-plane token")
	require.Empty(t, token)

	regionalToken, err := GetRegionalToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "regional-token", regionalToken)
}

func TestGetAccessTokens_Unusual2xxResponses(t *testing.T) {
	t.Run("201 with tokens is a success", func(t *testing.T) {
		var requests atomic.Int32
		server := newStatusServer(t, &requests, func(_ int, w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"dataplane-token","regional_token":"regional-token"}`))
		})
		defer server.Close()
		ctx := newAccessTokensTestContext(t, server)

		token, err := GetDataplaneToken(ctx)
		require.NoError(t, err)
		require.Equal(t, "dataplane-token", token)

		regionalToken, err := GetRegionalToken(ctx)
		require.NoError(t, err)
		require.Equal(t, "regional-token", regionalToken)
	})

	t.Run("201 carrying an error field is that error", func(t *testing.T) {
		var requests atomic.Int32
		server := newStatusServer(t, &requests, func(_ int, w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"dataplane-token","error":"token exchange failed"}`))
		})
		defer server.Close()
		ctx := newAccessTokensTestContext(t, server)

		token, err := GetDataplaneToken(ctx)
		require.EqualError(t, err, "token exchange failed")
		require.Empty(t, token)
	})

	// A body that is not JSON must fail on the decode, never return a token.
	t.Run("200 with a non-JSON body is an error", func(t *testing.T) {
		var requests atomic.Int32
		server := newStatusServer(t, &requests, func(_ int, w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html>maintenance</html>`))
		})
		defer server.Close()
		ctx := newAccessTokensTestContext(t, server)

		token, err := GetDataplaneToken(ctx)
		require.Error(t, err)
		require.Empty(t, token)

		regionalToken, err := GetRegionalToken(ctx)
		require.Error(t, err)
		require.Empty(t, regionalToken)
	})

	// A success status with no body must never yield an empty token the caller then uses.
	t.Run("204 with no body fails on the missing token", func(t *testing.T) {
		var requests atomic.Int32
		server := newStatusServer(t, &requests, func(_ int, w http.ResponseWriter) {
			w.WriteHeader(http.StatusNoContent)
		})
		defer server.Close()
		ctx := newAccessTokensTestContext(t, server)

		token, err := GetDataplaneToken(ctx)
		require.ErrorContains(t, err, "no data-plane token")
		require.Empty(t, token)

		regionalToken, err := GetRegionalToken(ctx)
		require.ErrorContains(t, err, "no regional token")
		require.Empty(t, regionalToken)
	})
}
