//go:build eval

package eval

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Build is one CLI binary under comparison; the first in a list is the baseline, the last the tip.
type Build struct {
	Label string
	Bin   string
	Ref   string
	SHA   string
}

// ParseBuilds parses EVAL_BUILDS ("label=/path/confluent,...") in order.
func ParseBuilds(spec string) ([]Build, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, errors.New("EVAL_BUILDS is empty")
	}
	seen := map[string]bool{}
	entries := strings.Split(spec, ",")
	builds := make([]Build, 0, len(entries))
	for _, entry := range entries {
		label, bin, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || label == "" || bin == "" {
			return nil, fmt.Errorf("EVAL_BUILDS entry %q: want label=/path/to/confluent", entry)
		}
		if seen[label] {
			return nil, fmt.Errorf("EVAL_BUILDS: duplicate label %q", label)
		}
		if _, err := os.Stat(bin); err != nil {
			return nil, fmt.Errorf("EVAL_BUILDS entry %q: %w", entry, err)
		}
		seen[label] = true
		builds = append(builds, Build{Label: label, Bin: bin})
	}
	return builds, nil
}

type ManifestEntry struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

// Manifest maps build labels to the ref and commit they were built from (written by buildrefs).
type Manifest map[string]ManifestEntry

// ReadManifest reads the manifest at path; a missing file is an empty manifest, not an error.
func ReadManifest(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Manifest{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return m, nil
}

// Annotate returns builds with Ref and SHA filled in from the manifest where the label matches.
func (m Manifest) Annotate(builds []Build) []Build {
	out := make([]Build, len(builds))
	for i, b := range builds {
		if e, ok := m[b.Label]; ok {
			b.Ref, b.SHA = e.Ref, e.SHA
		}
		out[i] = b
	}
	return out
}
