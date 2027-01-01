package flink

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	josejwt "github.com/go-jose/go-jose/v4/jwt"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/pretty"
	"gopkg.in/yaml.v3"

	ccloudv1 "github.com/confluentinc/ccloud-sdk-go-v1-public"
	flinkgatewayv1 "github.com/confluentinc/ccloud-sdk-go-v2/flink-gateway/v1"

	"github.com/confluentinc/cli/v4/pkg/ccloudv2"
	pcmd "github.com/confluentinc/cli/v4/pkg/cmd"
	cliconfig "github.com/confluentinc/cli/v4/pkg/config"
	"github.com/confluentinc/cli/v4/pkg/errors"
	flinkerror "github.com/confluentinc/cli/v4/pkg/errors/flink"
	"github.com/confluentinc/cli/v4/pkg/flink/query"
	"github.com/confluentinc/cli/v4/pkg/flink/types"
	"github.com/confluentinc/cli/v4/pkg/log"
	pmock "github.com/confluentinc/cli/v4/pkg/mock"
	"github.com/confluentinc/cli/v4/pkg/output"
	testserver "github.com/confluentinc/cli/v4/test/test-server"
)

func TestResolveDisplayCap(t *testing.T) {
	tests := []struct {
		name           string
		format         output.Format
		maxRowsChanged bool
		maxRows        int
		wantCap        int
		wantHumanCap   bool
	}{
		{"human default caps at 100", output.Human, false, 0, defaultHumanRows, true},
		{"human with explicit --max-rows uses it", output.Human, true, 50, 50, false},
		{"json stays uncapped by default", output.JSON, false, 0, 0, false},
		{"yaml stays uncapped by default", output.YAML, false, 0, 0, false},
		{"yaml with explicit --max-rows uses it", output.YAML, true, 200, 200, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCap, gotHumanCap := resolveDisplayCap(tt.format, tt.maxRowsChanged, tt.maxRows)
			require.Equal(t, tt.wantCap, gotCap)
			require.Equal(t, tt.wantHumanCap, gotHumanCap)
		})
	}
}

func TestResolveDatabase(t *testing.T) {
	newDBCmd := func(database string) *cobra.Command {
		cmd := &cobra.Command{}
		cmd.Flags().String("database", "", "")
		if database != "" {
			require.NoError(t, cmd.Flags().Set("database", database))
		}
		return cmd
	}

	commandWithActiveCluster := func(activeCluster string) *queryCommand {
		return newTestCommand(&cliconfig.Context{KafkaClusterContext: &cliconfig.KafkaClusterContext{ActiveKafkaCluster: activeCluster}})
	}

	c := commandWithActiveCluster("")

	got, err := c.resolveDatabase(newDBCmd(""))
	require.NoError(t, err)
	require.Empty(t, got)

	got, err = c.resolveDatabase(newDBCmd("lkc-database"))
	require.NoError(t, err)
	require.Equal(t, "lkc-database", got)

	// Neither flag given: falls back to the active Kafka cluster context, same
	// "flag, then context" chain environment and compute pool follow.
	c = commandWithActiveCluster("lkc-context-default")
	got, err = c.resolveDatabase(newDBCmd(""))
	require.NoError(t, err)
	require.Equal(t, "lkc-context-default", got)

	// An explicit --database still wins over the context default.
	got, err = c.resolveDatabase(newDBCmd("lkc-explicit"))
	require.NoError(t, err)
	require.Equal(t, "lkc-explicit", got)
}

func TestResolveSQL(t *testing.T) {
	newSQLCmd := func(sqlFlagValue, fileFlagValue string) *cobra.Command {
		cmd := &cobra.Command{}
		cmd.Flags().String("sql", "", "")
		cmd.Flags().String("file", "", "")
		if sqlFlagValue != "" {
			require.NoError(t, cmd.Flags().Set("sql", sqlFlagValue))
		}
		if fileFlagValue != "" {
			require.NoError(t, cmd.Flags().Set("file", fileFlagValue))
		}
		return cmd
	}

	sql, err := resolveSQL(newSQLCmd("SELECT 1", ""))
	require.NoError(t, err)
	require.Equal(t, "SELECT 1", sql)

	sqlFile := filepath.Join(t.TempDir(), "query.sql")
	require.NoError(t, os.WriteFile(sqlFile, []byte("SELECT 3"), 0o600))
	sql, err = resolveSQL(newSQLCmd("", sqlFile))
	require.NoError(t, err)
	require.Equal(t, "SELECT 3", sql)

	// A byte order mark at the start of the file is dropped.
	bomFile := filepath.Join(t.TempDir(), "bom.sql")
	require.NoError(t, os.WriteFile(bomFile, []byte("\uFEFFSELECT 3"), 0o600))
	sql, err = resolveSQL(newSQLCmd("", bomFile))
	require.NoError(t, err)
	require.Equal(t, "SELECT 3", sql)

	_, err = resolveSQL(newSQLCmd("", "/nonexistent/query.sql"))
	require.ErrorContains(t, err, "failed to read the SQL statement")

	// --sql wins if it's ever called with both set (cobra's flag-group
	// validation should have already rejected this, but resolveSQL doesn't rely
	// on that alone — see the empty-string case below).
	sql, err = resolveSQL(newSQLCmd("SELECT 1", sqlFile))
	require.NoError(t, err)
	require.Equal(t, "SELECT 1", sql)

	// cobra's MarkFlagsOneRequired only checks whether a flag was Set(), not
	// whether its value is non-empty, so `--sql ""` (e.g. from an unset shell
	// variable) passes flag-group validation with neither flag usably set.
	_, err = resolveSQL(newSQLCmd("", ""))
	require.ErrorContains(t, err, "the SQL statement is empty")

	// A whitespace-only --sql is treated the same as empty.
	_, err = resolveSQL(newSQLCmd("   \n\t ", ""))
	require.ErrorContains(t, err, "the SQL statement is empty")

	// A --file pointing at an empty (or whitespace-only) file: os.ReadFile
	// succeeds with no error, so this must be caught by the same emptiness check,
	// not silently submit an empty statement to the gateway.
	emptyFile := filepath.Join(t.TempDir(), "empty.sql")
	require.NoError(t, os.WriteFile(emptyFile, []byte("  \n"), 0o600))
	_, err = resolveSQL(newSQLCmd("", emptyFile))
	require.ErrorContains(t, err, "the SQL statement is empty")
}

func newTestCommand(ctx *cliconfig.Context) *queryCommand {
	return &queryCommand{AuthenticatedCLICommand: &pcmd.AuthenticatedCLICommand{
		CLICommand: &pcmd.CLICommand{Version: pmock.NewVersionMock()},
		Context:    ctx,
	}}
}

func newTestContext(platformServer, authToken string) *cliconfig.Context {
	return &cliconfig.Context{
		Platform:  &cliconfig.Platform{Server: platformServer},
		State:     &cliconfig.ContextState{AuthToken: authToken},
		LastOrgId: "org-1",
	}
}

func TestBuildQueryProperties(t *testing.T) {
	tests := []struct {
		name     string
		catalog  string
		database string
		flags    []string
		expected map[string]string
		wantErr  bool
	}{
		{
			name:    "catalog and default snapshot mode, no database",
			catalog: "env-123",
			expected: map[string]string{
				"sql.current-catalog": "env-123",
				"sql.snapshot.mode":   "now",
			},
		},
		{
			name:     "database is included when set",
			catalog:  "env-123",
			database: "my-cluster",
			expected: map[string]string{
				"sql.current-catalog":  "env-123",
				"sql.snapshot.mode":    "now",
				"sql.current-database": "my-cluster",
			},
		},
		{
			name:    "property flag cannot override the snapshot mode",
			catalog: "env-123",
			flags:   []string{"sql.snapshot.mode=earliest"},
			wantErr: true,
		},
		{
			name:    "property flag redundantly setting the snapshot mode to its default is allowed",
			catalog: "env-123",
			flags:   []string{"sql.snapshot.mode=now"},
			expected: map[string]string{
				"sql.current-catalog": "env-123",
				"sql.snapshot.mode":   "now",
			},
		},
		{
			name:    "malformed property flag is rejected",
			catalog: "env-123",
			flags:   []string{"not-a-key-value-pair"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.Flags().StringSlice("property", []string{}, "")
			for _, f := range tt.flags {
				require.NoError(t, cmd.Flags().Set("property", f))
			}

			c := newTestCommand(nil)
			got, err := c.buildQueryProperties(cmd, tt.catalog, tt.database)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.expected, got)
		})
	}
}

func testColumns() []flinkgatewayv1.ColumnDetails {
	return []flinkgatewayv1.ColumnDetails{
		{Name: "id", Type: flinkgatewayv1.DataType{Type: "INTEGER"}},
		{Name: "status", Type: flinkgatewayv1.DataType{Type: "VARCHAR"}},
	}
}

func testRow() types.StatementResultRow {
	return types.StatementResultRow{
		Operation: types.Insert,
		Fields: []types.StatementResultField{
			types.AtomicStatementResultField{Type: types.Integer, Value: "1021"},
			types.AtomicStatementResultField{Type: types.Varchar, Value: "SHIPPED"},
		},
	}
}

func TestQueryStreamers(t *testing.T) {
	run := func(t *testing.T, s resultStreamer, columns []flinkgatewayv1.ColumnDetails, rows []types.StatementResultRow) {
		t.Helper()
		require.NoError(t, s.setColumns(columns))
		if len(rows) > 0 {
			require.NoError(t, s.writeRows(rows))
		}
		require.NoError(t, s.close())
	}

	t.Run("json is a bare array of rows, no envelope", func(t *testing.T) {
		var buf bytes.Buffer
		run(t, newSerialStreamer(&buf, jsonRenderer{}), testColumns(), []types.StatementResultRow{testRow()})
		out := buf.String()
		require.Contains(t, out, `"id": 1021`)
		require.NotContains(t, out, "phase")
		require.NotContains(t, out, "columns")
	})

	t.Run("yaml is a bare list of rows, no envelope", func(t *testing.T) {
		var buf bytes.Buffer
		run(t, newSerialStreamer(&buf, yamlRenderer{}), testColumns(), []types.StatementResultRow{testRow()})
		out := buf.String()
		require.Contains(t, out, "- id: 1021")
		require.NotContains(t, out, "phase:")
		require.NotContains(t, out, "columns:")
	})

	// No rows: still emit an empty array/list (not null) so consumers can iterate
	// the result unconditionally.
	t.Run("json with no rows is an empty array", func(t *testing.T) {
		var buf bytes.Buffer
		run(t, newSerialStreamer(&buf, jsonRenderer{}), testColumns(), nil)
		var got []any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
		require.Equal(t, []any{}, got)
	})

	t.Run("yaml with no rows is an empty list", func(t *testing.T) {
		var buf bytes.Buffer
		run(t, newSerialStreamer(&buf, yamlRenderer{}), testColumns(), nil)
		var got []any
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &got))
		require.Equal(t, []any{}, got)
	})

	// Schema-less statement (DDL/INSERT INTO): query.Run returns before OnSchema
	// fires, so setColumns is never called and close runs on a fresh streamer. It
	// must still emit [] rather than nothing.
	t.Run("json schema-less (setColumns never called) is an empty array", func(t *testing.T) {
		var buf bytes.Buffer
		s := newSerialStreamer(&buf, jsonRenderer{})
		require.NoError(t, s.close())
		require.Equal(t, "[]\n", buf.String())
	})

	t.Run("yaml schema-less (setColumns never called) is an empty list", func(t *testing.T) {
		var buf bytes.Buffer
		s := newSerialStreamer(&buf, yamlRenderer{})
		require.NoError(t, s.close())
		require.Equal(t, "[]\n", buf.String())
	})
}

// TestEmitResultStreamedPhaseError covers how a streamed (-o json) run ends when
// the statement's terminal phase is an error: with no rows written, stdout stays
// empty (no stray "[]"); once rows were written, close() still terminates the
// array so the output stays parseable; a successful empty run still emits "[]".
func TestEmitResultStreamedPhaseError(t *testing.T) {
	const name = "stmt-1"
	resultWithPhase := func(phase string) *query.Result {
		return &query.Result{Statement: flinkgatewayv1.SqlV1Statement{
			Status: &flinkgatewayv1.SqlV1StatementStatus{Phase: phase},
		}}
	}
	emit := func(result *query.Result, s *serialStreamer) error {
		announceStop := false
		return (&queryCommand{}).emitResult(name, result, s, 0, false, &announceStop)
	}

	for _, phase := range []string{"FAILED", "STOPPED", "DELETING"} {
		t.Run(phase+" with no rows leaves stdout empty", func(t *testing.T) {
			var buf bytes.Buffer
			s := newSerialStreamer(&buf, jsonRenderer{})
			require.NoError(t, s.setColumns(testColumns()))

			err := emit(resultWithPhase(phase), s)
			require.Error(t, err)
			require.Empty(t, buf.String())
		})
	}

	t.Run("FAILED after rows were written still terminates the array", func(t *testing.T) {
		var buf bytes.Buffer
		s := newSerialStreamer(&buf, jsonRenderer{})
		require.NoError(t, s.setColumns(testColumns()))
		require.NoError(t, s.writeRows([]types.StatementResultRow{testRow()}))

		err := emit(resultWithPhase("FAILED"), s)
		require.Error(t, err)

		var got []map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &got), buf.String())
		require.Len(t, got, 1)
	})

	t.Run("successful run with no rows still emits an empty array", func(t *testing.T) {
		var buf bytes.Buffer
		s := newSerialStreamer(&buf, jsonRenderer{})
		require.NoError(t, s.setColumns(testColumns()))

		err := emit(resultWithPhase("COMPLETED"), s)
		require.NoError(t, err)
		require.Equal(t, "[]\n", buf.String())
	})
}

// TestPrintHumanTable covers the buffered -o human renderer (json/yaml stream, but
// the table needs the full row set to align columns, so it stays buffered).
func TestPrintHumanTable(t *testing.T) {
	newResult := func(columns []flinkgatewayv1.ColumnDetails, rows []types.StatementResultRow) *query.Result {
		return &query.Result{
			Statement: flinkgatewayv1.SqlV1Statement{Status: &flinkgatewayv1.SqlV1StatementStatus{Phase: "COMPLETED"}},
			Columns:   columns,
			Rows:      rows,
		}
	}

	t.Run("renders rows, no Operation column for append-only", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, printHumanResult(&buf, "stmt", newResult(testColumns(), []types.StatementResultRow{testRow()}), true, true))
		out := buf.String()
		require.Contains(t, out, "1021")
		require.Contains(t, out, "SHIPPED")
		require.NotContains(t, out, "Operation")
	})

	t.Run("shows the Operation column for a changelog", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, printHumanResult(&buf, "stmt", newResult(testColumns(), []types.StatementResultRow{testRow()}), false, true))
		require.Contains(t, buf.String(), "Operation")
	})

	t.Run("no rows writes nothing to stdout", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, printHumanResult(&buf, "stmt", newResult(testColumns(), nil), true, true))
		require.Empty(t, buf.String())
	})

	t.Run("escapes control chars in values", func(t *testing.T) {
		var buf bytes.Buffer
		rows := []types.StatementResultRow{{
			Operation: types.Insert,
			Fields: []types.StatementResultField{
				types.AtomicStatementResultField{Type: types.Integer, Value: "1021"},
				types.AtomicStatementResultField{Type: types.Varchar, Value: "\x1b[0;31mred\x1b[0m"},
			},
		}}
		require.NoError(t, printHumanResult(&buf, "stmt", newResult(testColumns(), rows), true, true))
		out := buf.String()
		require.NotContains(t, out, "\x1b")
		require.Contains(t, out, `\x1b[0;31mred\x1b[0m`)
	})

	t.Run("escapes control chars in headers", func(t *testing.T) {
		var buf bytes.Buffer
		columns := []flinkgatewayv1.ColumnDetails{{Name: "\x1b[31minjected\x1b[0m", Type: flinkgatewayv1.DataType{Type: "INTEGER"}}}
		rows := []types.StatementResultRow{{
			Operation: types.Insert,
			Fields:    []types.StatementResultField{types.AtomicStatementResultField{Type: types.Integer, Value: "1"}},
		}}
		require.NoError(t, printHumanResult(&buf, "stmt", newResult(columns, rows), true, true))
		out := buf.String()
		require.NotContains(t, out, "\x1b")
		require.Contains(t, out, `\x1b[31minjected\x1b[0m`)
	})
}
func TestEscapeControlChars(t *testing.T) {
	require.Equal(t, "hello", escapeControlChars("hello"))
	require.Equal(t, `\x1b[0;31mred\x1b[0m`, escapeControlChars("\x1b[0;31mred\x1b[0m"))
	// Tab is a legitimate data character and passes through unescaped.
	require.Equal(t, "a\tb", escapeControlChars("a\tb"))
	// Newline and carriage return stay escaped: raw in a table cell they break
	// the layout or inject fake rows.
	require.Equal(t, `a\x0ab`, escapeControlChars("a\nb"))
	require.Equal(t, `a\x0db`, escapeControlChars("a\rb"))
}

// fakeJwtValidator lets tests control whether refreshGatewayToken thinks a token
// is still valid without needing a real signed JWT. It judges by the token the
// context carries, so the dataplane token and the session token can differ.
type fakeJwtValidator struct {
	// invalid lists the tokens Validate rejects; every other token is valid.
	invalid map[string]bool
}

func (f fakeJwtValidator) Validate(ctx *cliconfig.Context) error {
	if f.invalid[ctx.GetAuthToken()] {
		return errors.New("expired")
	}
	return nil
}

// tokenExchangeServer stands in for the platform: it records every request path
// and the bearer token each one carried, and answers /api/sessions (session
// renewal) and /api/access_tokens (dataplane exchange) from the given handlers.
type tokenExchangeServer struct {
	*httptest.Server
	paths   []string
	bearers map[string]string
}

func newTokenExchangeServer(t *testing.T, sessions, accessTokens http.HandlerFunc) *tokenExchangeServer {
	t.Helper()
	s := &tokenExchangeServer{bearers: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.paths = append(s.paths, r.URL.Path)
		s.bearers[r.URL.Path] = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sessions":
			sessions(w, r)
		case "/api/access_tokens":
			accessTokens(w, r)
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

// signedToken returns a JWT whose exp is the given offset from now. The
// signature is irrelevant: the CLI reads claims without verifying them.
func signedToken(t *testing.T, expiresIn time.Duration) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: []byte("test-signing-key-0123456789abcdef")}, nil)
	require.NoError(t, err)
	token, err := josejwt.Signed(signer).Claims(map[string]any{"exp": time.Now().Add(expiresIn).Unix()}).Serialize()
	require.NoError(t, err)
	return token
}

func TestRefreshGatewayTokenKeepsAUsableToken(t *testing.T) {
	// The refresh runs about a minute before expiry, so a failure then must not
	// end the query while the current token still works.
	for name, tc := range map[string]struct {
		expiresIn time.Duration
		wantErr   bool
	}{
		"failed refresh with 30s left keeps the token and succeeds": {30 * time.Second, false},
		"failed refresh with an expired token fails":                {-time.Second, true},
	} {
		t.Run(name, func(t *testing.T) {
			dataplane := signedToken(t, tc.expiresIn)
			server := newTokenExchangeServer(t, respond(500, ""), respond(http.StatusBadRequest, `{"message":"nope"}`))
			ctx := newTestContext(server.URL, "session")
			c := newTestCommand(ctx)
			client := ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", dataplane)

			err := c.refreshGatewayToken(client, fakeJwtValidator{invalid: map[string]bool{dataplane: true}})()
			if tc.wantErr {
				require.ErrorContains(t, err, "status 400: nope")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, dataplane, client.AuthToken, "a failed refresh must keep the old gateway token")
		})
	}
}

func TestRefreshGatewayTokenBacksOffAfterAFailure(t *testing.T) {
	newCommand := func(accessTokens http.HandlerFunc) (*queryCommand, *tokenExchangeServer) {
		server := newTokenExchangeServer(t, respond(500, ""), accessTokens)
		return newTestCommand(newTestContext(server.URL, "session")), server
	}

	t.Run("a failed refresh with a usable token is not retried within the interval", func(t *testing.T) {
		dataplane := signedToken(t, 30*time.Second)
		c, server := newCommand(respond(http.StatusBadRequest, `{"message":"nope"}`))
		client := ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", dataplane)
		refresh := c.refreshGatewayToken(client, fakeJwtValidator{invalid: map[string]bool{dataplane: true}})

		require.NoError(t, refresh())
		require.NoError(t, refresh())
		require.NoError(t, refresh())
		require.Equal(t, []string{"/api/access_tokens"}, server.paths, "only the first call may reach the platform")
	})

	t.Run("the refresh is retried once the interval has passed", func(t *testing.T) {
		dataplane := signedToken(t, 30*time.Second)
		c, server := newCommand(respond(http.StatusBadRequest, `{"message":"nope"}`))
		client := ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", dataplane)
		refresh := c.refreshGatewayToken(client, fakeJwtValidator{invalid: map[string]bool{dataplane: true}})

		require.NoError(t, refresh())
		c.lastRefreshFailure = time.Now().Add(-refreshRetryInterval - time.Second)
		require.NoError(t, refresh())
		require.Len(t, server.paths, 2)
	})

	t.Run("a token about to lapse is retried despite the interval", func(t *testing.T) {
		dataplane := signedToken(t, 5*time.Second)
		c, server := newCommand(respond(http.StatusBadRequest, `{"message":"nope"}`))
		client := ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", dataplane)
		refresh := c.refreshGatewayToken(client, fakeJwtValidator{invalid: map[string]bool{dataplane: true}})

		require.NoError(t, refresh())
		require.NoError(t, refresh())
		require.Len(t, server.paths, 2, "waiting out the interval would send a call with a token about to expire")
	})

	t.Run("an expired token is always refreshed, whatever the last failure", func(t *testing.T) {
		dataplane := signedToken(t, -time.Second)
		c, server := newCommand(respond(http.StatusBadRequest, `{"message":"nope"}`))
		c.lastRefreshFailure = time.Now()
		client := ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", dataplane)

		err := c.refreshGatewayToken(client, fakeJwtValidator{invalid: map[string]bool{dataplane: true}})()
		require.ErrorContains(t, err, "status 400: nope")
		require.Len(t, server.paths, 1)
	})

	t.Run("a successful refresh clears the failure", func(t *testing.T) {
		dataplane := signedToken(t, 30*time.Second)
		c, _ := newCommand(respond(200, `{"token":"new-dataplane-token"}`))
		c.lastRefreshFailure = time.Now().Add(-refreshRetryInterval - time.Second)
		client := ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", dataplane)

		require.NoError(t, c.refreshGatewayToken(client, fakeJwtValidator{invalid: map[string]bool{dataplane: true}})())
		require.Equal(t, "new-dataplane-token", client.AuthToken)
		require.True(t, c.lastRefreshFailure.IsZero())
	})
}

func TestRefreshGatewayToken(t *testing.T) {
	const (
		oldDataplane = "old-dataplane-token"
		oldSession   = "old-session-token"
	)
	dataplaneExpired := fakeJwtValidator{invalid: map[string]bool{oldDataplane: true}}
	bothExpired := fakeJwtValidator{invalid: map[string]bool{oldDataplane: true, oldSession: true}}

	newCommand := func(server *tokenExchangeServer, refreshToken string) (*queryCommand, *ccloudv2.FlinkGatewayClient) {
		ctx := newTestContext(server.URL, oldSession)
		ctx.State.AuthRefreshToken = refreshToken
		return newTestCommand(ctx), ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", oldDataplane)
	}

	t.Run("valid dataplane token is left alone", func(t *testing.T) {
		server := newTokenExchangeServer(t, respond(500, ""), respond(500, ""))
		c, client := newCommand(server, "refresh")

		require.NoError(t, c.refreshGatewayToken(client, fakeJwtValidator{})())
		require.Equal(t, oldDataplane, client.AuthToken)
		require.Empty(t, server.paths)
	})

	t.Run("expired dataplane token with a valid session is exchanged without renewing the session", func(t *testing.T) {
		server := newTokenExchangeServer(t, respond(500, ""), respond(200, `{"token":"new-dataplane-token"}`))
		c, client := newCommand(server, "refresh")

		require.NoError(t, c.refreshGatewayToken(client, dataplaneExpired)())
		require.Equal(t, "new-dataplane-token", client.AuthToken)
		require.Equal(t, []string{"/api/access_tokens"}, server.paths, "a valid session must not be renewed")
		require.Equal(t, "Bearer "+oldSession, server.bearers["/api/access_tokens"])
		require.Equal(t, oldSession, c.Context.GetAuthToken())
	})

	t.Run("expired session is renewed and the exchange uses the renewed session", func(t *testing.T) {
		server := newTokenExchangeServer(t,
			respond(200, `{"token":"new-session-token","refresh_token":"new-refresh"}`),
			respond(200, `{"token":"new-dataplane-token"}`))
		c, client := newCommand(server, "refresh")

		require.NoError(t, c.refreshGatewayToken(client, bothExpired)())
		require.Equal(t, []string{"/api/sessions", "/api/access_tokens"}, server.paths)
		require.Equal(t, "Bearer new-session-token", server.bearers["/api/access_tokens"])
		require.Equal(t, "new-dataplane-token", client.AuthToken)
		require.Equal(t, "new-session-token", c.Context.GetAuthToken())
		require.Equal(t, "new-refresh", c.Context.GetAuthRefreshToken())
		require.Nil(t, c.Context.Config, "the renewed session is kept in memory; a save would need a config")
	})

	t.Run("a renewed session is not renewed again on the next refresh", func(t *testing.T) {
		server := newTokenExchangeServer(t,
			respond(200, `{"token":"new-session-token","refresh_token":"new-refresh"}`),
			respond(200, `{"token":"new-dataplane-token"}`))
		c, client := newCommand(server, "refresh")
		refresh := c.refreshGatewayToken(client, bothExpired)

		require.NoError(t, refresh())
		client.AuthToken = oldDataplane // the next dataplane token lapses too
		require.NoError(t, refresh())
		require.Equal(t, []string{"/api/sessions", "/api/access_tokens", "/api/access_tokens"}, server.paths)
	})

	t.Run("expired session without a refresh token asks the user to log in", func(t *testing.T) {
		server := newTokenExchangeServer(t, respond(500, ""), respond(500, ""))
		c, client := newCommand(server, "")

		err := c.refreshGatewayToken(client, bothExpired)()
		require.ErrorContains(t, err, "session token expired and cannot be renewed")
		require.Contains(t, errors.DisplaySuggestionsMessage(err), "confluent login")
		require.Equal(t, oldDataplane, client.AuthToken, "a failed refresh must keep the old gateway token")
		require.Empty(t, server.paths)
	})

	t.Run("failed session renewal asks the user to log in and keeps the old tokens", func(t *testing.T) {
		server := newTokenExchangeServer(t, respond(403, `{}`), respond(500, ""))
		c, client := newCommand(server, "refresh")

		err := c.refreshGatewayToken(client, bothExpired)()
		require.ErrorContains(t, err, "session token expired and renewal failed")
		require.Contains(t, errors.DisplaySuggestionsMessage(err), "confluent login")
		require.Equal(t, oldDataplane, client.AuthToken)
		require.Equal(t, []string{"/api/sessions"}, server.paths, "the exchange must not run after a failed renewal")
	})

	// An MFA refresh token belongs to the MFA provider, not to /api/sessions. It
	// must be exchanged there for an ID token first, as a command start does.
	newMFACommand := func(server *tokenExchangeServer) (*queryCommand, *ccloudv2.FlinkGatewayClient) {
		c, client := newCommand(server, "mfa-refresh")
		c.Context.IsMFA = true
		c.Context.State.Auth = &cliconfig.AuthConfig{User: &ccloudv1.User{Email: "user@example.com"}}
		return c, client
	}
	stubMFAProvider := func(t *testing.T, refresh func(authURL, refreshToken, email string) (string, string, error)) {
		orig := sessionProviders.MFA
		sessionProviders.MFA = refresh
		t.Cleanup(func() { sessionProviders.MFA = orig })
	}

	t.Run("an MFA session is renewed through the MFA provider", func(t *testing.T) {
		var sessionsBody string
		server := newTokenExchangeServer(t,
			func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				sessionsBody = string(body)
				_, _ = w.Write([]byte(`{"token":"new-session-token"}`))
			},
			respond(200, `{"token":"new-dataplane-token"}`))
		c, client := newMFACommand(server)
		var gotURL, gotRefresh, gotEmail string
		stubMFAProvider(t, func(authURL, refreshToken, email string) (string, string, error) {
			gotURL, gotRefresh, gotEmail = authURL, refreshToken, email
			return "mfa-id-token", "new-mfa-refresh", nil
		})

		require.NoError(t, c.refreshGatewayToken(client, bothExpired)())
		require.Equal(t, server.URL, gotURL)
		require.Equal(t, "mfa-refresh", gotRefresh)
		require.Equal(t, "user@example.com", gotEmail)
		// The SDK picks the body's field casing, so check values rather than keys.
		require.Contains(t, sessionsBody, `"mfa-id-token"`)
		require.Contains(t, sessionsBody, `"org-1"`)
		require.NotContains(t, sessionsBody, "mfa-refresh", "the MFA refresh token must not go to /api/sessions")
		require.Equal(t, []string{"/api/sessions", "/api/access_tokens"}, server.paths)
		require.Equal(t, "Bearer new-session-token", server.bearers["/api/access_tokens"])
		require.Equal(t, "new-session-token", c.Context.GetAuthToken())
		require.Equal(t, "new-mfa-refresh", c.Context.GetAuthRefreshToken())
		require.Equal(t, "new-dataplane-token", client.AuthToken)
	})

	t.Run("a failed MFA provider refresh asks the user to log in and skips the platform", func(t *testing.T) {
		server := newTokenExchangeServer(t, respond(500, ""), respond(500, ""))
		c, client := newMFACommand(server)
		stubMFAProvider(t, func(string, string, string) (string, string, error) {
			return "", "", errors.New("invalid_grant")
		})

		err := c.refreshGatewayToken(client, bothExpired)()
		require.ErrorContains(t, err, "session token expired and renewal failed")
		require.Contains(t, errors.DisplaySuggestionsMessage(err), "confluent login")
		require.Empty(t, server.paths)
		require.Equal(t, oldSession, c.Context.GetAuthToken())
		require.Equal(t, "mfa-refresh", c.Context.GetAuthRefreshToken())
		require.Equal(t, oldDataplane, client.AuthToken)
	})

	t.Run("an empty session token from an MFA renewal is a failure", func(t *testing.T) {
		server := newTokenExchangeServer(t, respond(200, `{}`), respond(500, ""))
		c, client := newMFACommand(server)
		stubMFAProvider(t, func(string, string, string) (string, string, error) {
			return "mfa-id-token", "new-mfa-refresh", nil
		})

		err := c.refreshGatewayToken(client, bothExpired)()
		require.ErrorContains(t, err, "session token expired and renewal failed")
		require.Equal(t, []string{"/api/sessions"}, server.paths)
		require.Equal(t, oldSession, c.Context.GetAuthToken())
		require.Equal(t, "new-mfa-refresh", c.Context.GetAuthRefreshToken(), "the provider already spent the old refresh token")
	})

	newSSOCommand := func(server *tokenExchangeServer) (*queryCommand, *ccloudv2.FlinkGatewayClient) {
		c, client := newCommand(server, "sso-refresh")
		c.Context.State.Auth = &cliconfig.AuthConfig{User: &ccloudv1.User{Email: "user@example.com", AuthType: ccloudv1.AuthType_AUTH_TYPE_SSO}}
		return c, client
	}
	stubSSOProvider := func(t *testing.T, refresh func(authURL, refreshToken string) (string, string, error)) {
		orig := sessionProviders.SSO
		sessionProviders.SSO = refresh
		t.Cleanup(func() { sessionProviders.SSO = orig })
	}

	t.Run("an SSO session is renewed through the SSO provider", func(t *testing.T) {
		var sessionsBody string
		server := newTokenExchangeServer(t,
			func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				sessionsBody = string(body)
				_, _ = w.Write([]byte(`{"token":"new-session-token"}`))
			},
			respond(200, `{"token":"new-dataplane-token"}`))
		c, client := newSSOCommand(server)
		var gotRefresh string
		stubSSOProvider(t, func(_, refreshToken string) (string, string, error) {
			gotRefresh = refreshToken
			return "sso-id-token", "new-sso-refresh", nil
		})

		require.NoError(t, c.refreshGatewayToken(client, bothExpired)())
		require.Equal(t, "sso-refresh", gotRefresh)
		require.Contains(t, sessionsBody, `"sso-id-token"`)
		require.NotContains(t, sessionsBody, "sso-refresh", "the SSO refresh token must not go to /api/sessions")
		require.Equal(t, "new-session-token", c.Context.GetAuthToken())
		require.Equal(t, "new-sso-refresh", c.Context.GetAuthRefreshToken())
		require.Equal(t, "new-dataplane-token", client.AuthToken)
	})

	// The provider spends the stored refresh token as soon as it answers, so when the
	// platform login that follows fails, its replacement is the only live token.
	for name, newProviderCommand := range map[string]func(*tokenExchangeServer) (*queryCommand, *ccloudv2.FlinkGatewayClient){
		"MFA": newMFACommand,
		"SSO": newSSOCommand,
	} {
		t.Run(name+": a failed login after the provider refresh keeps the rotated refresh token", func(t *testing.T) {
			server := newTokenExchangeServer(t, respond(http.StatusInternalServerError, `{}`), respond(500, ""))
			c, client := newProviderCommand(server)
			stubMFAProvider(t, func(string, string, string) (string, string, error) { return "id-token", "rotated-refresh", nil })
			stubSSOProvider(t, func(string, string) (string, string, error) { return "id-token", "rotated-refresh", nil })

			err := c.refreshGatewayToken(client, bothExpired)()
			require.ErrorContains(t, err, "session token expired and renewal failed")
			require.Equal(t, []string{"/api/sessions"}, server.paths)
			require.Equal(t, "rotated-refresh", c.Context.GetAuthRefreshToken())
			require.Equal(t, oldSession, c.Context.GetAuthToken(), "no session was issued")
			require.Equal(t, oldDataplane, client.AuthToken)
		})
	}

	t.Run("a password login never calls the MFA provider", func(t *testing.T) {
		server := newTokenExchangeServer(t,
			respond(200, `{"token":"new-session-token","refresh_token":"new-refresh"}`),
			respond(200, `{"token":"new-dataplane-token"}`))
		c, client := newCommand(server, "refresh")
		stubMFAProvider(t, func(string, string, string) (string, string, error) {
			t.Error("the MFA provider must not be called for a non-MFA login")
			return "", "", nil
		})

		require.NoError(t, c.refreshGatewayToken(client, bothExpired)())
		require.Equal(t, "new-session-token", c.Context.GetAuthToken())
	})

	// Before the fix a non-2xx reply from /api/access_tokens was reported as
	// success and the gateway token was overwritten with "".
	for _, status := range []int{http.StatusUnauthorized, http.StatusBadRequest} {
		t.Run(fmt.Sprintf("a %d from the exchange is an error and never blanks the gateway token", status), func(t *testing.T) {
			server := newTokenExchangeServer(t, respond(500, ""), respond(status, `{"message":"nope"}`))
			c, client := newCommand(server, "refresh")

			err := c.refreshGatewayToken(client, dataplaneExpired)()
			require.ErrorContains(t, err, fmt.Sprintf("status %d: nope", status))
			require.Equal(t, oldDataplane, client.AuthToken)
		})
	}

	t.Run("a platform error body surfaces and keeps the old gateway token", func(t *testing.T) {
		server := newTokenExchangeServer(t, respond(500, ""), respond(200, `{"error":"could not mint a dataplane token"}`))
		c, client := newCommand(server, "refresh")

		require.ErrorContains(t, c.refreshGatewayToken(client, dataplaneExpired)(), "could not mint a dataplane token")
		require.Equal(t, oldDataplane, client.AuthToken)
	})
}

// savedSessionToken is the session token newSavedCloudConfig stores.
const savedSessionToken = "old.session.token"

// newSavedCloudConfig writes an authenticated cloud config, holding savedSessionToken
// and the given refresh token, to a temp file and returns it as loaded at startup.
func newSavedCloudConfig(t *testing.T, platformServer, refreshToken string) *cliconfig.Config {
	t.Helper()
	cfg := cliconfig.AuthenticatedCloudConfigMock()
	cfg.Filename = filepath.Join(t.TempDir(), "config.json")
	cfg.Context().Platform.Server = platformServer
	cfg.Context().State.AuthToken = savedSessionToken
	cfg.Context().State.AuthRefreshToken = refreshToken
	require.NoError(t, cfg.Save())
	return cfg
}

// addContextToFile adds a second context, named name and holding refreshToken, to
// the config file behind cfg without making it current.
func addContextToFile(t *testing.T, cfg *cliconfig.Config, name, refreshToken string) {
	t.Helper()
	current := cfg.CurrentContext

	extra := *cfg.Context()
	extra.Name = name
	extra.State = &cliconfig.ContextState{AuthToken: savedSessionToken, AuthRefreshToken: refreshToken}
	cfg.Contexts[name] = &extra
	cfg.ContextStates[name] = extra.State
	cfg.CurrentContext = name
	require.NoError(t, cfg.Save()) // encrypts the new context's tokens

	// Make the original context current again without re-encrypting the new one.
	reloaded := cliconfig.New()
	reloaded.Filename = cfg.Filename
	reloaded.IsTest = true
	require.NoError(t, reloaded.Load())
	reloaded.CurrentContext = current
	require.NoError(t, reloaded.DecryptCredentials())
	require.NoError(t, reloaded.DecryptContextStates())
	require.NoError(t, reloaded.Save())
}

// readSavedTokens loads the config file the way a new command does and returns the
// current context's decrypted session and refresh tokens.
func readSavedTokens(t *testing.T, filename string) (string, string) {
	t.Helper()
	cfg := cliconfig.New()
	cfg.Filename = filename
	cfg.IsTest = true
	require.NoError(t, cfg.Load())
	require.NoError(t, cfg.DecryptContextStates())
	state := cfg.Context().GetState()
	return state.AuthToken, state.AuthRefreshToken
}

// Renewal spends the stored refresh token: the platform accepts each one once. The
// rotated one must reach the config file, or the next command's refresh fails and
// logs the user out.
func TestSaveRotatedRefreshToken(t *testing.T) {
	const (
		session = savedSessionToken
		used    = "v1.used-refresh-token"
		rotated = "v1.rotated-refresh-token"
	)

	t.Run("a mid-command renewal saves the rotated refresh token and nothing else", func(t *testing.T) {
		server := newTokenExchangeServer(t,
			respond(200, `{"token":"new.session.token","refresh_token":"`+rotated+`"}`),
			respond(200, `{"token":"new-dataplane-token"}`))
		cfg := newSavedCloudConfig(t, server.URL, used)
		c := newTestCommand(cfg.Context())
		client := ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", "old-dataplane-token")

		validator := fakeJwtValidator{invalid: map[string]bool{"old-dataplane-token": true, session: true}}
		require.NoError(t, c.refreshGatewayToken(client, validator)())
		require.Equal(t, "new.session.token", c.Context.GetAuthToken(), "the query runs on the renewed session")

		savedSession, savedRefresh := readSavedTokens(t, cfg.Filename)
		require.Equal(t, rotated, savedRefresh)
		require.Equal(t, session, savedSession, "the session token on disk is left as is")

		raw, err := os.ReadFile(cfg.Filename)
		require.NoError(t, err)
		require.NotContains(t, string(raw), rotated, "the refresh token must be saved encrypted")
	})

	t.Run("a failed login after the MFA provider refresh still saves the rotated refresh token", func(t *testing.T) {
		server := newTokenExchangeServer(t, respond(http.StatusInternalServerError, `{}`), respond(500, ""))
		cfg := newSavedCloudConfig(t, server.URL, used)
		cfg.Context().IsMFA = true
		c := newTestCommand(cfg.Context())
		client := ccloudv2.NewFlinkGatewayClient("http://unused.invalid", "test", "old-dataplane-token")

		orig := sessionProviders.MFA
		sessionProviders.MFA = func(string, string, string) (string, string, error) { return "mfa-id-token", rotated, nil }
		t.Cleanup(func() { sessionProviders.MFA = orig })

		validator := fakeJwtValidator{invalid: map[string]bool{"old-dataplane-token": true, session: true}}
		require.ErrorContains(t, c.refreshGatewayToken(client, validator)(), "session token expired and renewal failed")

		savedSession, savedRefresh := readSavedTokens(t, cfg.Filename)
		require.Equal(t, rotated, savedRefresh, "the old token is spent, so the file must not keep it")
		require.Equal(t, session, savedSession)
	})

	t.Run("a refresh token another command already rotated is not overwritten", func(t *testing.T) {
		cfg := newSavedCloudConfig(t, "http://unused.invalid", "v1.newer-from-another-command")
		c := newTestCommand(cfg.Context())

		c.saveRotatedRefreshToken(used, rotated)

		_, savedRefresh := readSavedTokens(t, cfg.Filename)
		require.Equal(t, "v1.newer-from-another-command", savedRefresh)
	})

	t.Run("a context that is not the file's current one is not saved, and the user is warned", func(t *testing.T) {
		cfg := newSavedCloudConfig(t, "http://unused.invalid", "v1.other-context-refresh")
		addContextToFile(t, cfg, "run-context", used)
		before, err := os.ReadFile(cfg.Filename)
		require.NoError(t, err)

		var out bytes.Buffer
		origLogger := log.CliLogger
		log.CliLogger = log.New(log.WARN, &out)
		t.Cleanup(func() { log.CliLogger = origLogger })

		cfg.CurrentContext = "run-context"
		c := newTestCommand(cfg.Context())
		c.saveRotatedRefreshToken(used, rotated)

		after, err := os.ReadFile(cfg.Filename)
		require.NoError(t, err)
		require.Equal(t, string(before), string(after), "nothing may be written, current_context included")
		require.Contains(t, out.String(), "not the current context")
		require.Contains(t, out.String(), "confluent login")
	})

	t.Run("changes made by another command since startup are kept", func(t *testing.T) {
		cfg := newSavedCloudConfig(t, "http://unused.invalid", used)
		c := newTestCommand(cfg.Context())

		// Another terminal saves a change after this query loaded its config.
		other := cliconfig.New()
		other.Filename = cfg.Filename
		other.IsTest = true
		require.NoError(t, other.Load())
		require.NoError(t, other.DecryptContextStates())
		other.DisableUpdateCheck = true
		require.NoError(t, other.Save())

		c.saveRotatedRefreshToken(used, rotated)

		reloaded := cliconfig.New()
		reloaded.Filename = cfg.Filename
		reloaded.IsTest = true
		require.NoError(t, reloaded.Load())
		require.True(t, reloaded.DisableUpdateCheck, "the save must not write back the config loaded at startup")
		_, savedRefresh := readSavedTokens(t, cfg.Filename)
		require.Equal(t, rotated, savedRefresh)
	})

	t.Run("nothing is saved without a new refresh token or a config", func(t *testing.T) {
		cfg := newSavedCloudConfig(t, "http://unused.invalid", used)
		c := newTestCommand(cfg.Context())

		c.saveRotatedRefreshToken(used, "")
		c.saveRotatedRefreshToken(used, used)
		_, savedRefresh := readSavedTokens(t, cfg.Filename)
		require.Equal(t, used, savedRefresh)

		// A context without a config (as in the other tests here) must not panic.
		newTestCommand(newTestContext("http://unused.invalid", session)).saveRotatedRefreshToken(used, rotated)
	})
}

func TestCreateStatement(t *testing.T) {
	t.Run("returns the create error on success or failure", func(t *testing.T) {
		wantErr := errors.New("boom")
		_, err := createStatement(context.Background(), time.Second, func() (flinkgatewayv1.SqlV1Statement, error) {
			return flinkgatewayv1.SqlV1Statement{}, wantErr
		}, func() bool { t.Fatal("cleanup should not run"); return false })
		require.Equal(t, wantErr, err)
	})

	t.Run("cleans up a create that lands after ctx is cancelled and reports cleanup's result", func(t *testing.T) {
		release := make(chan struct{})
		cleaned := make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())

		type outcome struct {
			stopped bool
			err     error
		}
		outCh := make(chan outcome, 1)
		go func() {
			stopped, err := createStatement(ctx, time.Second, func() (flinkgatewayv1.SqlV1Statement, error) {
				<-release
				return flinkgatewayv1.SqlV1Statement{}, nil
			}, func() bool { close(cleaned); return true })
			outCh <- outcome{stopped, err}
		}()

		cancel()
		close(release)

		got := <-outCh
		require.ErrorIs(t, got.err, context.Canceled)
		require.True(t, got.stopped)
		<-cleaned
	})

	t.Run("honors an interrupt even when create resolves in the same tick", func(t *testing.T) {
		// ctx is already cancelled and create returns immediately, so both the
		// done channel and ctx.Done() are ready when the outer select runs and Go
		// may pick either branch. Both must end the same way — stop the statement
		// we just created and report the interrupt — never fall through as a clean
		// success and let the caller run the query with a dead context.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		cleaned := make(chan struct{}, 1)
		stopped, err := createStatement(ctx, time.Second, func() (flinkgatewayv1.SqlV1Statement, error) {
			return flinkgatewayv1.SqlV1Statement{}, nil
		}, func() bool { cleaned <- struct{}{}; return true })
		require.ErrorIs(t, err, context.Canceled)
		require.True(t, stopped)
		require.Len(t, cleaned, 1)
	})

	t.Run("returns the real create error, not ctx.Err(), when create fails after ctx is cancelled", func(t *testing.T) {
		// A create failure means no statement was ever named server-side, so it
		// must surface as itself, not get relabeled as an interruption — which
		// would send the caller off naming/suggesting `stop` on a statement that
		// never existed (see interruptedError).
		release := make(chan struct{})
		cleaned := make(chan struct{}, 1)
		ctx, cancel := context.WithCancel(context.Background())

		errCh := make(chan error, 1)
		go func() {
			_, err := createStatement(ctx, time.Second, func() (flinkgatewayv1.SqlV1Statement, error) {
				<-release
				return flinkgatewayv1.SqlV1Statement{}, errors.New("create failed")
			}, func() bool { cleaned <- struct{}{}; return true })
			errCh <- err
		}()

		cancel()
		close(release)

		err := <-errCh
		require.ErrorContains(t, err, "create failed")
		require.NotErrorIs(t, err, context.Canceled)
		select {
		case <-cleaned:
			t.Fatal("cleanup should not run")
		case <-time.After(50 * time.Millisecond):
		}
	})

	t.Run("gives up after the grace period without cleaning up", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		stopped, err := createStatement(ctx, time.Millisecond, func() (flinkgatewayv1.SqlV1Statement, error) {
			select {}
		}, func() bool { t.Fatal("cleanup should not run"); return false })
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, stopped)
	})
}

func TestStopStatement(t *testing.T) {
	t.Run("successful stop", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))

		out := captureStderr(t, func() {
			require.True(t, c.stopStatementAndReport(client, "env-1", "stmt"))
		})
		require.Contains(t, out, `Successfully stopped statement "stmt"`)
	})

	t.Run("the quiet stop stays silent on stderr", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))

		var ok bool
		var err error
		out := captureStderr(t, func() {
			ok, err = c.stopStatement(client, "env-1", "stmt")
		})
		require.True(t, ok)
		require.NoError(t, err)
		require.Empty(t, out)
	})

	t.Run("failed stop reports a warning and returns false", func(t *testing.T) {
		// A 4xx, not 5xx: the retryable HTTP client retries 5xx/429 responses, which
		// would blow past stopTimeout and hit the timeout branch instead of this one.
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))

		out := captureStderr(t, func() {
			require.False(t, c.stopStatementAndReport(client, "env-1", "stmt"))
		})
		require.Contains(t, out, `could not stop statement "stmt"`)
		require.Contains(t, out, "`confluent flink statement stop stmt`")
	})

	t.Run("a statement with no spec reports a warning and returns false", func(t *testing.T) {
		// GetStatement succeeds but the gateway returns a statement with no Spec at
		// all, exercising the defensive nil check ahead of setting Spec.Stopped.
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"name": "stmt"}`))
			}
		}))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))

		out := captureStderr(t, func() {
			require.False(t, c.stopStatementAndReport(client, "env-1", "stmt"))
		})
		require.Contains(t, out, `has no spec`)
	})

	// The stop is often the first gateway call in minutes (a --timeout that fires,
	// a stalled read), so by then the gateway token has lapsed. It must be
	// refreshed first, or the stop gets Unauthorized and the statement is orphaned.
	t.Run("a lapsed gateway token is refreshed before the stop", func(t *testing.T) {
		var bearers []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bearers = append(bearers, r.Method+" "+r.Header.Get("Authorization"))
			if r.Header.Get("Authorization") != "Bearer new-dataplane-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Method == http.MethodGet {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"name":"stmt","spec":{"statement":"SELECT 1"}}`))
			}
		}))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "old-dataplane-token")
		c := newTestCommand(newTestContext(server.URL, "session"))
		c.refreshToken = func() error {
			c.authTokenMu.Lock()
			defer c.authTokenMu.Unlock()
			client.AuthToken = "new-dataplane-token"
			return nil
		}

		ok, err := c.stopStatement(client, "env-1", "stmt")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, []string{"GET Bearer new-dataplane-token", "PUT Bearer new-dataplane-token"}, bearers)
	})

	t.Run("a failed refresh still attempts the stop with the current token", func(t *testing.T) {
		var bearers []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bearers = append(bearers, r.Method+" "+r.Header.Get("Authorization"))
			if r.Method == http.MethodGet {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"name":"stmt","spec":{"statement":"SELECT 1"}}`))
			}
		}))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "old-dataplane-token")
		c := newTestCommand(newTestContext(server.URL, "session"))
		c.refreshToken = func() error { return errors.New("session expired") }

		ok, err := c.stopStatement(client, "env-1", "stmt")
		require.NoError(t, err)
		require.True(t, ok, "the old token may still be valid, so the stop must be tried")
		require.Equal(t, []string{"GET Bearer old-dataplane-token", "PUT Bearer old-dataplane-token"}, bearers)
	})

	// A Ctrl-C must not wait on a refresh the stop does not need.
	t.Run("a gateway token with plenty of time left is not refreshed before the stop", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", signedToken(t, time.Hour))
		c := newTestCommand(newTestContext(server.URL, "session"))
		refreshed := false
		c.refreshToken = func() error { refreshed = true; return nil }

		_, _ = c.stopStatement(client, "env-1", "stmt")
		require.False(t, refreshed)
	})

	t.Run("a gateway token just outside the margin is not refreshed before the stop", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", signedToken(t, stopRefreshMargin+10*time.Second))
		c := newTestCommand(newTestContext(server.URL, "session"))
		refreshed := false
		c.refreshToken = func() error { refreshed = true; return nil }

		_, _ = c.stopStatement(client, "env-1", "stmt")
		require.False(t, refreshed)
	})

	t.Run("a gateway token just inside the margin is refreshed before the stop", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", signedToken(t, stopRefreshMargin-10*time.Second))
		c := newTestCommand(newTestContext(server.URL, "session"))
		refreshed := false
		c.refreshToken = func() error { refreshed = true; return nil }

		_, _ = c.stopStatement(client, "env-1", "stmt")
		require.True(t, refreshed)
	})

	t.Run("a gateway token about to lapse is refreshed before the stop", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", signedToken(t, time.Second))
		c := newTestCommand(newTestContext(server.URL, "session"))
		refreshed := false
		c.refreshToken = func() error { refreshed = true; return nil }

		_, _ = c.stopStatement(client, "env-1", "stmt")
		require.True(t, refreshed)
	})

	// The refresh closure and the stop both take authTokenMu. If stopStatement
	// called the refresh while holding it, this would hang; the timeout turns a
	// deadlock into a failure instead of a stuck test run.
	t.Run("refreshing before the stop does not deadlock on authTokenMu", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "session"))
		// The real closure with a validator that marks only the dataplane token as
		// lapsed, against a platform that answers the exchange: it takes authTokenMu
		// just as the stop does.
		platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"refreshed-token"}`))
		}))
		defer platform.Close()
		c.Context.Platform.Server = platform.URL
		c.refreshToken = c.refreshGatewayToken(client, fakeJwtValidator{invalid: map[string]bool{"token": true}})

		done := make(chan struct{})
		var ok bool
		go func() {
			defer close(done)
			ok, _ = c.stopStatement(client, "env-1", "stmt")
		}()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("stopStatement deadlocked on authTokenMu")
		}
		require.True(t, ok)
		require.Equal(t, "refreshed-token", client.AuthToken)
	})

	// A refresh that outlives stopRefreshTimeout keeps running after wait.Call gives
	// up on it. It must not hold authTokenMu while it waits on the network, or the stop
	// blocks on that lock for its whole budget and the statement is orphaned.
	t.Run("a refresh abandoned for being slow does not block the stop", func(t *testing.T) {
		orig := stopRefreshTimeout
		stopRefreshTimeout = 200 * time.Millisecond
		defer func() { stopRefreshTimeout = orig }()

		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		// The token exchange hangs until the test ends, as a degraded platform would.
		release := make(chan struct{})
		platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
		}))
		defer platform.Close()
		defer close(release)

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(platform.URL, "session"))
		c.refreshToken = c.refreshGatewayToken(client, fakeJwtValidator{invalid: map[string]bool{"token": true}})

		start := time.Now()
		ok, err := c.stopStatement(client, "env-1", "stmt")
		require.NoError(t, err, "the stop must not time out waiting on the abandoned refresh")
		require.True(t, ok)
		require.Less(t, time.Since(start), stopRefreshTimeout+stopTimeout)

		c.authTokenMu.Lock()
		defer c.authTokenMu.Unlock()
		require.Equal(t, "token", client.AuthToken, "the stop goes out with the current token")
	})

	t.Run("no refresh is attempted before a query has started", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))
		require.Nil(t, c.refreshToken)

		ok, err := c.stopStatement(client, "env-1", "stmt")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "token", client.AuthToken)
	})

	// reportStopFailure is what lets the otherwise-quiet end-of-run cleanup still
	// surface a stop that failed — a statement left running keeps burning compute
	// even though the query itself succeeded (finding #3).
	t.Run("reportStopFailure distinguishes a timeout from other failures", func(t *testing.T) {
		out := captureStderr(t, func() { reportStopFailure("stmt", errStopTimeout) })
		require.Contains(t, out, `timed out trying to stop statement "stmt"`)
		require.Contains(t, out, "`confluent flink statement stop stmt`")

		out = captureStderr(t, func() { reportStopFailure("stmt", errors.New("boom")) })
		require.Contains(t, out, `could not stop statement "stmt": boom`)
	})
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()

	orig := os.Stderr
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stderr = w
	defer func() { os.Stderr = orig }()

	fn()

	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(out)
}

func TestHandleQueryError(t *testing.T) {
	t.Run("unbounded error stops the statement and names it in the suggestion", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))

		settled := false
		var out string
		var err error
		out = captureStderr(t, func() {
			err = c.handleQueryError(&cobra.Command{}, client, "env-1", "stmt", &query.UnboundedError{StatementName: "stmt"}, &settled)
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "unbounded result")
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Contains(t, withSuggestions.GetSuggestionsMsg(), `Statement "stmt" was stopped.`)
		require.True(t, settled)
		// The stop outcome is stated once, in the suggestion above; stopStatement
		// itself must stay silent (announce=false) so it isn't said twice.
		require.Empty(t, out)
	})

	t.Run("unbounded error names the manual stop command when the stop attempt fails", func(t *testing.T) {
		// A 4xx, not 5xx: see the equivalent comment in TestStopStatement.
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))

		settled := false
		err := c.handleQueryError(&cobra.Command{}, client, "env-1", "stmt", &query.UnboundedError{StatementName: "stmt"}, &settled)
		require.Error(t, err)
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Contains(t, withSuggestions.GetSuggestionsMsg(), "confluent flink statement stop stmt")
		require.True(t, settled)
	})

	t.Run("interrupted before a statement exists is reported as Interrupted, not Error", func(t *testing.T) {
		cmd := &cobra.Command{}
		var err error
		out := captureStderr(t, func() {
			err = interruptedError(cmd, context.Canceled, "", false)
		})
		require.Error(t, err) // still non-nil: the run didn't produce results, so the exit code must be non-zero
		require.Contains(t, err.Error(), "interrupted")
		require.NotContains(t, err.Error(), "statement")
		require.True(t, cmd.SilenceErrors, "cobra's own \"Error: ...\" line must be suppressed; this message states the outcome itself")
		require.Contains(t, out, "Interrupted: no statement had been created yet.")
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Empty(t, withSuggestions.GetSuggestionsMsg())
	})

	t.Run("interrupted after the statement was stopped is reported as Interrupted, not Error", func(t *testing.T) {
		cmd := &cobra.Command{}
		var err error
		out := captureStderr(t, func() {
			err = interruptedError(cmd, context.Canceled, "stmt", true)
		})
		require.Error(t, err)
		require.True(t, cmd.SilenceErrors)
		require.Contains(t, out, `Interrupted: statement "stmt" was stopped.`)
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Empty(t, withSuggestions.GetSuggestionsMsg())
	})

	t.Run("interrupted when the statement could not be stopped is reported as Interrupted, not Error", func(t *testing.T) {
		cmd := &cobra.Command{}
		var err error
		out := captureStderr(t, func() {
			err = interruptedError(cmd, context.Canceled, "stmt", false)
		})
		// The user asked for this interruption; the outcome being unconfirmed is
		// something to check on, not a failure of the command to do what was asked.
		require.True(t, cmd.SilenceErrors, "cobra's own \"Error: ...\" line must be suppressed in favor of \"Interrupted: ...\"")
		require.Contains(t, out, `Interrupted: query interrupted before statement "stmt" finished`)
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Contains(t, withSuggestions.GetSuggestionsMsg(), "confluent flink statement stop stmt")
	})

	t.Run("a timeout is always reported as an Error, even when the statement was stopped cleanly", func(t *testing.T) {
		// Unlike Ctrl-C, a timeout isn't something the user asked for, so it never
		// gets the "Interrupted:" framing.
		cmd := &cobra.Command{}
		var err error
		out := captureStderr(t, func() {
			err = interruptedError(cmd, context.DeadlineExceeded, "stmt", true)
		})
		require.False(t, cmd.SilenceErrors)
		require.Empty(t, out)
		require.Contains(t, err.Error(), "timed out")
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Contains(t, withSuggestions.GetSuggestionsMsg(), `Statement "stmt" was stopped.`)
	})

	t.Run("context canceled and cleanly stopped is reported as Interrupted, not Error", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))

		cmd := &cobra.Command{}
		settled := false
		var err error
		out := captureStderr(t, func() {
			err = c.handleQueryError(cmd, client, "env-1", "stmt", context.Canceled, &settled)
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "interrupted")
		require.True(t, settled)
		require.True(t, cmd.SilenceErrors)
		// Previously this printed "Successfully stopped statement ..." to stderr
		// right on top of the separate "Error: query interrupted ..." message.
		// Now it's one line, and it isn't framed as an error at all.
		require.Contains(t, out, `Interrupted: statement "stmt" was stopped.`)
	})

	t.Run("context deadline exceeded is reported as timed out", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "token"))

		settled := false
		err := c.handleQueryError(&cobra.Command{}, client, "env-1", "stmt", context.DeadlineExceeded, &settled)
		require.Error(t, err)
		require.Contains(t, err.Error(), "timed out")
		require.True(t, settled)
	})

	// A failed refresh stops the statement itself and states the outcome in its one
	// error, after the refresh error's own suggestion. settled must be true either
	// way, so the deferred cleanup does not repeat the stop and print a second warning.
	t.Run("a failed token refresh stops the statement and says so", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "session"))
		settled := false

		refreshErr := errors.NewErrorWithSuggestions("session token expired and renewal failed", "Log in again with `confluent login`.")
		var err error
		out := captureStderr(t, func() {
			err = c.handleQueryError(&cobra.Command{}, client, "env-1", "stmt", &query.TokenRefreshError{Err: refreshErr}, &settled)
		})

		require.EqualError(t, err, "session token expired and renewal failed")
		suggestions := errors.DisplaySuggestionsMessage(err)
		require.Contains(t, suggestions, "confluent login")
		require.Contains(t, suggestions, `Statement "stmt" was stopped.`)
		require.Less(t, strings.Index(suggestions, "confluent login"), strings.Index(suggestions, "was stopped"), "the log-in suggestion comes first")
		require.True(t, settled)
		require.Empty(t, out, "the stop outcome is stated once, in the suggestion")
	})

	t.Run("a failed token refresh names the manual stop command when the stop fails too", func(t *testing.T) {
		// The gateway rejects the stale token, as it does once the dataplane token has lapsed.
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "session"))
		settled := false

		refreshErr := errors.NewErrorWithSuggestions("session token expired and renewal failed", "Log in again with `confluent login`.")
		var err error
		out := captureStderr(t, func() {
			err = c.handleQueryError(&cobra.Command{}, client, "env-1", "stmt", &query.TokenRefreshError{Err: refreshErr}, &settled)
		})

		suggestions := errors.DisplaySuggestionsMessage(err)
		require.Contains(t, suggestions, "confluent login")
		require.Contains(t, suggestions, "confluent flink statement stop stmt")
		require.True(t, settled, "the cleanup must not retry the stop and print a contradictory warning")
		require.Empty(t, out)
	})

	t.Run("a failed token refresh without a suggestion still states the stop outcome", func(t *testing.T) {
		server := httptest.NewServer(testserver.NewFlinkGatewayRouter(t))
		defer server.Close()

		client := ccloudv2.NewFlinkGatewayClient(server.URL, "test", "token")
		c := newTestCommand(newTestContext(server.URL, "session"))
		settled := false

		err := c.handleQueryError(&cobra.Command{}, client, "env-1", "stmt", &query.TokenRefreshError{Err: errors.New("access token exchange failed with status 503")}, &settled)
		require.EqualError(t, err, "access token exchange failed with status 503")
		require.Contains(t, errors.DisplaySuggestionsMessage(err), `Statement "stmt" was stopped.`)
		require.True(t, settled)
	})

	t.Run("a context deadline wrapped in ResultsFetchError is still reported as timed out", func(t *testing.T) {
		// drain's results-fetch call wraps ctx.Err() in ResultsFetchError; the
		// DeadlineExceeded branch above must still catch it via errors.Is, not
		// fall through to the generic results-fetch handling below.
		server := testserver.NewFlinkGatewayRouter(t)
		httpServer := httptest.NewServer(server)
		defer httpServer.Close()

		client := ccloudv2.NewFlinkGatewayClient(httpServer.URL, "test", "token")
		c := newTestCommand(newTestContext(httpServer.URL, "token"))

		settled := false
		err := c.handleQueryError(&cobra.Command{}, client, "env-1", "stmt", &query.ResultsFetchError{Err: context.DeadlineExceeded}, &settled)
		require.Error(t, err)
		require.Contains(t, err.Error(), "timed out")
		require.True(t, settled)
	})

	t.Run("a 404 results-fetch error suggests the statement is gone or mistyped", func(t *testing.T) {
		c := newTestCommand(nil)
		settled := false
		err := c.handleQueryError(&cobra.Command{}, nil, "env-1", "stmt", &query.ResultsFetchError{Err: flinkerror.NewError("not found", "", http.StatusNotFound)}, &settled)
		require.Error(t, err)
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Contains(t, withSuggestions.GetSuggestionsMsg(), "no longer exists")
		// The statement is already gone, so this error settles it: the deferred
		// cleanup must not fire a second, contradictory stop attempt.
		require.True(t, settled)
	})

	t.Run("a 408 results-fetch error tells the user to re-run the query", func(t *testing.T) {
		c := newTestCommand(nil)
		settled := false
		err := c.handleQueryError(&cobra.Command{}, nil, "env-1", "stmt", &query.ResultsFetchError{Err: flinkerror.NewError("Snapshot statement results are only available for 1 hour after the statement is created.", "", http.StatusRequestTimeout)}, &settled)
		require.Error(t, err)
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Contains(t, withSuggestions.GetSuggestionsMsg(), "Re-run the query")
		require.False(t, settled)
	})

	t.Run("a non-404 results-fetch error gets the generic suggestion", func(t *testing.T) {
		c := newTestCommand(nil)
		settled := false
		err := c.handleQueryError(&cobra.Command{}, nil, "env-1", "stmt", &query.ResultsFetchError{Err: flinkerror.NewError("boom", "", http.StatusInternalServerError)}, &settled)
		require.Error(t, err)
		var withSuggestions errors.ErrorWithSuggestions
		require.ErrorAs(t, err, &withSuggestions)
		require.Contains(t, withSuggestions.GetSuggestionsMsg(), "confluent flink statement describe stmt")
		require.False(t, settled)
	})

	t.Run("any other error falls back to the generic suggestion", func(t *testing.T) {
		c := newTestCommand(nil)
		settled := false
		err := c.handleQueryError(&cobra.Command{}, nil, "env-1", "stmt", errors.New("some other failure"), &settled)
		require.Error(t, err)
		require.Contains(t, err.Error(), "some other failure")
		require.False(t, settled)
	})
}

func column(name string) flinkgatewayv1.ColumnDetails {
	return flinkgatewayv1.ColumnDetails{Name: name}
}

func atomicRow(fields ...types.StatementResultField) types.StatementResultRow {
	return types.StatementResultRow{Fields: fields}
}

func intField(v string) types.StatementResultField {
	return types.AtomicStatementResultField{Type: types.Integer, Value: v}
}

func varcharField(v string) types.StatementResultField {
	return types.AtomicStatementResultField{Type: types.Varchar, Value: v}
}

// bufferedJSON builds the whole result as one pretty-printed JSON array, with
// each row's keys in schema (header) order. The streamer, which writes the array
// one row at a time, must produce these exact bytes.
func bufferedJSON(t *testing.T, headers []string, rows []types.StatementResultRow) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, row := range rows {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteByte('{')
		fields := row.GetFields()
		for j, header := range headers {
			if j > 0 {
				buf.WriteByte(',')
			}
			var value any
			if j < len(fields) {
				value = fields[j].ToSerializedValue()
			}
			key, err := json.Marshal(header)
			require.NoError(t, err)
			encodedValue, err := json.Marshal(value)
			require.NoError(t, err)
			buf.Write(key)
			buf.WriteByte(':')
			buf.Write(encodedValue)
		}
		buf.WriteByte('}')
	}
	buf.WriteByte(']')
	return pretty.Pretty(buf.Bytes())
}

func TestJSONArrayStreamerMatchesBuffered(t *testing.T) {
	tests := []struct {
		name    string
		columns []flinkgatewayv1.ColumnDetails
		// pages is the row set split into the pages the streamer receives; the
		// buffered comparison flattens them, so page boundaries must not affect the
		// bytes.
		pages [][]types.StatementResultRow
	}{
		{
			name:    "empty",
			columns: []flinkgatewayv1.ColumnDetails{column("order_id"), column("status")},
			pages:   nil,
		},
		{
			name:    "single row",
			columns: []flinkgatewayv1.ColumnDetails{column("order_id"), column("status")},
			pages: [][]types.StatementResultRow{
				{atomicRow(intField("1021"), varcharField("SHIPPED"))},
			},
		},
		{
			name:    "many rows across pages",
			columns: []flinkgatewayv1.ColumnDetails{column("order_id"), column("status")},
			pages: [][]types.StatementResultRow{
				{
					atomicRow(intField("1021"), varcharField("SHIPPED")),
					atomicRow(intField("1044"), varcharField("PENDING")),
				},
				{
					atomicRow(intField("1077"), varcharField("CANCELLED")),
				},
			},
		},
		{
			// Columns are not in alphabetical order: output must keep SELECT order
			// (status, order_id), not sort the keys.
			name:    "columns kept in schema order, not alphabetized",
			columns: []flinkgatewayv1.ColumnDetails{column("status"), column("order_id")},
			pages: [][]types.StatementResultRow{
				{atomicRow(varcharField("SHIPPED"), intField("1021"))},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var flat []types.StatementResultRow
			for _, page := range test.pages {
				flat = append(flat, page...)
			}
			headers := make([]string, len(test.columns))
			for i, c := range test.columns {
				headers[i] = c.GetName()
			}

			var buf bytes.Buffer
			streamer := newSerialStreamer(&buf, jsonRenderer{})
			require.NoError(t, streamer.setColumns(test.columns))
			for _, page := range test.pages {
				require.NoError(t, streamer.writeRows(page))
			}
			require.NoError(t, streamer.close())

			require.Equal(t, string(bufferedJSON(t, headers, flat)), buf.String())
		})
	}
}
