//go:build eval && !windows

package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// FileState identifies a file's content and identity; inode and mtime catch a rewrite with
// identical bytes, which is the harmful stale-base save a content hash alone would miss.
type FileState struct {
	Hash    string
	Inode   uint64
	ModTime time.Time
}

// SnapshotHome records every regular file under home by relative path, skipping `.lock` sidecars
// because they are touched by every locked read.
func SnapshotHome(home string) (map[string]FileState, error) {
	out := map[string]FileState{}
	err := filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(d.Name(), ".lock") {
			return err
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		st := FileState{Hash: hex.EncodeToString(sum[:]), ModTime: info.ModTime()}
		if sys, ok := info.Sys().(*syscall.Stat_t); ok {
			st.Inode = uint64(sys.Ino)
		}
		out[rel] = st
		return nil
	})
	return out, err
}

// ChangedFiles returns the sorted paths that were added, removed, or differ in any field.
func ChangedFiles(before, after map[string]FileState) []string {
	var changed []string
	for path, a := range after {
		if b, ok := before[path]; !ok || b != a {
			changed = append(changed, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}
