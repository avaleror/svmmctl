package cli_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

type jsonRun struct {
	Results []struct{ ID, Name, Action, Reason string }
	Exit    int
}

// diff, apply and delete print one JSON object with -o json: the results and the exit status.
func TestJSONOutputOfDiffApplyDelete(t *testing.T) {
	getenv := psEnv(t)
	dir := t.TempDir()
	psFile(t, dir, "db.yaml")
	file := filepath.Join(dir, "db.yaml")
	step := func(wantExit int, wantAction string, args ...string) {
		t.Helper()
		code, out, errs := psRun(getenv, append([]string{"-o", "json"}, args...)...)
		var r jsonRun
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v: not one JSON object: %q (%v)", args, out, err)
		}
		if code != wantExit || r.Exit != wantExit || len(r.Results) != 1 || r.Results[0].Action != wantAction || r.Results[0].ID != psID {
			t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errs)
		}
	}
	step(4, "create", "diff", "-f", dir)
	step(0, "created", "apply", "-f", dir)
	step(0, "unchanged", "apply", "-f", dir)
	step(5, "refused", "delete", "-manager", "other", "-f", file)
	step(0, "deleted", "delete", "-f", file)
}
