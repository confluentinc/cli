//go:build eval && !windows

package eval

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestChangedFilesCatchesByteIdenticalRewrites(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".confluent", "config.json")
	mustWrite(t, cfg, `{"a":1}`, 0o600)
	mustWrite(t, filepath.Join(home, ".confluent", "config.json.lock"), "", 0o600)
	before, err := SnapshotHome(home)
	if err != nil {
		t.Fatal(err)
	}

	// atomic rewrite with identical bytes: new inode, same content
	tmp := cfg + ".tmp"
	mustWrite(t, tmp, `{"a":1}`, 0o600)
	time.Sleep(10 * time.Millisecond)
	if err := os.Rename(tmp, cfg); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(home, ".confluent", "config.json.lock"), "held", 0o600)
	after, err := SnapshotHome(home)
	if err != nil {
		t.Fatal(err)
	}

	got := ChangedFiles(before, after)

	if want := []string{filepath.Join(".confluent", "config.json")}; !reflect.DeepEqual(got, want) {
		t.Errorf("ChangedFiles = %v, want %v (lock sidecars filtered)", got, want)
	}
}

func TestChangedFilesReportsAddedRemovedModifiedOnly(t *testing.T) {
	home := t.TempDir()
	mustWrite(t, filepath.Join(home, "same"), "s", 0o600)
	mustWrite(t, filepath.Join(home, "gone"), "g", 0o600)
	mustWrite(t, filepath.Join(home, "edited"), "old", 0o600)
	before, err := SnapshotHome(home)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(filepath.Join(home, "gone")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(home, "added"), "a", 0o600)
	mustWrite(t, filepath.Join(home, "edited"), "new content", 0o600)
	after, err := SnapshotHome(home)
	if err != nil {
		t.Fatal(err)
	}
	got := ChangedFiles(before, after)

	if want := []string{"added", "edited", "gone"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ChangedFiles = %v, want %v (unchanged file must not be reported)", got, want)
	}
}

func TestAgeLastUpdateAcrossLayouts(t *testing.T) {
	home := t.TempDir()
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := filepath.Join(home, ".confluent", "config.json")
	mustWrite(t, cfg,
		`{"contexts":{"c":{"kafka_cluster_context":{"kafka_environment_contexts":{"env-596":{"kafka_cluster_configs":{"lkc-cool1":{"id":"lkc-cool1","last_update":"2026-09-30T00:00:00Z"}}}}}}}}`, 0o600)
	mustWrite(t, filepath.Join(home, ".confluent-dev", "contexts.json"),
		`{"contexts":{"c":{"kafka":{"lkc-cool1":{"last_update":"2026-09-30T00:00:00Z"}}}}}`, 0o600)
	secrets := filepath.Join(home, ".confluent-dev", "secrets.json")
	mustWrite(t, secrets, `{"last_update":"keep"}`, 0o600)
	upper := filepath.Join(home, ".confluent", "Secrets.json")
	mustWrite(t, upper, `{"last_update":"keep"}`, 0o600)

	n, err := AgeLastUpdate(home, old)

	if err != nil || n != 2 {
		t.Fatalf("rewrote %d, %v; want 2", n, err)
	}
	b, _ := os.ReadFile(cfg)
	if !strings.Contains(string(b), "2000-01-01T00:00:00Z") {
		t.Errorf("config.json not aged: %s", b)
	}
	s, _ := os.ReadFile(secrets)
	if !strings.Contains(string(s), "keep") {
		t.Error("the secret store must never be rewritten")
	}
	if u, _ := os.ReadFile(upper); !strings.Contains(string(u), "keep") {
		t.Error("the secret filter must be case-insensitive")
	}
	if info, _ := os.Stat(cfg); info.Mode().Perm() != 0o600 {
		t.Errorf("mode changed to %v", info.Mode().Perm())
	}
}

func TestAgeLastUpdateKeepsLargeIntegersExact(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".confluent", "config.json")
	mustWrite(t, cfg, `{"big":9007199254740993,"x":"a<b&c","c":{"last_update":"2026-09-30T00:00:00Z"}}`, 0o600)

	n, err := AgeLastUpdate(home, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))

	if err != nil || n != 1 {
		t.Fatalf("rewrote %d, %v; want 1", n, err)
	}
	b, _ := os.ReadFile(cfg)
	if !strings.Contains(string(b), `"big":9007199254740993`) {
		t.Errorf("large integer was rounded through float64: %s", b)
	}
	if !strings.Contains(string(b), `"x":"a<b&c"`) {
		t.Errorf("string values must not be HTML-escaped: %s", b)
	}
}

func TestAgeLastUpdateReportsZeroWhenFieldAbsent(t *testing.T) {
	home := t.TempDir()
	mustWrite(t, filepath.Join(home, ".confluent", "config.json"), `{"contexts":{}}`, 0o600)

	n, err := AgeLastUpdate(home, time.Now())

	if err != nil || n != 0 {
		t.Errorf("rewrote %d, %v; want 0 so the check reports aging n/a", n, err)
	}
}
