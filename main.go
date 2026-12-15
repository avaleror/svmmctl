package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	if err := run(os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("svmm-cli", flag.ContinueOnError)
	flags.SetOutput(stderr)
	server := flags.String("url", getenv("SVMM_URL"), "SVMM server URL (or SVMM_URL)")
	method := flags.String("method", "GET", "HTTP method: GET, POST, PUT, PATCH or DELETE")
	data := flags.Bool("data", false, "read a JSON request body from standard input")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: svmm-cli [options] /path[?query]")
		fmt.Fprintln(stderr, "Requests are sent to /api/v1; set SVMM_TOKEN to an API token")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return errors.New("exactly one API path is required")
	}
	token := getenv("SVMM_TOKEN")
	if token == "" {
		return errors.New("SVMM_TOKEN is required")
	}
	base, err := url.Parse(*server)
	if err != nil || base == nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.ForceQuery {
		return errors.New("url must be an HTTP(S) server URL without credentials, query, or fragment")
	}
	path, err := url.ParseRequestURI(flags.Arg(0))
	if err != nil || path.IsAbs() || path.Host != "" || !strings.HasPrefix(path.Path, "/") ||
		strings.HasPrefix(path.Path, "//") || strings.Contains(path.Path, "\\") || path.Fragment != "" {
		return errors.New("API path must be an absolute path, optionally followed by a query")
	}
	for _, part := range strings.Split(path.Path, "/") {
		if part == "." || part == ".." {
			return errors.New("API path must not contain dot segments")
		}
	}
	base.RawPath = strings.TrimRight(base.EscapedPath(), "/") + "/api/v1" + path.EscapedPath()
	base.Path = strings.TrimRight(base.Path, "/") + "/api/v1" + path.Path
	base.RawQuery = path.RawQuery
	base.ForceQuery = path.ForceQuery

	verb := strings.ToUpper(*method)
	switch verb {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return errors.New("unsupported HTTP method")
	}
	var body io.Reader
	if *data {
		body = stdin
	}
	req, err := http.NewRequest(verb, base.String(), body)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if *data {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if _, err := io.Copy(stderr, resp.Body); err != nil {
			return fmt.Errorf("read error response: %w", err)
		}
		return fmt.Errorf("SVMM API returned %s", resp.Status)
	}
	if _, err := io.Copy(stdout, resp.Body); err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	return nil
}
