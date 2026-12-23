//go:build eval

package eval

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCopyHomePreservesModesNestingAndSymlinks(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	mustWrite(t, filepath.Join(src, ".confluent-dev", ".cache", "c.json"), "{}", 0o644)
	mustWrite(t, filepath.Join(src, ".confluent", "secrets.json"), "s", 0o600)
	if err := os.Symlink("secrets.json", filepath.Join(src, ".confluent", "link")); err != nil {
		t.Fatal(err)
	}

	err := CopyHome(src, dst)

	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dst, ".confluent", "secrets.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("secret file mode = %v, %v; want 0600", info.Mode().Perm(), err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".confluent-dev", ".cache", "c.json")); err != nil {
		t.Errorf("nested dot-dir not copied: %v", err)
	}
	if target, err := os.Readlink(filepath.Join(dst, ".confluent", "link")); err != nil || target != "secrets.json" {
		t.Errorf("symlink = %q, %v; want secrets.json", target, err)
	}
	mustWrite(t, filepath.Join(dst, ".confluent", "secrets.json"), "changed", 0o600)
	if b, _ := os.ReadFile(filepath.Join(src, ".confluent", "secrets.json")); string(b) != "s" {
		t.Error("write to the copy reached the source")
	}
}

func mustWrite(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}
