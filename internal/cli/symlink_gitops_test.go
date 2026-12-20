package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A symlink into a gitops repository is still the gitops repository: apply and delete -f refuse
// it before any request (no server is configured here).
func TestSymlinkIntoGitOpsIsRefused(t *testing.T) {
	repo, links := t.TempDir(), t.TempDir()
	os.Mkdir(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, "gitops.yaml"), []byte("repo_id: lab\n"), 0o600)
	writeFile(t, repo, "wl/a.yaml", wlYAML(idA, "web", 512))
	dirLink, fileLink := filepath.Join(links, "dir"), filepath.Join(links, "a.yaml")
	if err := os.Symlink(filepath.Join(repo, "wl"), dirLink); err != nil {
		t.Skip(err)
	}
	os.Symlink(filepath.Join(repo, "wl", "a.yaml"), fileLink)
	noEnv := func(string) string { return "" }
	for _, args := range [][]string{
		{"apply", "-f", dirLink},
		{"apply", "-prune", "-f", dirLink},
		{"delete", "-f", fileLink},
	} {
		code, _, errs := svmmctl(t, noEnv, args...)
		if code != 5 || !strings.Contains(strings.ToLower(errs), "gitops") {
			t.Errorf("%v: code=%d err=%q", args, code, errs)
		}
	}
}
