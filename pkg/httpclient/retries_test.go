package httpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// recordLocal counts requests to the local test servers as Confluent Cloud's, and starts and ends with nothing
// recorded.
func recordLocal(t *testing.T) {
	original := isConfluentHost
	isConfluentHost = func(string) bool { return true }
	TakeRetries()
	t.Cleanup(func() {
		isConfluentHost = original
		TakeRetries()
	})
}

// longRetryAfterServer responds with statuses in order, then repeats the last one. A 429 or 503 asks to wait
// 60s, longer than fastConfig's RetryWaitMax.
func longRetryAfterServer(t *testing.T, statuses ...int) *httptest.Server {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		status := statuses[min(int(attempts.Add(1)), len(statuses))-1]
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "60")
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestRetries_Recovered(t *testing.T) {
	recordLocal(t)
	server, _ := statusServer(t, http.StatusTooManyRequests, http.StatusServiceUnavailable, http.StatusOK)
	cfg, _ := fastConfig(Default)

	resp, err := do(t, New(cfg), http.MethodGet, server.URL+"/kafka/v3/clusters/lkc-123/topics?name=secret", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Equal(t, Retries{Count: 2, StatusCode: http.StatusServiceUnavailable, Endpoint: "GET kafka/v3/clusters"}, TakeRetries())
	require.Equal(t, Retries{}, TakeRetries(), "TakeRetries should start a new count")
}

func TestRetries_Exhausted(t *testing.T) {
	recordLocal(t)
	server, _ := statusServer(t, http.StatusServiceUnavailable)
	cfg, _ := fastConfig(Default)

	resp, err := do(t, New(cfg), http.MethodGet, server.URL+"/org/v2/environments", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)

	require.Equal(t, Retries{Count: cfg.RetryMax, Exhausted: true, StatusCode: http.StatusServiceUnavailable, Endpoint: "GET org/v2/environments"}, TakeRetries())
}

func TestRetries_ExhaustedOnConnectionErrors(t *testing.T) {
	recordLocal(t)
	cfg, _ := fastConfig(Default)

	_, err := do(t, New(cfg), http.MethodGet, closedServerURL()+"/cmk/v2/clusters", "")
	require.Error(t, err)

	require.Equal(t, Retries{Count: cfg.RetryMax, Exhausted: true, StatusCode: 0, Endpoint: "GET cmk/v2/clusters"}, TakeRetries())
}

func TestRetries_RetryAfterTooLong(t *testing.T) {
	t.Run("without retrying", func(t *testing.T) {
		recordLocal(t)
		server := longRetryAfterServer(t, http.StatusTooManyRequests)
		cfg, _ := fastConfig(Default)

		resp, err := do(t, New(cfg), http.MethodPost, server.URL+"/iam/v2/api-keys", "{}")
		require.NoError(t, err)
		require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)

		require.Equal(t, Retries{RetryAfterTooLong: true, StatusCode: http.StatusTooManyRequests, Endpoint: "POST iam/v2/api-keys"}, TakeRetries())
	})

	t.Run("after a retry", func(t *testing.T) {
		recordLocal(t)
		server := longRetryAfterServer(t, http.StatusBadGateway, http.StatusTooManyRequests)
		cfg, _ := fastConfig(Default)

		resp, err := do(t, New(cfg), http.MethodGet, server.URL+"/connect/v1/environments/env-123/clusters", "")
		require.NoError(t, err)
		require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)

		require.Equal(t, Retries{Count: 1, RetryAfterTooLong: true, StatusCode: http.StatusTooManyRequests, Endpoint: "GET connect/v1/environments"}, TakeRetries())
	})

	t.Run("not counted when the client's policy wouldn't retry the response", func(t *testing.T) {
		recordLocal(t)
		server := longRetryAfterServer(t, http.StatusTooManyRequests)
		cfg, _ := fastConfig(Default)
		// Like the Unified Logging client, which never retries a 429
		cfg.RetryStatus = func(resp *http.Response) bool { return resp.StatusCode >= http.StatusInternalServerError }

		resp, err := do(t, New(cfg), http.MethodGet, server.URL+"/logs/v1/search", "")
		require.NoError(t, err)
		require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)

		require.Equal(t, Retries{}, TakeRetries())
	})
}

func TestRetries_NotRetried(t *testing.T) {
	recordLocal(t)
	server, _ := statusServer(t, http.StatusOK)
	cfg, _ := fastConfig(Default)

	_, err := do(t, New(cfg), http.MethodGet, server.URL+"/org/v2/environments", "")
	require.NoError(t, err)

	require.Equal(t, Retries{}, TakeRetries())
}

func TestRetries_NoRetryClientSkipped(t *testing.T) {
	recordLocal(t)
	server, _ := statusServer(t, http.StatusTooManyRequests)
	cfg, _ := fastConfig(NoRetry)

	resp, err := do(t, New(cfg), http.MethodPost, server.URL+"/cli/v1/usages", "{}")
	require.NoError(t, err)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)

	require.Equal(t, Retries{}, TakeRetries())
}

func TestRetries_OtherHostSkipped(t *testing.T) {
	TakeRetries()
	t.Cleanup(func() { TakeRetries() })
	server, attempts := statusServer(t, http.StatusServiceUnavailable, http.StatusOK)
	cfg, _ := fastConfig(Default)

	_, err := do(t, New(cfg), http.MethodGet, server.URL+"/org/v2/environments", "")
	require.NoError(t, err)
	require.Equal(t, int32(2), attempts.Load(), "the request should still be retried")

	require.Equal(t, Retries{}, TakeRetries())
}

func TestRetries_ContextCanceledNotExhausted(t *testing.T) {
	recordLocal(t)
	server, _ := statusServer(t, http.StatusServiceUnavailable)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg, _ := fastConfig(Default)
	var backoffs atomic.Int32
	cfg.random = func() float64 {
		if backoffs.Add(1) == 2 {
			cancel() // ends the request just as the second wait begins
		}
		return 0.5
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/org/v2/environments", nil)
	require.NoError(t, err)
	_, err = New(cfg).Do(req)
	require.ErrorIs(t, err, context.Canceled)

	require.Equal(t, Retries{Count: 1, StatusCode: http.StatusServiceUnavailable, Endpoint: "GET org/v2/environments"}, TakeRetries())
}

func TestRetries_ReportedRequest(t *testing.T) {
	recordLocal(t)
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/iam/v2/users": // recovers after one retry
			if attempts.Add(1)%2 == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/org/v2/environments": // asks to wait too long
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/cmk/v2/clusters": // exhausts its retries
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/connect/v1/environments": // also exhausts its retries, but later
			w.WriteHeader(http.StatusGatewayTimeout)
		}
	}))
	t.Cleanup(server.Close)
	cfg, _ := fastConfig(Default)
	client := New(cfg)

	for _, path := range []string{"/iam/v2/users", "/org/v2/environments"} {
		_, err := do(t, client, http.MethodGet, server.URL+path, "")
		require.NoError(t, err)
	}
	require.Equal(t, Retries{Count: 1, RetryAfterTooLong: true, StatusCode: http.StatusTooManyRequests, Endpoint: "GET org/v2/environments"}, TakeRetries(),
		"a too-long Retry-After is reported over a retried request")

	for _, path := range []string{"/iam/v2/users", "/org/v2/environments", "/cmk/v2/clusters", "/connect/v1/environments"} {
		_, err := do(t, client, http.MethodGet, server.URL+path, "")
		require.NoError(t, err)
	}
	require.Equal(t, Retries{Count: 1 + 2*cfg.RetryMax, Exhausted: true, RetryAfterTooLong: true, StatusCode: http.StatusServiceUnavailable, Endpoint: "GET cmk/v2/clusters"}, TakeRetries(),
		"the first exhausted request is reported")
}

// The terraform-usage/v1 and cli/v1 contracts' pattern for retry_endpoint.
var contractEndpointPattern = regexp.MustCompile(`^[A-Z]+ ([a-z][a-z0-9-]*/v[0-9]+[a-z0-9]*(/[a-z]+(-[a-z]+)*)?|other)$`)

func TestRetryEndpoint(t *testing.T) {
	tests := []struct {
		method string
		url    string
		want   string
	}{
		{http.MethodGet, "https://pkc-123.us-west-2.aws.confluent.cloud/kafka/v3/clusters/lkc-123/topics/my-topic", "GET kafka/v3/clusters"},
		{http.MethodPost, "https://api.confluent.cloud/iam/v2/api-keys?owner=sa-123", "POST iam/v2/api-keys"},
		{http.MethodGet, "https://api.confluent.cloud/connect/v1/environments/env-123/clusters/lkc-123/connectors", "GET connect/v1/environments"},
		{http.MethodGet, "https://flink.us-west-2.aws.confluent.cloud/sql/v1beta1/organizations/0123-4567/environments", "GET sql/v1beta1/organizations"},
		{http.MethodDelete, "https://api.confluent.cloud/iam/v2/service_accounts/sa-123", "DELETE iam/v2"},
		{http.MethodGet, "https://api.confluent.cloud/cmk/v2", "GET cmk/v2"},
		{http.MethodGet, "https://psrc-123.us-west-2.aws.confluent.cloud/subjects/my-subject/versions", "GET other"},
		{http.MethodPost, "https://confluent.cloud/api/access_tokens", "POST other"},
		{http.MethodGet, "https://api.confluent.cloud/v2/metrics/cloud/query", "GET other"},
		{http.MethodGet, "https://api.confluent.cloud/unknown/v1/things", "GET other"},
		{http.MethodGet, "https://api.confluent.cloud/kafka/latest/clusters", "GET other"},
		{"", "https://api.confluent.cloud/org/v2/environments", "GET org/v2/environments"},
		{http.MethodGet, "https://api.confluent.cloud/", "GET other"},
	}

	for _, test := range tests {
		req, err := http.NewRequest(test.method, test.url, nil)
		require.NoError(t, err)
		got := retryEndpoint(req)
		require.Equal(t, test.want, got, test.url)
		require.Regexp(t, contractEndpointPattern, got)
		require.LessOrEqual(t, len(got), 128)
	}
}

func TestIsConfluentHost(t *testing.T) {
	for host, want := range map[string]bool{
		"confluent.cloud":                                   true,
		"api.confluent.cloud":                               true,
		"pkc-123.us-west-2.aws.confluent.cloud":             true,
		"lkc-123.dom.us-east-1.aws.private.confluent.cloud": true,
		"api.stag.cpdev.cloud":                              true,
		"notconfluent.cloud":                                false,
		"confluent.cloud.example.com":                       false,
		"s3.us-west-2.amazonaws.com":                        false,
		"127.0.0.1":                                         false,
	} {
		require.Equal(t, want, isConfluentHost(host), host)
	}
}
