package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseTargets(t *testing.T) {
	ts, err := parseTargets([]string{"main=main", "1621=djs/config-write-safety"})

	if err != nil || len(ts) != 2 || ts[1].label != "1621" || ts[1].ref != "djs/config-write-safety" {
		t.Errorf("parseTargets = %+v, %v", ts, err)
	}
}

func TestParseTargetsRejectsBadInput(t *testing.T) {
	for _, bad := range [][]string{nil, {"main"}, {"=main"}, {"main="}, {"a=x", "a=y"},
		{"a/b=x"}, {"..=x"}, {".=x"}, {"a,b=x"}, {"a b=x"}, {"manifest.json=x"}} {
		_, err := parseTargets(bad)

		if err == nil {
			t.Errorf("parseTargets(%q) should fail", bad)
		}
	}
}

func TestBuildsEnv(t *testing.T) {
	got := buildsEnv("/repo", []target{{label: "main"}, {label: "split-3"}})

	bin := func(label string) string {
		return filepath.Join("/repo", "test", "bin", "eval", label, "confluent")
	}
	want := "main=" + bin("main") + ",split-3=" + bin("split-3")
	if got != want {
		t.Errorf("buildsEnv = %q, want %q", got, want)
	}
}

func TestClearManifest(t *testing.T) {
	root := t.TempDir()
	path := manifestPath(root)
	writeFile(t, path, "{}")

	err := clearManifest(root)

	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("manifest still present: %v", err)
	}
	if err := clearManifest(root); err != nil {
		t.Errorf("clearManifest on a missing manifest = %v, want nil", err)
	}
}

func TestCopyExecutableSetsMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no unix mode bits")
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	writeFile(t, src, "bin")
	writeFile(t, dst, "stale")
	if err := os.Chmod(dst, 0o600); err != nil {
		t.Fatal(err)
	}

	err := copyExecutable(src, dst)

	info, statErr := os.Stat(dst)
	if err != nil || statErr != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("copyExecutable = %v, stat = %v, %v; want mode 0755", err, info, statErr)
	}
}

func TestExtractRef(t *testing.T) {
	requireTools(t, "git", "tar")
	root := newRepo(t, 1)
	dir := t.TempDir()

	err := extractRef(root, "HEAD", dir)

	got, readErr := os.ReadFile(filepath.Join(dir, "big.bin"))
	if err != nil || readErr != nil || len(got) != 1 {
		t.Errorf("extractRef = %v, read = %v, len %d", err, readErr, len(got))
	}
}

func TestExtractReturnsWhenTarExitsEarly(t *testing.T) {
	requireTools(t, "git", "sh")
	// 2MB comfortably overfills the 16-64KB pipe buffer on macOS and Linux
	root := newRepo(t, 2<<20)
	done := make(chan error, 1)

	go func() { done <- extract(root, "HEAD", exec.Command("sh", "-c", "exit 1")) }()

	select {
	case err := <-done:
		if err == nil || !strings.HasPrefix(err.Error(), "tar:") {
			t.Errorf("extract = %v, want a tar error", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("extract hung after tar exited early")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// requireTools skips the test where buildrefs' external tools are unavailable (it is a mac/linux
// dev tool, but its package is tested on every CI platform).
func requireTools(t *testing.T, tools ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("buildrefs shells out to unix tools")
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found on PATH", tool)
		}
	}
}

// newRepo creates a git repo with one commit holding big.bin of the given size.
func newRepo(t *testing.T, size int) string {
	t.Helper()
	unsetGitRepoEnv(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "big.bin"), strings.Repeat("x", size))
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"commit", "-q", "-m", "init"},
	} {
		// explicit identity and no signing, so neither CI nor a global git config matters
		cmd := exec.Command("git", append([]string{
			"-c", "user.name=eval", "-c", "user.email=eval@example.com",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return root
}

// unsetGitRepoEnv drops the variables a git hook sets, which would point git (including the code
// under test) at the caller's repo; t.Setenv registers the restore.
func unsetGitRepoEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
}
