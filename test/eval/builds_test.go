//go:build eval

package eval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBuilds(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name    string
		spec    string
		want    []string
		wantErr string // substring the error must contain; empty means success
	}{
		{"ordered pair", "main=" + a + ",tip=" + b, []string{"main", "tip"}, ""},
		{"missing equals", "main" + a, nil, "main" + a},
		{"empty label", "=" + a, nil, "=" + a},
		{"empty path", "main=", nil, "main="},
		{"duplicate label", "main=" + a + ",main=" + b, nil, `duplicate label "main"`},
		{"nonexistent binary", "main=" + filepath.Join(dir, "nope"), nil, filepath.Join(dir, "nope")},
		{"empty spec", "", nil, "EVAL_BUILDS is empty"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseBuilds(tc.spec)

			if (err != nil) != (tc.wantErr != "") {
				t.Fatalf("err = %v, wantErr %q", err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %q, want it to name %q", err, tc.wantErr)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %d builds, want %d", len(got), len(tc.want))
			}
			for i, w := range tc.want {
				if got[i].Label != w {
					t.Errorf("build %d = %q, want %q", i, got[i].Label, w)
				}
			}
		})
	}
}

func TestManifestAnnotate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, []byte(`{"main":{"ref":"main","sha":"e83518c35"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := ReadManifest(path)
	got := m.Annotate([]Build{{Label: "main"}, {Label: "other"}})

	if err != nil || len(got) != 2 || got[0].SHA != "e83518c35" || got[0].Ref != "main" || got[1].SHA != "" {
		t.Errorf("annotate = %+v, %v", got, err)
	}
	if empty, err := ReadManifest(filepath.Join(t.TempDir(), "missing.json")); err != nil || len(empty) != 0 {
		t.Errorf("missing manifest = %v, %v; want empty, nil", empty, err)
	}
}
