package httpclient

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/hashicorp/go-retryablehttp"
)

// checkRetry decides whether to retry; RetryMax enforces the count. It never returns an error, so a
// response is always handed back untouched.
// Idempotent requests (GET, PUT, DELETE, etc., or a POST marked with MarkReadOnly) can be safely repeated, so
// they're retried even when the server may have processed them; others only when it says it didn't.
func (cfg Config) checkRetry(ctx context.Context, resp *http.Response, err error) (bool, error) {
	st := stateFrom(ctx)
	// Whether the request is safe to retry, determined by operation
	idempotent := st != nil && st.idempotent

	if ctx.Err() != nil {
		return false, nil
	}

	if err != nil {
		if isTLSAlert(err) {
			// The server rejected the handshake (e.g. our client cert); DefaultRetryPolicy below would retry this case.
			return false, nil
		}
		if dnsErr, ok := errors.AsType[*net.DNSError](err); ok && dnsErr.IsNotFound {
			// The name doesn't exist, so retrying won't help; DNS timeouts and temporary failures are still retried
			return false, nil
		}
		// Stops on too many redirects, a bad scheme or header, or an untrusted certificate.
		retry, _ := retryablehttp.DefaultRetryPolicy(ctx, nil, err)
		return retry && idempotent, nil
	}

	retryAfter, hasRetryAfter := parseRetryAfter(resp)
	retry := cfg.evaluateRetryStatus(resp, idempotent, hasRetryAfter)
	if retry && hasRetryAfter && retryAfter > cfg.RetryWaitMax {
		// Only a response that would otherwise be retried counts as stopped by its Retry-After
		if st != nil {
			st.retryAfterTooLong = true
		}
		return false, nil
	}

	return retry, nil
}

// evaluateRetryStatus applies RetryStatus if set, or else the default rules for which responses are retried.
func (cfg Config) evaluateRetryStatus(resp *http.Response, idempotent, hasRetryAfter bool) bool {
	if cfg.RetryStatus != nil {
		return cfg.RetryStatus(resp)
	}

	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusServiceUnavailable:
		return hasRetryAfter || idempotent
	case http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway, http.StatusGatewayTimeout:
		return idempotent
	default:
		return false
	}
}

// isTLSAlert reports a handshake the server rejected, for example over the client certificate.
func isTLSAlert(err error) bool {
	opErr, ok := errors.AsType[*net.OpError](err)
	return ok && opErr.Op == opRemoteError
}

func parseRetryAfter(resp *http.Response) (time.Duration, bool) {
	if resp == nil || (resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusServiceUnavailable) {
		return 0, false
	}
	// With negative bounds, DefaultBackoff returns a negative duration unless it parsed Retry-After.
	retryAfter := retryablehttp.DefaultBackoff(-1, -1, 0, resp)
	return retryAfter, retryAfter >= 0
}
