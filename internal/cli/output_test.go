package cli_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/virtmm/svmmctl/internal/cli"
)

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

// A lost answer must not exit 0.
func TestAFailedWriteIsAnError(t *testing.T) {
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/vms/a/u/actions/start":
			w.WriteHeader(202)
			io.WriteString(w, `{"command":{"id":"c1","agent_id":"a"}}`)
		default:
			io.WriteString(w, `{"vms":[]}`)
		}
	})
	for _, args := range [][]string{
		{"api", "GET", "/vms"},
		{"-o", "json", "vms"},
		{"vm", "start", "a/u"},
	} {
		var errb strings.Builder
		if code := cli.Run(args, strings.NewReader(""), fullDisk{}, &errb, getenv); code != 1 || !strings.Contains(errb.String(), "no space") {
			t.Errorf("%v: code=%d err=%q", args, code, errb.String())
		}
	}
}

func TestMalformedBodyIsAUsageError(t *testing.T) {
	sent := false
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) { sent = true })
	code, _, errs := run(t, getenv, `{`, "api", "POST", "/clusters", "-d", "-")
	if code != 2 || sent || !strings.Contains(errs, "not valid JSON") {
		t.Fatalf("code=%d sent=%v err=%q", code, sent, errs)
	}
}
