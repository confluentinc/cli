//go:build eval

package eval

import "fmt"

// CalibrateRelogin checks, on an uncontended home, that logging out and back in leaves a stored
// secret in place. Probes that re-login to observe secrets are only meaningful when it does. A
// harness failure (a step failing, or a probe result that is neither ok nor missing) is an error,
// not a "not neutral" verdict, so a broken mock can't pass as a skipped scenario.
func CalibrateRelogin(bin, cloudURL string, run CommandFunc, home string) (bool, string, error) {
	env := sessionEnv(home)
	login := "login --url " + cloudURL
	for _, step := range []string{login, "api-key store UIAPIKEY100 UIAPISECRET100 --resource lkc-cool1", "logout", login} {
		if inv := run(bin, env, step); inv.Failed() {
			return false, "", fmt.Errorf("calibration step %q failed: %s", step, failureReason(inv))
		}
	}
	inv := run(bin, env, "api-key use UIAPIKEY100 --resource lkc-cool1")
	switch Classify(inv) {
	case SignalOK:
		return true, "", nil
	case SignalMissing:
		return false, fmt.Sprintf("stored secret did not survive logout + login: %s", failureReason(inv)), nil
	}
	return false, "", fmt.Errorf("calibration probe %q: unexpected result %q: %s", inv.Command, Classify(inv), failureReason(inv))
}
