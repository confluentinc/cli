package httpclient

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	plog "github.com/confluentinc/cli/v4/pkg/log"
)

func TestNew_UnsafeTrace(t *testing.T) {
	const sent, returned = "sent-secret", "returned-secret"

	tests := []struct {
		name      string
		level     plog.Level
		omitBody  bool
		logged    []string
		notLogged []string
	}{
		{"below unsafe trace", plog.TRACE, false, nil, []string{sent, "200 OK", returned}},
		{"unsafe trace", plog.UNSAFE_TRACE, false, []string{sent, "200 OK", returned}, nil},
		{"omit body", plog.UNSAFE_TRACE, true, []string{sent, "200 OK"}, []string{returned}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body bytes.Buffer
				if _, err := body.ReadFrom(r.Body); err != nil {
					t.Errorf("could not read the request body: %v", err)
				}
				if body.String() != sent {
					t.Errorf("request body differs from what the client sent: got %q, want %q", body.String(), sent)
				}
				if r.Method != http.MethodPost {
					t.Errorf("request method differs from what the client sent: got %q, want %q", r.Method, http.MethodPost)
				}
				_, _ = w.Write([]byte(returned))
			}))
			t.Cleanup(server.Close)

			original := plog.CliLogger
			t.Cleanup(func() { plog.CliLogger = original })
			var logs bytes.Buffer
			plog.CliLogger = plog.New(plog.ERROR, &logs)
			plog.CliLogger.SetVerbosity(int(test.level))

			cfg, _ := fastConfig(NoRetry)
			cfg.OmitTraceBody = test.omitBody

			resp, err := do(t, New(cfg), http.MethodPost, server.URL, sent)
			require.NoError(t, err)
			require.Equal(t, returned, readBody(t, resp), "response body differs from what the server sent")
			for _, s := range test.logged {
				require.Contains(t, logs.String(), s)
			}
			for _, s := range test.notLogged {
				require.NotContains(t, logs.String(), s)
			}
		})
	}
}
