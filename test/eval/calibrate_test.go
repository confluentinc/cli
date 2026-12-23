//go:build eval

package eval

import "testing"

func TestLoginCmdCarriesURL(t *testing.T) {
	if got := LoginCmd("http://127.0.0.1:9000"); got != "login --url http://127.0.0.1:9000" {
		t.Errorf("LoginCmd built %q", got)
	}
}

const calibrateUse = "api-key use UIAPIKEY100 --resource lkc-cool1"

// failing returns a runner where only the named command fails, with the given stderr.
func failing(cmd, stderr string) CommandFunc {
	return func(bin string, env []string, args string) Invocation {
		if args == cmd {
			return Invocation{Command: args, ExitCode: 1, Stderr: stderr}
		}
		return Invocation{Command: args}
	}
}

func TestCalibrateRelogin(t *testing.T) {
	wipedStderr := `no API secret for API key "UIAPIKEY100" of resource "lkc-cool1" stored in local CLI state`

	neutral, _, neutralErr := CalibrateRelogin("bin", "http://mock", failing("", ""), t.TempDir())
	wiped, detail, wipedErr := CalibrateRelogin("bin", "http://mock", failing(calibrateUse, wipedStderr), t.TempDir())

	if neutralErr != nil || !neutral {
		t.Errorf("secret survived re-login; want neutral, got %v, %v", neutral, neutralErr)
	}
	if wipedErr != nil || wiped || detail == "" {
		t.Errorf("secret lost across re-login; want not neutral with a detail and no error, got %v %q %v", wiped, detail, wipedErr)
	}
}

func TestCalibrateReloginReportsHarnessFailuresAsErrors(t *testing.T) {
	tests := []struct {
		name string
		run  CommandFunc
	}{
		{"store step fails", failing("api-key store UIAPIKEY100 UIAPISECRET100 --resource lkc-cool1", "Error: mock unavailable")},
		{"logout step fails", failing("logout", "Error: mock unavailable")},
		{"use probe is unknown", failing(calibrateUse, "Error: something unexpected")},
		{"use probe is corrupt", failing(calibrateUse, "Error: unable to read configuration file")},
		{"use probe is logged out", failing(calibrateUse, "Error: you must log in to Confluent Cloud")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			neutral, _, err := CalibrateRelogin("bin", "http://mock", tc.run, t.TempDir())

			if err == nil || neutral {
				t.Errorf("want an error and not neutral, got neutral=%v err=%v", neutral, err)
			}
		})
	}
}
