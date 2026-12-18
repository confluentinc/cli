package httpclient

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/hashicorp/go-retryablehttp"
)

// Retries summarizes how the Confluent Cloud API requests made since the last TakeRetries were retried, for the
// usage report.
type Retries struct {
	Count             int    // attempts after each request's first, across all requests
	Exhausted         bool   // a request stopped with no retries left
	RetryAfterTooLong bool   // a request stopped because the server asked to wait longer than RetryWaitMax
	StatusCode        int    // status that last caused a retry of the reported request, or its too-long Retry-After; 0 for no response
	Endpoint          string // the reported request's endpoint (see retryEndpoint); empty when nothing was retried
}

var (
	retriesMu sync.Mutex
	retries   Retries
	// Rank of the reported request: its status and endpoint are the first exhausted request's, or failing that
	// the first one stopped by a too-long Retry-After, or failing that the first retried one's.
	reportedRank int
)

const (
	rankRetried = iota + 1
	rankRetryAfterTooLong
	rankExhausted
)

// TakeRetries returns the retries recorded since the last call and starts a new count, so a session that
// reports usage more than once, such as the Flink shell, reports each report's own.
func TakeRetries() Retries {
	retriesMu.Lock()
	defer retriesMu.Unlock()
	taken := retries
	retries = Retries{}
	reportedRank = 0
	return taken
}

// observed wraps a retry policy to note each attempt's outcome on the request's state.
func observed(checkRetry retryablehttp.CheckRetry) retryablehttp.CheckRetry {
	return func(ctx context.Context, resp *http.Response, err error) (bool, error) {
		retry, checkErr := checkRetry(ctx, resp, err)
		stateFrom(ctx).observe(resp, retry)
		return retry, checkErr
	}
}

// observe notes the outcome of one attempt.
func (st *state) observe(resp *http.Response, retry bool) {
	if st == nil {
		return
	}
	st.wantedRetry = retry
	if retry || st.retryAfterTooLong {
		st.retryStatus = 0
		if resp != nil {
			st.retryStatus = resp.StatusCode
		}
	}
}

// recordRetries folds one finished request into the totals. Clients that never retry (NoRetry) are left out,
// and so are hosts outside Confluent Cloud, which the usage report doesn't describe.
func (t *stateTransport) recordRetries(req *http.Request, st *state) {
	if t.retryMax == 0 || req.URL == nil || !isConfluentHost(req.URL.Hostname()) {
		return
	}

	attempts := st.attempt + 1
	// A request whose context ended during a wait stops with retries left, so it isn't exhausted.
	exhausted := st.wantedRetry && attempts > t.retryMax

	var rank int
	switch {
	case exhausted:
		rank = rankExhausted
	case st.retryAfterTooLong:
		rank = rankRetryAfterTooLong
	case attempts > 1:
		rank = rankRetried
	default:
		return
	}

	retriesMu.Lock()
	defer retriesMu.Unlock()
	retries.Count += attempts - 1
	retries.Exhausted = retries.Exhausted || exhausted
	retries.RetryAfterTooLong = retries.RetryAfterTooLong || st.retryAfterTooLong
	if rank > reportedRank {
		reportedRank = rank
		retries.StatusCode = st.retryStatus
		retries.Endpoint = retryEndpoint(req)
	}
}

// isConfluentHost reports a Confluent Cloud host: prod, or stag and devel. A variable so tests can include their
// local servers.
var isConfluentHost = func(host string) bool {
	return host == "confluent.cloud" || strings.HasSuffix(host, ".confluent.cloud") || strings.HasSuffix(host, ".cpdev.cloud")
}

// apiGroups are the Confluent Cloud API groups the CLI calls, taken from the paths of its ccloud-sdk-go-v2 and
// Schema Registry clients. Each starts paths of the form /<group>/<version>/<collection>, with a fixed collection
// name in third place. A path whose first segment is any other value, such as Schema Registry's
// /subjects/<subject>, may hold a user's name there, so it's reported as "other". So is a group added later,
// until it's listed here.
var apiGroups = map[string]bool{
	"ai": true, "artifact": true, "billing": true, "budget": true, "byok": true, "cam": true, "catalog": true,
	"ccpm": true, "cdx": true, "cmk": true, "configurationcontrol": true, "connect": true, "dek-registry": true,
	"docs-ai": true, "endpoint": true, "fcpm": true, "iam": true, "kafka": true, "kafka-quotas": true,
	"ksqldbcm": true, "logs": true, "networking": true, "org": true, "pim": true, "query": true, "rtce": true,
	"service-quota": true, "sql": true, "srcm": true, "switchover": true, "tableflow": true, "usm": true,
}

var (
	apiVersionSegment = regexp.MustCompile(`^v[0-9]+((alpha|beta)[0-9]+)?$`)
	collectionSegment = regexp.MustCompile(`^[a-z]+(-[a-z]+)*$`)
)

// retryEndpoint names req's endpoint without any value from its URL: the method, then the API group, version and
// top-level collection, as in "GET kafka/v3/clusters". IDs and names only appear after the collection, and the
// query string is dropped. A path outside the known API groups (see apiGroups) is reported as "other" rather
// than risk reporting a name.
func retryEndpoint(req *http.Request) string {
	method := strings.ToUpper(req.Method)
	if method == "" {
		method = http.MethodGet
	}

	segments := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
	if len(segments) < 2 || !apiGroups[segments[0]] || !apiVersionSegment.MatchString(segments[1]) {
		return method + " other"
	}

	endpoint := segments[0] + "/" + segments[1]
	if len(segments) > 2 && collectionSegment.MatchString(segments[2]) {
		endpoint += "/" + segments[2]
	}
	return method + " " + endpoint
}
