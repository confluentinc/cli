package httpclient

import (
	"net/http"
	"net/http/httputil"

	plog "github.com/confluentinc/cli/v4/pkg/log"
)

type traceTransport struct {
	next     http.RoundTripper
	omitBody bool
}

func (t *traceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if plog.CliLogger.Level < plog.UNSAFE_TRACE {
		return t.next.RoundTrip(req)
	}
	if dump, err := httputil.DumpRequestOut(req, true); err == nil {
		plog.CliLogger.UnsafeTrace(string(dump))
	}

	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return resp, err
	}

	dump, err := httputil.DumpResponse(resp, !t.omitBody)
	if err != nil {
		plog.CliLogger.Warnf("Unsafe trace could not dump the response, the response body may be incomplete: %v", err)
		return resp, nil
	}
	plog.CliLogger.UnsafeTrace(string(dump))
	return resp, nil
}
