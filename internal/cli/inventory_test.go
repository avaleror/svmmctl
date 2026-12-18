package cli_test

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const twoVMs = `{"vms":[
 {"agent_id":"svma-kvm1","uuid":"u-1","name":"web","state":"running","vcpus":2,"memory_bytes":2147483648,"host_name":"kvm1","cluster_name":"lab"},
 {"agent_id":"svma-kvm1","uuid":"u-2","name":"web-2","state":"shutoff","vcpus":1,"memory_bytes":1073741824,"host_name":"kvm1","cluster_name":"lab"}]}`

func TestVmsTableAndFilters(t *testing.T) {
	var query string
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		io.WriteString(w, twoVMs)
	})
	code, out, errs := run(t, getenv, "", "vms", "-state", "running", "-q", "web")
	if code != 0 || !strings.HasPrefix(out, "NAME") || !strings.Contains(out, "svma-kvm1/u-1") || !strings.Contains(out, "2.0Gi") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	if query != "q=web&state=running" {
		t.Fatalf("query %q", query)
	}
	if code, _, _ := run(t, getenv, "", "vms", "extra"); code != 2 {
		t.Fatalf("positional argument: code=%d", code)
	}
}

func TestClustersAndHostsTables(t *testing.T) {
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/clusters":
			io.WriteString(w, `{"clusters":[{"id":"c1","name":"lab","hosts":2,"alive_hosts":1,"vms":3}]}`)
		case "/api/v1/hosts":
			io.WriteString(w, `{"hosts":[{"uuid":"h1","hostname":"kvm1","cluster_name":"","alive":true,"cpu_count":8,"memory_bytes":0,"vm_count":3}]}`)
		}
	})
	if code, out, _ := run(t, getenv, "", "clusters"); code != 0 || !strings.Contains(out, "lab   c1  2      1      3") {
		t.Fatalf("clusters: code=%d out=%q", code, out)
	}
	if code, out, _ := run(t, getenv, "", "hosts"); code != 0 || !strings.Contains(out, "kvm1") || !strings.Contains(out, "-") {
		t.Fatalf("hosts: code=%d out=%q", code, out)
	}
}

func TestVmActionByNameWaitsForTheCommand(t *testing.T) {
	var polls atomic.Int32
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/vms":
			io.WriteString(w, twoVMs) // q=web also finds web-2: only the exact name counts
		case r.Method == "POST" && r.URL.Path == "/api/v1/vms/svma-kvm1/u-1/actions/stop":
			w.WriteHeader(202)
			io.WriteString(w, `{"command":{"id":"cmd-7","agent_id":"svma-kvm1","url":"/api/v1/commands/cmd-7"}}`)
		case r.URL.Path == "/api/v1/commands/cmd-7":
			status := "pending"
			if polls.Add(1) >= 3 {
				status = "ok"
			}
			io.WriteString(w, `{"command":{"id":"cmd-7","action":"stop_vm","status":"`+status+`"}}`)
		default:
			w.WriteHeader(404)
		}
	})
	code, out, errs := run(t, getenv, "", "vm", "stop", "-wait", "5s", "web")
	if code != 0 || !strings.Contains(out, "cmd-7 stop_vm: ok") || polls.Load() != 3 {
		t.Fatalf("code=%d out=%q err=%q polls=%d", code, out, errs, polls.Load())
	}
}

func TestVmActionWithoutWaitPrintsTheCommand(t *testing.T) {
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/vms/a/u/actions/start" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(202)
		io.WriteString(w, `{"command":{"id":"cmd-1","agent_id":"a"}}`)
	})
	if code, out, _ := run(t, getenv, "", "vm", "start", "a/u"); code != 0 || out != "start sent: command cmd-1\n" {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestVmNameMustBeUniqueAndKnown(t *testing.T) {
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"vms":[{"agent_id":"a","uuid":"1","name":"db"},{"agent_id":"b","uuid":"2","name":"db"}]}`)
	})
	if code, _, errs := run(t, getenv, "", "vm", "start", "db"); code != 1 || !strings.Contains(errs, "a/1 b/2") {
		t.Fatalf("two VMs: code=%d err=%q", code, errs)
	}
	if code, _, errs := run(t, getenv, "", "vm", "start", "nope"); code != 1 || !strings.Contains(errs, `no VM named "nope"`) {
		t.Fatalf("no VM: code=%d err=%q", code, errs)
	}
}

func TestFailedCommandExitsOne(t *testing.T) {
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"command":{"id":"c9","action":"start_vm","status":"error","result":{"error_code":"libvirt","message":"no such domain"}}}`)
	})
	code, out, errs := run(t, getenv, "", "command", "c9")
	if code != 1 || !strings.Contains(out, "c9 start_vm: error") || !strings.Contains(errs, "libvirt no such domain") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
}

func TestVmUsageErrors(t *testing.T) {
	getenv := func(string) string { return "" }
	for _, args := range [][]string{
		{"vm"}, {"vm", "explode", "a/u"}, {"vm", "start"}, {"vm", "start", "a/u", "b/v"},
		{"vm", "show", "-wait", "1s", "a/u"}, {"vm", "start", "-wait", "-1s", "a/u"}, {"command"},
	} {
		if code, _, _ := run(t, getenv, "", args...); code != 2 {
			t.Errorf("%v: code=%d, want 2", args, code)
		}
	}
}

func TestWaitRetriesABriefOutage(t *testing.T) {
	var polls atomic.Int32
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		switch polls.Add(1) {
		case 1:
			io.WriteString(w, `{"command":{"id":"c1","action":"start_vm","status":"pending"}}`)
		case 2, 3:
			w.WriteHeader(503)
			io.WriteString(w, `{"error":{"code":"unavailable","message":"Try again."}}`)
		default:
			io.WriteString(w, `{"command":{"id":"c1","action":"start_vm","status":"ok"}}`)
		}
	})
	code, out, errs := run(t, getenv, "", "command", "-wait", "5s", "c1")
	if code != 0 || !strings.Contains(out, "c1 start_vm: ok") || polls.Load() != 4 {
		t.Fatalf("code=%d out=%q err=%q polls=%d", code, out, errs, polls.Load())
	}
}

func TestWaitDoesNotRetryAnAnswerThatWillNotChange(t *testing.T) {
	var polls atomic.Int32
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		polls.Add(1)
		w.WriteHeader(404)
		io.WriteString(w, `{"error":{"code":"not_found","message":"Not found."}}`)
	})
	code, _, errs := run(t, getenv, "", "command", "-wait", "5s", "gone")
	if code != 1 || polls.Load() != 1 || !strings.Contains(errs, "outcome is unknown") {
		t.Fatalf("code=%d err=%q polls=%d", code, errs, polls.Load())
	}
}

func TestWaitEndsAtTheDeadline(t *testing.T) {
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		select { // a server that never answers: the wait must still end on time
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	start := time.Now()
	code, _, errs := run(t, getenv, "", "command", "-wait", "200ms", "slow")
	if code != 1 || time.Since(start) > 5*time.Second || !strings.Contains(errs, "no answer about command slow") {
		t.Fatalf("code=%d err=%q after %s", code, errs, time.Since(start))
	}
}

func TestOnlyOkIsSuccess(t *testing.T) {
	getenv := env(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"command":{"id":"c2","action":"start_vm","status":"exploded"}}`)
	})
	if code, _, errs := run(t, getenv, "", "command", "c2"); code != 1 || !strings.Contains(errs, `"exploded"`) {
		t.Fatalf("code=%d err=%q", code, errs)
	}
}
