//go:build eval

package eval

import "testing"

func TestCalibrateRelogin(t *testing.T) {
	steps := func(useFails bool) CommandFunc {
		return func(bin string, env []string, args string) Invocation {
			if useFails && args == "api-key use UIAPIKEY100 --resource lkc-cool1" {
				return Invocation{Command: args, ExitCode: 1, Stderr: `no API secret for API key "UIAPIKEY100" of resource "lkc-cool1" stored in local CLI state`}
			}
			return Invocation{Command: args}
		}
	}

	neutral, _ := CalibrateRelogin("bin", "http://mock", steps(false), t.TempDir())
	wiped, detail := CalibrateRelogin("bin", "http://mock", steps(true), t.TempDir())

	if !neutral {
		t.Error("secret survived re-login; want neutral")
	}
	if wiped || detail == "" {
		t.Errorf("secret lost across re-login; want not neutral with a detail, got %v %q", wiped, detail)
	}
}
