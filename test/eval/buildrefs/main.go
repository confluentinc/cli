// Command buildrefs builds one build-for-integration-test CLI binary per git ref for the eval's
// build matrix, without touching the current checkout.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const manifestName = "manifest.json"

// validLabel keeps labels safe as a directory name and as an `EVAL_BUILDS` key (no separators or
// commas).
var validLabel = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

type target struct {
	label string
	ref   string
}

type manifestEntry struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "buildrefs:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	targets, err := parseTargets(args)
	if err != nil {
		return err
	}
	root, err := gitOutput("", "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	// a failed run must not leave a manifest describing binaries from an earlier run
	if err := clearManifest(root); err != nil {
		return err
	}
	manifest := map[string]manifestEntry{}
	for _, t := range targets {
		sha, err := gitOutput(root, "rev-parse", "--verify", "--short", t.ref+"^{commit}")
		if err != nil {
			return fmt.Errorf("%s: %w", t.label, err)
		}
		if err := buildOne(root, t, sha); err != nil {
			return fmt.Errorf("%s: %w", t.label, err)
		}
		manifest[t.label] = manifestEntry{Ref: t.ref, SHA: sha}
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(manifestPath(root), data, 0o644); err != nil {
		return err
	}
	fmt.Printf("EVAL_BUILDS=%q\n", buildsEnv(root, targets))
	return nil
}

func manifestPath(root string) string {
	return filepath.Join(root, "test", "bin", "eval", manifestName)
}

func clearManifest(root string) error {
	if err := os.Remove(manifestPath(root)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func parseTargets(args []string) ([]target, error) {
	if len(args) == 0 {
		return nil, errors.New("usage: buildrefs <label>=<ref> ...")
	}
	seen := map[string]bool{}
	ts := make([]target, 0, len(args))
	for _, a := range args {
		label, ref, ok := strings.Cut(a, "=")
		if !ok || label == "" || ref == "" {
			return nil, fmt.Errorf("argument %q: want label=ref", a)
		}
		if !validLabel.MatchString(label) || label == "." || label == ".." || label == manifestName {
			return nil, fmt.Errorf("argument %q: label must match %s and not be %q, %q or %q",
				a, validLabel, ".", "..", manifestName)
		}
		if seen[label] {
			return nil, fmt.Errorf("duplicate label %q", label)
		}
		seen[label] = true
		ts = append(ts, target{label: label, ref: ref})
	}
	return ts, nil
}

func buildsEnv(root string, ts []target) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = t.label + "=" + binPath(root, t.label)
	}
	return strings.Join(parts, ",")
}

func binPath(root, label string) string {
	return filepath.Join(root, "test", "bin", "eval", label, "confluent")
}

// buildOne builds sha from a `git archive` extraction in a temp dir (no worktree, so a crash
// leaves nothing registered in the shared `.git`) and copies the binary out.
func buildOne(root string, t target, sha string) error {
	tmp, err := os.MkdirTemp("", "eval-buildrefs-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := extractRef(root, sha, tmp); err != nil {
		return err
	}

	cmd := exec.Command("make", "build-for-integration-test")
	cmd.Dir = tmp
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("make build-for-integration-test: %w", err)
	}
	dst := binPath(root, t.label)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return copyExecutable(filepath.Join(tmp, "test", "bin", "confluent"), dst)
}

// extractRef unpacks the tree at ref into dir by piping `git archive` into `tar`.
func extractRef(root, ref, dir string) error {
	return extract(root, ref, exec.Command("tar", "-x", "-C", dir))
}

// extract pipes `git archive ref` into untar's stdin.
func extract(root, ref string, untar *exec.Cmd) error {
	archive := exec.Command("git", "archive", "--format=tar", ref)
	archive.Dir = root
	archive.Stderr = os.Stderr
	untar.Stderr = os.Stderr

	pipe, err := archive.StdoutPipe()
	if err != nil {
		return err
	}
	untar.Stdin = pipe
	if err := archive.Start(); err != nil {
		return fmt.Errorf("git archive %s: %w", ref, err)
	}
	untarErr := untar.Run()
	// if tar quit early, git is blocked writing into a full pipe; closing our read end gives it
	// SIGPIPE so Wait returns instead of hanging
	_ = pipe.Close()
	archiveErr := archive.Wait()
	if untarErr != nil {
		return fmt.Errorf("tar: %w", untarErr)
	}
	if archiveErr != nil {
		return fmt.Errorf("git archive %s: %w", ref, archiveErr)
	}
	return nil
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	// OpenFile's mode only applies on create; fix up a pre-existing dst and the umask
	if err := out.Chmod(0o755); err != nil {
		out.Close()
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}
