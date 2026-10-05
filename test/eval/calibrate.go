//go:build eval

package eval

import "fmt"

// CalibrateRelogin checks, on an uncontended home, that logging out and back in leaves a stored
// secret in place. Probes that re-login to observe secrets are only meaningful when it does.
func CalibrateRelogin(bin, cloudURL string, run CommandFunc, home string) (bool, string) {
	env := sessionEnv(home)
	login := "login --url " + cloudURL
	for _, step := range []string{login, "api-key store UIAPIKEY100 UIAPISECRET100 --resource lkc-cool1", "logout", login} {
		if inv := run(bin, env, step); inv.Failed() {
			return false, fmt.Sprintf("calibration step %q failed: %s", step, failureReason(inv))
		}
	}
	inv := run(bin, env, "api-key use UIAPIKEY100 --resource lkc-cool1")
	if Classify(inv) != SignalOK {
		return false, fmt.Sprintf("stored secret did not survive logout + login: %s", failureReason(inv))
	}
	return true, ""
}
