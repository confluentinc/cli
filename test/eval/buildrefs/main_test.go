package main

import "testing"

func TestParseTargets(t *testing.T) {
	ts, err := parseTargets([]string{"main=main", "1621=djs/config-write-safety"})

	if err != nil || len(ts) != 2 || ts[1].label != "1621" || ts[1].ref != "djs/config-write-safety" {
		t.Errorf("parseTargets = %+v, %v", ts, err)
	}
}

func TestParseTargetsRejectsBadInput(t *testing.T) {
	for _, bad := range [][]string{nil, {"main"}, {"=main"}, {"main="}, {"a=x", "a=y"}} {
		_, err := parseTargets(bad)

		if err == nil {
			t.Errorf("parseTargets(%q) should fail", bad)
		}
	}
}

func TestBuildsEnv(t *testing.T) {
	got := buildsEnv("/repo", []target{{label: "main"}, {label: "split-3"}})

	want := "main=/repo/test/bin/eval/main/confluent,split-3=/repo/test/bin/eval/split-3/confluent"
	if got != want {
		t.Errorf("buildsEnv = %q, want %q", got, want)
	}
}
