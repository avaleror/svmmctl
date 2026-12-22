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
	} {
		code, _, errs := svmmctl(t, noEnv, args...)
		if code != 5 || !strings.Contains(strings.ToLower(errs), "gitops") {
			t.Errorf("%v: code=%d err=%q", args, code, errs)
		}
	}
}

// A workload file that is a symlink is refused, alone or inside a directory.
func TestSymlinkedWorkloadFileIsRefused(t *testing.T) {
	real, dir := t.TempDir(), t.TempDir()
	target := writeFile(t, real, "a.yaml", wlYAML(idA, "web", 512))
	link := filepath.Join(dir, "a.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	noEnv := func(string) string { return "" }
	for _, args := range [][]string{{"diff", "-f", link}, {"apply", "-f", dir}, {"delete", "-f", link}} {
		code, _, errs := svmmctl(t, noEnv, args...)
		if code != 5 || !strings.Contains(errs, "symlink") {
			t.Errorf("%v: code=%d err=%q", args, code, errs)
		}
	}
}
