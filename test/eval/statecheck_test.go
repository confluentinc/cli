//go:build eval && !windows

package eval

import (
	"os"
	"path/filepath"
	"reflect"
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
