//go:build eval

package eval

import "testing"

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		inv  Invocation
		want Signal
	}{
		{"success", Invocation{ExitCode: 0}, SignalOK},
		{"torn file", Invocation{ExitCode: 1, Stderr: `Error: unable to read configuration file "/h/.confluent/config.json": unexpected end of JSON input`}, SignalCorrupt},
		{"semantic corruption", Invocation{ExitCode: 1, Stderr: `Error: corrupted CLI config: context "x" has no platform`}, SignalCorrupt},
		{"logged out", Invocation{ExitCode: 1, Stderr: "Error: you must log in to Confluent Cloud to use this command"}, SignalLoggedOut},
		{"missing cluster secret", Invocation{ExitCode: 1, Stderr: `Error: no API secret for API key "K" of resource "lkc-1" stored in local CLI state`}, SignalMissing},
		{"missing global key", Invocation{ExitCode: 1, Stderr: `Error: API key "K" and associated Kafka cluster are not stored in local CLI state`}, SignalMissing},
		{"mock outage", Invocation{ExitCode: 1, Stderr: "Error: dial tcp 127.0.0.1:1024: connect: connection refused"}, SignalUnknown},
		{"bad flag", Invocation{ExitCode: 1, Stderr: "Error: unknown flag: --nope"}, SignalUnknown},
		{"timeout", Invocation{ExitCode: -1, Err: "timeout: context deadline exceeded"}, SignalUnknown},
		{"corruption wins over login text", Invocation{ExitCode: 1, Stderr: "unable to read configuration file: x; you must log in"}, SignalCorrupt},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.inv)

			if got != tc.want {
				t.Errorf("Classify = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCurrentID(t *testing.T) {
	got, err := CurrentID(`[{"id":"env-595","is_current":false},{"id":"env-596","is_current":true}]`)
	if err != nil || got != "env-596" {
		t.Errorf("CurrentID = %q, %v; want env-596", got, err)
	}

	none, err := CurrentID(`[{"id":"env-595","is_current":false}]`)
	if err != nil || none != "" {
		t.Errorf("no current row = %q, %v; want empty", none, err)
	}

	if _, err := CurrentID("not json"); err == nil {
		t.Error("expected an error for non-JSON output")
	}
}
