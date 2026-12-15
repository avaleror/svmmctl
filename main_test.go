package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.EscapedPath() != "/prefix/api/v1/vms/a%2Fb" || r.URL.RawQuery != "state=running" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		if r.Header.Get("Authorization") != "Bearer "+"test-token" || r.Header.Get("Accept") != "application/json" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected headers: %v", r.Header)
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"name":"vm"}` {
			t.Errorf("unexpected body: %s", body)
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()

	env := func(key string) string {
		return map[string]string{"SVMM_URL": server.URL + "/prefix", "SVMM_TOKEN": "test-token"}[key]
	}
	var out, stderr bytes.Buffer
	err := run([]string{"-method", "post", "-data", "/vms/a%2Fb?state=running"}, env, strings.NewReader(`{"name":"vm"}`), &out, &stderr)
	if err != nil || out.String() != `{"ok":true}` || stderr.Len() != 0 {
		t.Fatalf("run: %v, stdout: %q, stderr: %q", err, out.String(), stderr.String())
	}
}

func TestErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/redirect" {
			http.Redirect(w, r, "/api/v1/me", http.StatusFound)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()
	env := func(key string) string {
		return map[string]string{"SVMM_URL": server.URL, "SVMM_TOKEN": "test-token"}[key]
	}
	for _, path := range []string{"http://example.com/", "//example.com/", "/../me", "/%2e%2e/me", "/a\\b"} {
		if err := run([]string{path}, env, strings.NewReader(""), io.Discard, io.Discard); err == nil {
			t.Errorf("accepted invalid path %q", path)
		}
	}
	for _, path := range []string{"/me", "/redirect"} {
		var stderr bytes.Buffer
		err := run([]string{path}, env, strings.NewReader(""), io.Discard, &stderr)
		if err == nil {
			t.Errorf("expected error for %s", path)
		}
		if path == "/me" && !strings.Contains(stderr.String(), "unauthorized") {
			t.Errorf("missing error response: %q", stderr.String())
		}
	}
	if err := run([]string{"/me"}, func(string) string { return "" }, strings.NewReader(""), io.Discard, io.Discard); err == nil {
		t.Fatal("expected missing token error")
	}
}
