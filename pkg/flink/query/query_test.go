package query

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	flinkgatewayv1 "github.com/confluentinc/ccloud-sdk-go-v2/flink-gateway/v1"

	"github.com/confluentinc/cli/v4/pkg/flink/test/mock"
	"github.com/confluentinc/cli/v4/pkg/flink/types"
)

const (
	testEnvironmentId  = "env-123456"
	testOrganizationId = "org-123456"
	testStatementName  = "test-statement"
)

// testOptions builds Options whose sleep is a no-op, so backoff never costs wall time.
func testOptions(client *mock.MockGatewayClientInterface) Options {
	return Options{
		Client:         client,
		EnvironmentId:  testEnvironmentId,
		OrganizationId: testOrganizationId,
		sleep:          func(context.Context, time.Duration) error { return nil },
		pollInterval:   time.Millisecond,
	}
}

func schema(columnNames ...string) *flinkgatewayv1.SqlV1ResultSchema {
	columns := make([]flinkgatewayv1.ColumnDetails, len(columnNames))
	for i, name := range columnNames {
		columns[i] = flinkgatewayv1.ColumnDetails{
			Name: name,
			Type: flinkgatewayv1.DataType{Type: "VARCHAR", Nullable: false},
		}
	}
	return &flinkgatewayv1.SqlV1ResultSchema{Columns: &columns}
}

func statement(phase string, traits *flinkgatewayv1.SqlV1StatementTraits) flinkgatewayv1.SqlV1Statement {
	return flinkgatewayv1.SqlV1Statement{
		Name: flinkgatewayv1.PtrString(testStatementName),
		Spec: &flinkgatewayv1.SqlV1StatementSpec{Statement: flinkgatewayv1.PtrString("SELECT * FROM t;")},
		Status: &flinkgatewayv1.SqlV1StatementStatus{
			Phase:  phase,
			Traits: traits,
		},
	}
}

func boundedTraits(columnNames ...string) *flinkgatewayv1.SqlV1StatementTraits {
	return &flinkgatewayv1.SqlV1StatementTraits{
		SqlKind:      flinkgatewayv1.PtrString("SELECT"),
		IsBounded:    flinkgatewayv1.PtrBool(true),
		IsAppendOnly: flinkgatewayv1.PtrBool(true),
		Schema:       schema(columnNames...),
	}
}

// page builds a result page. nextPageToken of "" means the gateway reported no next
// page.
func page(nextPageToken string, rows ...[]any) flinkgatewayv1.SqlV1StatementResult {
	data := make([]any, len(rows))
	for i, row := range rows {
		data[i] = map[string]any{"op": float64(0), "row": row}
	}

	metadata := flinkgatewayv1.ResultListMeta{}
	if nextPageToken != "" {
		next := fmt.Sprintf("https://flink.us-east-1.aws.confluent.cloud/sql/v1/organizations/%s/environments/%s/statements/%s/results?page_token=%s",
			testOrganizationId, testEnvironmentId, testStatementName, nextPageToken)
		metadata.Next = &next
	}

	return flinkgatewayv1.SqlV1StatementResult{
		Metadata: metadata,
		Results:  &flinkgatewayv1.SqlV1StatementResultResults{Data: &data},
	}
}

func rowValues(t *testing.T, result *Result) [][]string {
	t.Helper()
	values := make([][]string, len(result.Rows))
	for i, row := range result.Rows {
		fields := make([]string, len(row.GetFields()))
		for j, field := range row.GetFields() {
			fields[j] = field.ToString()
		}
		values[i] = fields
	}
	return values
}

func TestRunDrainsASinglePage(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id", "status"))

	// One call for await (leaves PENDING immediately), one for drain's
	// end-of-loop refreshStatement — not a per-page phase check.
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil).Times(2)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("", []any{"1", "SHIPPED"}, []any{"2", "PENDING"}), nil)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1", "SHIPPED"}, {"2", "PENDING"}}, rowValues(t, result))
	require.False(t, result.Truncated)
	require.Equal(t, types.COMPLETED, result.Phase())
}

func TestRunStreamsPagesInsteadOfBufferingWhenOnRowsSet(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	running := statement("RUNNING", boundedTraits("id"))
	completed := statement("COMPLETED", boundedTraits("id"))

	gomock.InOrder(
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(running, nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
			Return(page("10", []any{"1"}), nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "10").
			Return(page("", []any{"2"}, []any{"3"}), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil),
	)

	var gotColumns []flinkgatewayv1.ColumnDetails
	var streamed [][]string
	opts := testOptions(client)
	opts.OnSchema = func(columns []flinkgatewayv1.ColumnDetails) error {
		gotColumns = columns
		return nil
	}
	opts.OnRows = func(rows []types.StatementResultRow) error {
		for _, row := range rows {
			fields := make([]string, len(row.GetFields()))
			for j, field := range row.GetFields() {
				fields[j] = field.ToString()
			}
			streamed = append(streamed, fields)
		}
		return nil
	}

	result, err := Run(context.Background(), opts, testStatementName)
	require.NoError(t, err)

	// Rows streamed out; nothing retained in the buffer.
	require.Equal(t, [][]string{{"1"}, {"2"}, {"3"}}, streamed)
	require.Empty(t, result.Rows)
	require.Equal(t, 3, result.RowCount)
	require.Len(t, gotColumns, 1)
	require.Equal(t, "id", gotColumns[0].GetName())
}

func TestRunTruncatesAtMaxRowsWhileStreaming(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id"))

	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil).Times(2)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("", []any{"1"}, []any{"2"}, []any{"3"}), nil)

	var streamed [][]string
	opts := testOptions(client)
	opts.MaxRows = 2
	opts.OnRows = func(rows []types.StatementResultRow) error {
		for _, row := range rows {
			streamed = append(streamed, []string{row.GetFields()[0].ToString()})
		}
		return nil
	}

	result, err := Run(context.Background(), opts, testStatementName)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}, {"2"}}, streamed)
	require.Empty(t, result.Rows)
	require.Equal(t, 2, result.RowCount)
	require.True(t, result.Truncated)
}

func TestRunDrainsEveryPage(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	running := statement("RUNNING", boundedTraits("id"))
	completed := statement("COMPLETED", boundedTraits("id"))

	// Pages are followed purely by token; the statement's phase is only read once
	// up front (await) and once at the end (refreshStatement), not per page.
	gomock.InOrder(
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(running, nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
			Return(page("10", []any{"1"}), nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "10").
			Return(page("20", []any{"2"}), nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "20").
			Return(page("", []any{"3"}), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil),
	)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}, {"2"}, {"3"}}, rowValues(t, result))
	require.Equal(t, types.COMPLETED, result.Phase())
}

// Regression test for a real false positive found running this against staging:
// a bounded, LIMIT-satisfied query delivered every one of the requested rows,
// but the underlying job's phase stayed RUNNING — it never transitions to
// COMPLETED just because the row stream ended. A token-less page must be
// treated as done regardless of phase; there is no "recheck and maybe concede
// incomplete" step anymore, because the token itself is the authoritative
// completion signal.
func TestRunTreatsATokenLessPageAsDoneRegardlessOfPhase(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	running := statement("RUNNING", boundedTraits("id"))

	gomock.InOrder(
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(running, nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
			Return(page("", []any{"1"}), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(running, nil),
	)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}}, rowValues(t, result))
	require.Equal(t, types.RUNNING, result.Phase())
}

// A page with a token but zero rows means "nothing new yet" — keep polling that
// cursor. Only a token-less page means done; an empty page that still hands out
// a token is not the same thing.
func TestRunRetriesEmptyPagesThatStillCarryAToken(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	running := statement("RUNNING", boundedTraits("id"))

	gomock.InOrder(
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(running, nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").Return(page("5"), nil),
		// The empty page triggers a phase check; RUNNING means keep polling.
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(running, nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "5").
			Return(page("", []any{"1"}), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(running, nil),
	)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}}, rowValues(t, result))
}

func TestRunWaitsForPendingStatement(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	pending := statement("PENDING", nil)
	completed := statement("COMPLETED", boundedTraits("id"))

	gomock.InOrder(
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(pending, nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(pending, nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
			Return(page("", []any{"1"}), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil),
	)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}}, rowValues(t, result))
}

func TestRunTruncatesAtMaxRowsAndSaysSo(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id"))

	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil).Times(2)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("10", []any{"1"}, []any{"2"}, []any{"3"}), nil)

	options := testOptions(client)
	options.MaxRows = 2

	result, err := Run(context.Background(), options, testStatementName)
	require.NoError(t, err)
	require.True(t, result.Truncated)
	require.Equal(t, [][]string{{"1"}, {"2"}}, rowValues(t, result))
}

// Exactly MaxRows rows is not a truncation — nothing was dropped.
func TestRunDoesNotReportTruncationWhenRowCountEqualsMaxRows(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id"))

	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil).Times(2)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("", []any{"1"}, []any{"2"}), nil)

	options := testOptions(client)
	options.MaxRows = 2

	result, err := Run(context.Background(), options, testStatementName)
	require.NoError(t, err)
	require.False(t, result.Truncated)
	require.Len(t, result.Rows, 2)
}

func TestRunRejectsAnUnboundedStatement(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	traits := boundedTraits("id")
	traits.IsBounded = flinkgatewayv1.PtrBool(false)

	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		Return(statement("RUNNING", traits), nil)

	options := testOptions(client)
	options.RequireBounded = true

	_, err := Run(context.Background(), options, testStatementName)
	var unbounded *UnboundedError
	require.ErrorAs(t, err, &unbounded)
	require.Equal(t, testStatementName, unbounded.StatementName)
}

// Without RequireBounded the caller opted into draining whatever comes back.
func TestRunAllowsUnboundedStatementWhenNotRequired(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	traits := boundedTraits("id")
	traits.IsBounded = flinkgatewayv1.PtrBool(false)
	completed := statement("COMPLETED", traits)

	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil).Times(2)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("", []any{"1"}), nil)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
}

// A row whose width doesn't match the schema must fail the run — unlike the shell,
// which drops such rows silently.
func TestRunFailsOnRowSchemaMismatch(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id", "status"))

	// Only one call (await): the conversion error short-circuits drain before it
	// ever reaches the token check that would trigger refreshStatement.
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("", []any{"1"}), nil)

	_, err := Run(context.Background(), testOptions(client), testStatementName)
	require.ErrorContains(t, err, "does not match the provided schema")
}

// DDL and INSERT INTO have no result schema; there is nothing to poll.
func TestRunSkipsResultsForStatementWithoutSchema(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	traits := &flinkgatewayv1.SqlV1StatementTraits{SqlKind: flinkgatewayv1.PtrString("CREATE_TABLE")}

	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		Return(statement("COMPLETED", traits), nil)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Empty(t, result.Rows)
	require.Empty(t, result.Columns)
}

// await no longer sleeps through Options.sleep (see wait.PollPhases); a
// cancellation arriving mid-poll must still stop the run. Simulated here by
// cancelling as a side effect of the GetStatement call itself, since
// wait.Poll only checks ctx.Done() between fetches, not sleep.
func TestRunStopsOnCancelledContext(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))

	ctx, cancel := context.WithCancel(context.Background())
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		DoAndReturn(func(string, string, string) (flinkgatewayv1.SqlV1Statement, error) {
			cancel()
			return statement("PENDING", nil), nil
		}).AnyTimes()

	_, err := Run(ctx, testOptions(client), testStatementName)
	require.ErrorIs(t, err, context.Canceled)
}

// The realistic --timeout case: the statement just never leaves PENDING
// in time, with no error at all. wait.Poll's own deadline never fires here
// (it's the 24h placeholder), so this exercises the ctx.Done() branch on a
// context whose deadline elapses naturally rather than one cancelled by a test
// side effect.
func TestRunTimesOutWhileStatementStaysPending(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		Return(statement("PENDING", nil), nil).AnyTimes()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := Run(ctx, testOptions(client), testStatementName)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// Options.pollInterval is a private field defaulted in Run(), same as sleep;
// this exercises that default directly by constructing Options without going
// through testOptions. A statement that is already terminal on the first
// GetStatement call never reaches wait.Poll's ticker, so this also confirms
// the default doesn't itself break the zero-poll case (wait.Poll rejects a
// non-positive PollInterval outright).
func TestRunDefaultsPollInterval(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		Return(statement("COMPLETED", nil), nil)

	_, err := Run(context.Background(), Options{
		Client:         client,
		EnvironmentId:  testEnvironmentId,
		OrganizationId: testOrganizationId,
	}, testStatementName)
	require.NoError(t, err)
}

// GatewayClientInterface takes no context and ignores any deadline the caller
// set (ccloudv2.FlinkGatewayClient builds every request from
// context.Background()). Confirmed against real staging: a GetStatementResults
// call once hung for 49 minutes despite a 2-minute --timeout. callWithContext
// is what makes Run return once ctx fires regardless — this pins that down by
// blocking GetStatementResults forever and asserting Run still returns promptly.
func TestRunReturnsPromptlyWhenResultsCallHangsPastDeadline(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id"))

	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil).AnyTimes()
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		DoAndReturn(func(string, string, string, string) (flinkgatewayv1.SqlV1StatementResult, error) {
			select {} // never returns; the shared client has no way to cancel this
		})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := Run(ctx, testOptions(client), testStatementName)
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, elapsed, time.Second, "Run must not wait for the hung call once ctx fires")
}

// Same as above, for the GetStatement call await() makes.
func TestRunReturnsPromptlyWhenAwaitCallHangsPastDeadline(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		DoAndReturn(func(string, string, string) (flinkgatewayv1.SqlV1Statement, error) {
			select {} // never returns
		}).AnyTimes()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := Run(ctx, testOptions(client), testStatementName)
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, elapsed, time.Second, "Run must not wait for the hung call once ctx fires")
}

// A page-fetch failure is wrapped so the caller can tell it apart from a failure
// reading the statement itself.
func TestRunWrapsResultsFetchErrors(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id"))

	// Only one call (await): a failed fetch returns immediately, before drain
	// ever reaches the token check that would trigger refreshStatement.
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(flinkgatewayv1.SqlV1StatementResult{}, errors.New("page not found"))

	_, err := Run(context.Background(), testOptions(client), testStatementName)
	var resultsErr *ResultsFetchError
	require.ErrorAs(t, err, &resultsErr)
	require.ErrorContains(t, err, "page not found")
}

// A page fetch can succeed but its rows still fail to convert (e.g. an
// unrecognized column type); that failure must be wrapped the same way as a
// network fetch failure, so handleQueryError's ResultsFetchError-specific
// suggestions (404/408) still apply instead of silently degrading to the
// generic fallback.
func TestRunWrapsConversionErrorsTheSameAsResultsFetchErrors(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	badSchema := &flinkgatewayv1.SqlV1ResultSchema{Columns: &[]flinkgatewayv1.ColumnDetails{
		{Name: "id", Type: flinkgatewayv1.DataType{Type: "NOT_A_REAL_TYPE", Nullable: false}},
	}}
	completed := flinkgatewayv1.SqlV1Statement{
		Name: flinkgatewayv1.PtrString(testStatementName),
		Spec: &flinkgatewayv1.SqlV1StatementSpec{Statement: flinkgatewayv1.PtrString("SELECT * FROM t;")},
		Status: &flinkgatewayv1.SqlV1StatementStatus{
			Phase: "COMPLETED",
			Traits: &flinkgatewayv1.SqlV1StatementTraits{
				SqlKind:      flinkgatewayv1.PtrString("SELECT"),
				IsBounded:    flinkgatewayv1.PtrBool(true),
				IsAppendOnly: flinkgatewayv1.PtrBool(true),
				Schema:       badSchema,
			},
		},
	}

	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("", []any{"1"}), nil)

	_, err := Run(context.Background(), testOptions(client), testStatementName)
	var resultsErr *ResultsFetchError
	require.ErrorAs(t, err, &resultsErr)
	require.ErrorContains(t, err, "unsupported result field type")
}

// A GetStatement error while awaiting PENDING is transient by wait.Poll's design
// (matching every other CLI command built on it): it retries rather than
// aborting, so a persistent error surfaces once the caller's own context
// deadline fires, as ctx.Err() rather than the underlying error text. That
// deadline is what --timeout controls, and handleQueryError already turns
// it into a "query timed out" message.
func TestRunSurfacesContextDeadlineOnPersistentAwaitErrors(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		Return(flinkgatewayv1.SqlV1Statement{}, errors.New("unauthorized")).AnyTimes()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := Run(ctx, testOptions(client), testStatementName)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// A transient GetStatement error while awaiting PENDING must not abort the
// run: wait.Poll retries until the statement is fetched successfully.
func TestRunRecoversFromTransientAwaitError(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id"))

	gomock.InOrder(
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
			Return(flinkgatewayv1.SqlV1Statement{}, errors.New("temporary blip")),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
			Return(completed, nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
			Return(completed, nil),
	)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("", []any{"1"}), nil)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}}, rowValues(t, result))
}

// A failed token refresh will not fix itself, so Run must return it as a
// TokenRefreshError at once instead of polling until the deadline, and must not
// call the gateway with the stale token.
func TestRunReturnsTokenRefreshErrorWhileAwaiting(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	refreshes := 0
	opts := testOptions(client)
	opts.RefreshToken = func() error {
		refreshes++
		return errors.New("session expired")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := Run(ctx, opts, testStatementName)

	var tokenErr *TokenRefreshError
	require.ErrorAs(t, err, &tokenErr)
	require.EqualError(t, err, "session expired")
	require.Equal(t, 1, refreshes, "a failed refresh must stop the polling")
}

// A Ctrl-C that arrives with a failed refresh must be reported as the interrupt,
// not as a login error that hides it.
//
// This covers the ordinary case, where wait.Call sees the cancellation first. The
// narrow window in which the refresh error is returned before the cancellation is
// seen cannot be reproduced deterministically; TestRefreshOrInterruptErr covers the
// choice made in that window.
func TestRunPrefersAnInterruptOverARefreshErrorWhileAwaiting(t *testing.T) {
	for range 3 {
		client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
		ctx, cancel := context.WithCancel(context.Background())
		opts := testOptions(client)
		opts.RefreshToken = func() error {
			cancel()
			return errors.New("session expired")
		}

		_, err := Run(ctx, opts, testStatementName)
		cancel()

		require.ErrorIs(t, err, context.Canceled)
		var tokenErr *TokenRefreshError
		require.False(t, errors.As(err, &tokenErr), "the interrupt must not be reported as a refresh failure")
	}
}

func TestRunPrefersAnInterruptOverARefreshErrorWhileDrainingPages(t *testing.T) {
	for range 3 {
		client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
			Return(statement("RUNNING", boundedTraits("id")), nil)

		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		opts := testOptions(client)
		opts.RefreshToken = func() error {
			calls++
			if calls > 1 {
				cancel()
				return errors.New("session expired")
			}
			return nil
		}

		_, err := Run(ctx, opts, testStatementName)
		cancel()

		require.ErrorIs(t, err, context.Canceled)
		var tokenErr *TokenRefreshError
		require.False(t, errors.As(err, &tokenErr), "the interrupt must not be reported as a refresh failure")
	}
}

func TestRefreshOrInterruptErr(t *testing.T) {
	refreshErr := &TokenRefreshError{Err: errors.New("session expired")}
	interruptErr := context.Canceled

	t.Run("the refresh error is reported when nothing interrupted", func(t *testing.T) {
		require.Equal(t, refreshErr, refreshOrInterruptErr(context.Background(), refreshErr, interruptErr))
	})

	t.Run("an interrupt wins over a refresh error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		require.Equal(t, interruptErr, refreshOrInterruptErr(ctx, refreshErr, interruptErr))
	})

	t.Run("a deadline counts as an interrupt too", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		require.Equal(t, context.DeadlineExceeded, refreshOrInterruptErr(ctx, refreshErr, context.DeadlineExceeded))
	})
}

func TestRunReturnsTokenRefreshErrorWhileDrainingPages(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	running := statement("RUNNING", boundedTraits("id"))
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		Return(running, nil)
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").
		Return(page("next", []any{"1"}), nil)

	// The refresh works for the first two calls (await and first page), then
	// fails for the next page, as it does when the session lapses mid-drain.
	calls := 0
	opts := testOptions(client)
	opts.RefreshToken = func() error {
		calls++
		if calls > 2 {
			return errors.New("session expired")
		}
		return nil
	}

	result, err := Run(context.Background(), opts, testStatementName)

	var tokenErr *TokenRefreshError
	require.ErrorAs(t, err, &tokenErr)
	var fetchErr *ResultsFetchError
	require.False(t, errors.As(err, &fetchErr), "a failed refresh is not a failed page fetch")
	require.Equal(t, [][]string{{"1"}}, rowValues(t, result), "rows delivered before the failure are kept")
}

func TestRunDoesNotCallTheGatewayWhenRefreshFails(t *testing.T) {
	// A strict mock with no expectations fails the test on any gateway call.
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	opts := testOptions(client)
	opts.RefreshToken = func() error { return errors.New("session expired") }

	_, err := Run(context.Background(), opts, testStatementName)
	require.Error(t, err)
}

// The statement is RUNNING when schema is read, then goes FAILED while the
// results endpoint keeps returning empty pages that still carry a token. Before
// the fix, drain ignored the phase and polled until the context deadline; it must
// now return once the statement is FAILED so the caller can report the failure.
func TestRunStopsPollingWhenStatementFailsMidDrain(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	running := statement("RUNNING", boundedTraits("id"))
	failed := statement("FAILED", boundedTraits("id"))

	getCalls := 0
	client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).
		DoAndReturn(func(string, string, string) (flinkgatewayv1.SqlV1Statement, error) {
			getCalls++
			if getCalls == 1 {
				return running, nil
			}
			return failed, nil
		}).AnyTimes()
	client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, gomock.Any()).
		Return(page("5"), nil).AnyTimes()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	opts := testOptions(client)
	opts.sleep = func(ctx context.Context, d time.Duration) error { return sleepContext(ctx, time.Millisecond) }

	result, err := Run(ctx, opts, testStatementName)
	require.NotErrorIs(t, err, context.DeadlineExceeded, "kept polling a FAILED statement until the deadline")
	require.NoError(t, err)
	require.Equal(t, types.FAILED, result.Phase())
}

// STOPPED and DELETING behave like FAILED: nothing more will arrive, so drain
// returns and the caller reports the phase.
func TestRunStopsPollingWhenStatementIsStoppedOrDeletedMidDrain(t *testing.T) {
	for _, phase := range []string{"STOPPED", "DELETING"} {
		t.Run(phase, func(t *testing.T) {
			client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
			gomock.InOrder(
				client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(statement("RUNNING", boundedTraits("id")), nil),
				client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").Return(page("5"), nil),
				client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(statement(phase, boundedTraits("id")), nil),
			)

			result, err := Run(context.Background(), testOptions(client), testStatementName)
			require.NoError(t, err)
			require.Equal(t, types.PHASE(phase), result.Phase())
		})
	}
}

// A COMPLETED statement can still have unread pages, so an empty tokened page
// must not end the drain; only the token-less page does.
func TestRunKeepsPollingEmptyPagesWhenStatementIsCompleted(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	completed := statement("COMPLETED", boundedTraits("id"))
	gomock.InOrder(
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").Return(page("5"), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "5").Return(page("", []any{"1"}), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(completed, nil),
	)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}}, rowValues(t, result))
}

// A failed phase refresh is best-effort: drain keeps polling and
// still notices the terminal phase on the next empty page.
func TestRunKeepsPollingWhenMidDrainPhaseRefreshFails(t *testing.T) {
	client := mock.NewMockGatewayClientInterface(gomock.NewController(t))
	gomock.InOrder(
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(statement("RUNNING", boundedTraits("id")), nil),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "").Return(page("5"), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(flinkgatewayv1.SqlV1Statement{}, errors.New("transient")),
		client.EXPECT().GetStatementResults(testEnvironmentId, testStatementName, testOrganizationId, "5").Return(page("5"), nil),
		client.EXPECT().GetStatement(testEnvironmentId, testStatementName, testOrganizationId).Return(statement("FAILED", boundedTraits("id")), nil),
	)

	result, err := Run(context.Background(), testOptions(client), testStatementName)
	require.NoError(t, err)
	require.Equal(t, types.FAILED, result.Phase())
}
