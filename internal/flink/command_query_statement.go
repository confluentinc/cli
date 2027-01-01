package flink

import (
	"context"
	goerrors "errors"
	"fmt"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	flinkgatewayv1 "github.com/confluentinc/ccloud-sdk-go-v2/flink-gateway/v1"

	"github.com/confluentinc/cli/v4/pkg/auth"
	"github.com/confluentinc/cli/v4/pkg/ccloudv2"
	cliconfig "github.com/confluentinc/cli/v4/pkg/config"
	"github.com/confluentinc/cli/v4/pkg/errors"
	flinkerror "github.com/confluentinc/cli/v4/pkg/errors/flink"
	"github.com/confluentinc/cli/v4/pkg/flink/query"
	"github.com/confluentinc/cli/v4/pkg/jwt"
	"github.com/confluentinc/cli/v4/pkg/log"
	"github.com/confluentinc/cli/v4/pkg/output"
	"github.com/confluentinc/cli/v4/pkg/wait"
)

// stopRefreshTimeout bounds the token refresh that runs before a stop. It is
// separate from stopTimeout so a slow refresh cannot use up the stop's budget. A var
// so tests can shrink it.
var stopRefreshTimeout = 20 * time.Second

const (
	// stopTimeout bounds how long we wait for a statement to stop after interrupt.
	stopTimeout = 5 * time.Second

	// stopRefreshMargin is how much life a gateway token must have left for the stop
	// to go ahead without refreshing it. It is well above stopTimeout, so latency or
	// a small clock difference with the server cannot let the token lapse in flight.
	stopRefreshMargin = 30 * time.Second

	// refreshRetryInterval is the minimum wait before retrying a failed refresh while the
	// current token still works.
	refreshRetryInterval = 15 * time.Second

	// refreshRetryMinRemaining is how little a token must have left for the retry
	// interval to be ignored: a token about to lapse is refreshed on every call, since
	// waiting out the interval would send a call with a token that expires in flight.
	refreshRetryMinRemaining = 15 * time.Second

	// createStatementGracePeriod bounds how long we wait for a cancelled CreateStatement to land, so it can still be stopped.
	createStatementGracePeriod = 10 * time.Second
)

// errStopTimeout marks a stop attempt that ran past stopTimeout, so callers can
// tell a timeout apart from an outright failure when reporting the outcome.
var errStopTimeout = goerrors.New("timed out")

// createStatement runs create; on cancellation it waits up to gracePeriod for it
// to land and calls cleanup instead of leaking an unstoppable statement. The
// returned bool is cleanup's result (false if it was never called), so the
// caller can report the outcome itself instead of cleanup announcing it too.
//
// If create() itself fails (with or without ctx also being done around the same
// time), that real error is returned as-is, not ctx.Err() — a create failure
// means no statement was ever named on the server, so reporting it as an
// interruption would send the caller off naming and suggesting `stop`/`describe`
// on a statement that never existed.
func createStatement(ctx context.Context, gracePeriod time.Duration, create func() (flinkgatewayv1.SqlV1Statement, error), cleanup func() bool) (bool, error) {
	done := make(chan error, 1)
	go func() {
		_, err := create()
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			return false, err
		}
		// create succeeded, but select is random: ctx may have been cancelled at
		// the same instant. Honor the interrupt now — stop the statement we just
		// made and report it as interrupted — rather than letting the caller
		// proceed into the query with an already-dead context.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return cleanup(), ctxErr
		}
		return false, nil
	case <-ctx.Done():
		select {
		case err := <-done:
			if err != nil {
				return false, err
			}
			return cleanup(), ctx.Err()
		case <-time.After(gracePeriod):
			return false, ctx.Err()
		}
	}
}

// refreshBeforeStop renews a lapsed gateway token so the stop is not rejected
// with Unauthorized, which would leave the statement running server-side. It must
// run before stopStatement takes authTokenMu (the refresh takes it too). A failed
// or slow refresh is not fatal: the stop is still attempted with the current
// token, which may yet work. A refresh abandoned here keeps running, but holds
// authTokenMu only to swap the token, so it cannot block the stop.
//
// It does nothing while the token has more than stopRefreshMargin left:
// the refresh would add up to stopRefreshTimeout to a Ctrl-C for no benefit.
func (c *queryCommand) refreshBeforeStop(client *ccloudv2.FlinkGatewayClient, name string) {
	if c.refreshToken == nil {
		return
	}

	c.authTokenMu.Lock()
	token := client.AuthToken
	c.authTokenMu.Unlock()
	if !tokenExpiresWithin(token, stopRefreshMargin) {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), stopRefreshTimeout)
	defer cancel()

	if _, err := wait.Call(ctx, func() (struct{}, error) { return struct{}{}, c.refreshToken() }); err != nil {
		log.CliLogger.Debugf(`could not refresh the gateway token before stopping statement "%s": %v`, name, err)
	}
}

// stopStatement makes a best-effort, bounded attempt to stop an abandoned
// statement. The gateway rejects a spec.stopped-only body, so this reads the
// statement back before flipping it. It only debug-logs the outcome; callers
// that must surface it to the user either fold the returned bool into their own
// message via stopFate, or use stopStatementAndReport. The returned error is
// errStopTimeout on timeout, the underlying failure otherwise, and nil on success.
func (c *queryCommand) stopStatement(client *ccloudv2.FlinkGatewayClient, environmentId, name string) (bool, error) {
	c.refreshBeforeStop(client, name)

	ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()

	_, err := wait.Call(ctx, func() (struct{}, error) {
		c.authTokenMu.Lock()
		defer c.authTokenMu.Unlock()
		statement, err := client.GetStatement(environmentId, name, c.Context.LastOrgId)
		if err != nil {
			return struct{}{}, err
		}
		if statement.Spec == nil {
			return struct{}{}, fmt.Errorf(`statement "%s" has no spec`, name)
		}
		statement.Spec.Stopped = flinkgatewayv1.PtrBool(true)
		return struct{}{}, client.UpdateStatement(environmentId, name, c.Context.LastOrgId, statement)
	})

	switch {
	case err == nil:
		log.CliLogger.Debugf(`stopped statement "%s" after query completion`, name)
		return true, nil
	case goerrors.Is(err, context.DeadlineExceeded):
		log.CliLogger.Debugf(`timed out trying to stop statement "%s" after query completion`, name)
		return false, errStopTimeout
	default:
		log.CliLogger.Debugf(`could not stop statement "%s" after query completion: %v`, name, err)
		return false, err
	}
}

// stopStatementAndReport is stopStatement plus a user-facing stderr line, for
// the deferred end-of-run cleanup: after an error or a truncated read the user
// needs to see whether the leftover statement was actually released.
func (c *queryCommand) stopStatementAndReport(client *ccloudv2.FlinkGatewayClient, environmentId, name string) bool {
	ok, err := c.stopStatement(client, environmentId, name)
	if ok {
		output.ErrPrintf(false, "Successfully stopped statement \"%s\".\n", name)
	} else {
		reportStopFailure(name, err)
	}
	return ok
}

// reportStopFailure prints a stderr warning for a stop attempt that didn't
// succeed. It's used both by stopStatementAndReport and by the routine quiet
// cleanup, which stays silent on success but must still surface a failure: a
// statement left running keeps burning compute even when the query itself
// finished fine.
func reportStopFailure(name string, err error) {
	if goerrors.Is(err, errStopTimeout) {
		output.ErrPrintf(false, "Warning: timed out trying to stop statement \"%s\". %s\n", name, stopFate(name, false))
	} else {
		output.ErrPrintf(false, "Warning: could not stop statement \"%s\": %v. %s\n", name, err, stopFate(name, false))
	}
}

// isInterrupted reports whether err is a Ctrl-C/SIGTERM cancellation or a
// --timeout expiry — the two cases interruptedError knows how to report.
func isInterrupted(err error) bool {
	return goerrors.Is(err, context.Canceled) || goerrors.Is(err, context.DeadlineExceeded)
}

// interruptedError turns a context cancellation/timeout into an actionable
// message. name is empty (stopped ignored) when interrupted before a statement
// exists. A timeout always reports "Error:"; Ctrl-C never does, since the user
// asked for it — it's "Interrupted:" whether or not the stop was confirmed.
func interruptedError(cmd *cobra.Command, err error, name string, stopped bool) error {
	if goerrors.Is(err, context.DeadlineExceeded) {
		if name == "" {
			return errors.NewErrorWithSuggestions(
				"query timed out before it started",
				"Try again, or raise the limit with the `--timeout` flag.",
			)
		}
		fate := stopFate(name, stopped)
		return errors.NewErrorWithSuggestions(
			fmt.Sprintf(`query timed out before statement "%s" finished`, name),
			fmt.Sprintf("%s Raise the limit with the `--timeout` flag if this keeps happening.", fate),
		)
	}

	if name == "" {
		cmd.SilenceErrors = true
		output.ErrPrintln(false, "Interrupted: no statement had been created yet.")
		return errors.NewErrorWithSuggestions("query interrupted before it started", "")
	}
	if stopped {
		cmd.SilenceErrors = true
		output.ErrPrintf(false, "Interrupted: statement \"%s\" was stopped.\n", name)
		return errors.NewErrorWithSuggestions(fmt.Sprintf(`query interrupted before statement "%s" finished`, name), "")
	}

	msg := fmt.Sprintf(`query interrupted before statement "%s" finished`, name)
	cmd.SilenceErrors = true
	output.ErrPrintf(false, "Interrupted: %s\n", msg)
	return errors.NewErrorWithSuggestions(msg, stopFate(name, false))
}

// stopFate reports what happened to a statement in a single suggestion phrase:
// confirmed stopped, or how to stop it manually when that couldn't be confirmed.
func stopFate(name string, stopped bool) string {
	if stopped {
		return fmt.Sprintf(`Statement "%s" was stopped.`, name)
	}
	return fmt.Sprintf("Stop it with `confluent flink statement stop %s`.", name)
}

// handleQueryError turns a failed or interrupted run into a message naming the
// statement; settled marks whether this call already stopped it.
func (c *queryCommand) handleQueryError(cmd *cobra.Command, client *ccloudv2.FlinkGatewayClient, environmentId, name string, err error, settled *bool) error {
	var unbounded *query.UnboundedError
	if goerrors.As(err, &unbounded) {
		// The outcome is folded into this one error's suggestion below via
		// stopFate, instead of being printed separately, which would say
		// "stopped" a second time right next to this same message.
		stopped, _ := c.stopStatement(client, environmentId, name)
		fate := stopFate(name, stopped)
		*settled = true
		return errors.NewErrorWithSuggestions(
			err.Error(),
			fmt.Sprintf("Bound the query with a LIMIT clause or a time predicate and run `confluent flink query` again. %s", fate),
		)
	}

	if isInterrupted(err) {
		// Quiet on purpose: interruptedError below states the stop outcome itself,
		// so stopStatement shouldn't also print it — that previously produced a
		// confusing "Successfully stopped ..." line immediately followed by an
		// unrelated "Error: query interrupted ..." for the same event.
		stopped, _ := c.stopStatement(client, environmentId, name)
		*settled = true
		return interruptedError(cmd, err, name, stopped)
	}

	var tokenErr *query.TokenRefreshError
	if goerrors.As(err, &tokenErr) {
		// Stop here, not in the deferred cleanup, so this one error can say what
		// happened to the statement. The stop often fails too, since the token it
		// needs is the one that could not be refreshed, and the user must then be
		// told to stop it by hand once logged in again. Marking settled keeps the
		// cleanup from repeating the stop and printing a second, contradictory warning.
		stopped, _ := c.stopStatement(client, environmentId, name)
		*settled = true

		// Keep the refresh error's own suggestion (e.g. log in again) first.
		suggestion := stopFate(name, stopped)
		var suggester errors.ErrorWithSuggestions
		if goerrors.As(tokenErr.Err, &suggester) && suggester.GetSuggestionsMsg() != "" {
			suggestion = suggester.GetSuggestionsMsg() + "\n" + suggestion
		}
		return errors.NewErrorWithSuggestions(tokenErr.Error(), suggestion)
	}

	// Every other error, including ResultsFetchError below, leaves settled false:
	// the caller's deferred cleanup makes the stop attempt these branches skip.

	var resultsFetchErr *query.ResultsFetchError
	if goerrors.As(err, &resultsFetchErr) {
		var coder flinkerror.Coder
		if goerrors.As(err, &coder) {
			switch coder.StatusCode() {
			case http.StatusNotFound:
				// A 404 means the statement is gone or mistyped; an expired result window is a separate 408 (below).
				// It's already gone, so mark settled: the caller's deferred cleanup would
				// otherwise fire its own stop attempt and print a second, contradictory
				// 404 warning right after this message says the statement no longer exists.
				*settled = true
				return errors.NewErrorWithSuggestions(
					resultsFetchErr.Error(),
					fmt.Sprintf("Statement \"%s\" no longer exists — it may have been deleted, or the name is mistyped. Check %s.", name, describeCmd(name)),
				)
			case http.StatusRequestTimeout:
				// Results are retained for one hour; past that the gateway returns 408 with its own message.
				return errors.NewErrorWithSuggestions(
					resultsFetchErr.Error(),
					"Re-run the query — the result window for this statement has closed.",
				)
			}
		}
		return errors.NewErrorWithSuggestions(
			resultsFetchErr.Error(),
			fmt.Sprintf("Check the statement with %s.", describeCmd(name)),
		)
	}

	return errors.NewErrorWithSuggestions(
		err.Error(),
		fmt.Sprintf("Check the statement with %s.", describeCmd(name)),
	)
}

// describeCmd returns the backtick-quoted `confluent flink statement describe
// <name>` command text shared by several suggestion messages above.
func describeCmd(name string) string {
	return fmt.Sprintf("`confluent flink statement describe %s`", name)
}

// describeTokenExpiry reports how long a JWT has left, for diagnostics only. It
// never includes the token itself.
func describeTokenExpiry(token string) string {
	if token == "" {
		return "token is empty"
	}
	exp, err := jwt.GetClaim(token, "exp")
	if err != nil {
		return fmt.Sprintf("exp unreadable (%v)", err)
	}
	expSeconds, ok := exp.(float64)
	if !ok {
		return "exp claim is not a number"
	}
	expiry := time.Unix(int64(expSeconds), 0)
	return fmt.Sprintf("exp=%s remaining=%s", expiry.Format(time.RFC3339), time.Until(expiry).Round(time.Second))
}

// sessionExpiredSuggestions explains the recovery. A running query renews its session
// only with the stored refresh token, never with saved or keychain credentials as a
// command start does, so an unrenewable session needs a fresh login.
const sessionExpiredSuggestions = "Log in again with `confluent login`, then re-run the query. " +
	"A running query cannot use saved or keychain credentials to renew an expired session."

// refreshGatewayToken mirrors the shell's pre-call check: without it, a query
// outliving the short-lived dataplane token dies on a 401 before --timeout.
func (c *queryCommand) refreshGatewayToken(client *ccloudv2.FlinkGatewayClient, jwtValidator jwt.Validator) func() error {
	return func() error {
		// refreshMu, not authTokenMu, is held across the network calls below. If
		// wait.Call abandons this refresh, it must not keep the stop from reading the token.
		c.refreshMu.Lock()
		defer c.refreshMu.Unlock()

		c.authTokenMu.Lock()
		current := client.AuthToken
		c.authTokenMu.Unlock()

		jwtCtx := &cliconfig.Context{State: &cliconfig.ContextState{AuthToken: current}}
		if jwtValidator.Validate(jwtCtx) == nil {
			return nil
		}

		stillValid := !tokenExpired(current)
		if stillValid && !tokenExpiresWithin(current, refreshRetryMinRemaining) && time.Since(c.lastRefreshFailure) < refreshRetryInterval {
			// A refresh just failed and the current token still works. Retrying on every
			// call would hit the platform repeatedly and stall each call behind it.
			return nil
		}

		dataplaneToken, err := c.renewGatewayToken(current, jwtValidator)
		if err == nil {
			c.authTokenMu.Lock()
			client.AuthToken = dataplaneToken
			c.authTokenMu.Unlock()
			c.lastRefreshFailure = time.Time{}
			return nil
		}
		if stillValid {
			// The refresh runs about a minute before expiry, so the current token usually
			// still works. Keep it and retry after refreshRetryInterval; only a token that
			// has really lapsed makes the failure fatal.
			c.lastRefreshFailure = time.Now()
			log.CliLogger.Debugf("flink-token: refresh failed, keeping the current token: %v", err)
			return nil
		}
		return err
	}
}

// tokenExpired reports whether a JWT has really expired, with no early-refresh
// buffer. A token that cannot be read counts as expired so the failure surfaces.
func tokenExpired(token string) bool {
	return tokenExpiresWithin(token, 0)
}

// tokenExpiresWithin reports whether a JWT expires within d from now, or already
// has. A token that cannot be read counts as expiring.
func tokenExpiresWithin(token string, d time.Duration) bool {
	exp, err := jwt.GetClaim(token, "exp")
	if err != nil {
		return true
	}
	expSeconds, ok := exp.(float64)
	if !ok {
		return true
	}
	return !time.Now().Add(d).Before(time.Unix(int64(expSeconds), 0))
}

// sessionProviders are the identity providers a session renewal talks to; a var so
// tests can stub them.
var sessionProviders = auth.DefaultSessionProviders()

// renewSession renews c.Context's session with its stored refresh token. See
// auth.RenewSession. Callers hold refreshMu.
func (c *queryCommand) renewSession() error {
	cloudFactory := auth.NewCCloudClientFactory(c.Version.UserAgent)
	v1Client := cloudFactory.AnonHTTPClientFactory(c.Context.GetPlatformServer())
	return auth.RenewSession(c.Context, v1Client, sessionProviders)
}

// saveRotatedRefreshToken writes newRefreshToken to the config file in place of
// usedRefreshToken, which the renewal just spent: the platform accepts each refresh
// token once. It reloads the file rather than saving c.Config, which was loaded at
// startup and would overwrite anything another command changed since. Only this
// context's refresh token changes; its session token on disk is left as is, since
// the next command renews its session anyway.
//
// The file is left alone if it no longer holds usedRefreshToken (another command has
// already rotated it, and its token is the live one), if this context no longer
// exists there or is not the current context (warned about, since the spent token
// then stays on disk), or if it cannot be read. A failure never fails the query,
// which runs on the in-memory session either way. Callers hold refreshMu.
func (c *queryCommand) saveRotatedRefreshToken(usedRefreshToken, newRefreshToken string) {
	if newRefreshToken == "" || newRefreshToken == usedRefreshToken || c.Context.Config == nil {
		return
	}
	if err := c.Context.Config.SaveRotatedRefreshToken(c.Context.Name, usedRefreshToken, newRefreshToken); err != nil {
		if goerrors.Is(err, cliconfig.ErrNotCurrentContext) {
			// Save only encrypts the file's current context, so this one is not saved. The
			// refresh token it spent stays on disk, and the next command will not be able
			// to use it: say so instead of leaving the user to find out then.
			log.CliLogger.Warnf("The session for context %q was renewed but could not be saved, because it is not the current context. The next command with this context may ask you to log in again with `confluent login`.", c.Context.Name)
			return
		}
		log.CliLogger.Debugf("flink-token: could not save the rotated refresh token: %v", err)
		return
	}
	log.CliLogger.Debug("flink-token: saved the rotated refresh token")
}

// renewGatewayToken renews the session if it has lapsed, then exchanges it for a
// new dataplane token, which it returns; the caller swaps it in. current is the
// dataplane token being replaced, for logging only. Callers hold refreshMu, which
// guards the session renewal, and must not hold authTokenMu: this makes network calls.
func (c *queryCommand) renewGatewayToken(current string, jwtValidator jwt.Validator) (string, error) {
	log.CliLogger.Debugf("flink-token: dataplane token needs refresh (%s); session token: %s", describeTokenExpiry(current), describeTokenExpiry(c.Context.GetAuthToken()))
	// The dataplane token is exchanged for with the session token, which is only
	// renewed at startup. Renew it here too once it lapses, or the exchange gets
	// a 401 on any query that outlives the session.
	sessionCtx := &cliconfig.Context{State: &cliconfig.ContextState{AuthToken: c.Context.GetAuthToken()}}
	if jwtValidator.Validate(sessionCtx) != nil {
		usedRefreshToken := c.Context.GetAuthRefreshToken()
		if usedRefreshToken == "" {
			return "", errors.NewErrorWithSuggestions("session token expired and cannot be renewed", sessionExpiredSuggestions)
		}

		err := c.renewSession()
		// The renewed session is kept in memory for the rest of this query. The refresh
		// token is saved, though, and whether or not the renewal went through: the
		// platform or the identity provider spends the stored one, so leaving it on disk
		// would make the next command's refresh fail and log the user out. A no-op when
		// the renewal failed before spending it.
		c.saveRotatedRefreshToken(usedRefreshToken, c.Context.GetAuthRefreshToken())
		if err != nil {
			log.CliLogger.Debugf("flink-token: session renewal failed: %v", err)
			return "", errors.NewErrorWithSuggestions("session token expired and renewal failed", sessionExpiredSuggestions)
		}
		log.CliLogger.Debugf("flink-token: session renewed; session token: %s", describeTokenExpiry(c.Context.GetAuthToken()))
	}

	dataplaneToken, err := auth.GetDataplaneToken(c.Context)
	if err != nil {
		log.CliLogger.Debugf("flink-token: refresh failed: %v", err)
		return "", err
	}
	log.CliLogger.Debugf("flink-token: refresh returned a token: %s", describeTokenExpiry(dataplaneToken))
	return dataplaneToken, nil
}
