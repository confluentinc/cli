package usage

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	cliv1 "github.com/confluentinc/ccloud-sdk-go-v2/cli/v1"

	"github.com/confluentinc/cli/v4/pkg/httpclient"
)

func TestCollectAgentDetect(t *testing.T) {
	u := New("1.2.3")
	u.CollectAgentDetect()

	// Always-set: Interactive and AgentTables (see agentdetect.Attributes)
	// are never empty, so their presence proves the mapping ran.
	require.NotNil(t, u.Interactive)
	require.NotNil(t, u.AgentTables)
}

func TestCollectRetries(t *testing.T) {
	original := takeRetries
	t.Cleanup(func() { takeRetries = original })

	tests := []struct {
		name    string
		retries httpclient.Retries
		want    Usage
	}{
		{name: "nothing retried", retries: httpclient.Retries{}, want: Usage{}},
		{
			name:    "recovered",
			retries: httpclient.Retries{Count: 2, StatusCode: http.StatusTooManyRequests, Endpoint: "GET kafka/v3/clusters"},
			want: Usage{
				RetryCount:      cliv1.PtrInt32(2),
				RetryStatusCode: cliv1.PtrInt32(http.StatusTooManyRequests),
				RetryEndpoint:   cliv1.PtrString("GET kafka/v3/clusters"),
			},
		},
		{
			name:    "exhausted after a connection error",
			retries: httpclient.Retries{Count: 4, Exhausted: true, Endpoint: "GET org/v2/environments"},
			want: Usage{
				RetryCount:       cliv1.PtrInt32(4),
				RetriesExhausted: cliv1.PtrBool(true),
				RetryStatusCode:  cliv1.PtrInt32(0),
				RetryEndpoint:    cliv1.PtrString("GET org/v2/environments"),
			},
		},
		{
			name:    "Retry-After too long, never retried",
			retries: httpclient.Retries{RetryAfterTooLong: true, StatusCode: http.StatusTooManyRequests, Endpoint: "POST iam/v2/api-keys"},
			want: Usage{
				RetryAfterTooLong: cliv1.PtrBool(true),
				RetryStatusCode:   cliv1.PtrInt32(http.StatusTooManyRequests),
				RetryEndpoint:     cliv1.PtrString("POST iam/v2/api-keys"),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			takeRetries = func() httpclient.Retries { return test.retries }
			u := &Usage{}
			u.CollectRetries()
			require.Equal(t, test.want, *u)
		})
	}
}
