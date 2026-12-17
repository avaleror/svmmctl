// Package client talks to the SVMM REST API (/api/v1) with a bearer token.
package client

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

// Config is where the server is and how to prove who we are.
type Config struct {
	Server    string // https://host:port, from SVMM_SERVER
	Token     string // from SVMM_TOKEN
	TokenFile string // read when Token is empty, from SVMM_TOKEN_FILE
	CAFile    string // PEM bundle for a server certificate from a private CA, from SVMM_CA
}

// Client sends requests to one SVMM server.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// APIError is an answer of 400 or more, with the server's own code and message when it sent them.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	if e.Code != "" {
		return fmt.Sprintf("%d %s: %s", e.Status, e.Code, msg)
	}
	return fmt.Sprintf("%d: %s", e.Status, msg)
}

// New checks cfg and builds a client. Only https is accepted: the token must never travel in clear.
func New(cfg Config) (*Client, error) {
	if cfg.Server == "" {
		return nil, errors.New("no server: set SVMM_SERVER, for example https://svmm.example.com:4443")
	}
	u, err := url.Parse(cfg.Server)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("SVMM_SERVER %q is not a URL", cfg.Server)
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("SVMM_SERVER must use https, not %q", u.Scheme)
	}
	if u.User != nil {
		return nil, errors.New("SVMM_SERVER must not carry credentials; use SVMM_TOKEN")
	}
	token := cfg.Token
	if token == "" && cfg.TokenFile != "" {
		b, err := os.ReadFile(cfg.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("token file: %w", err)
		}
		token = strings.TrimSpace(string(b))
	}
	if token == "" {
		return nil, errors.New("no token: set SVMM_TOKEN or SVMM_TOKEN_FILE")
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA file %s holds no PEM certificate", cfg.CAFile)
		}
		tlsCfg.RootCAs = pool
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1"
	return &Client{
		base:  u,
		token: token,
		http: &http.Client{
			Timeout:   60 * time.Second,
			Transport: &http.Transport{TLSClientConfig: tlsCfg, Proxy: http.ProxyFromEnvironment},
			// A redirect could send the bearer token to another host: refuse every one.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// CheckPath accepts an API path such as /vms or /commands/ID?x=1, relative to /api/v1.
func CheckPath(p string) error {
	raw, _, _ := strings.Cut(p, "?")
	if !strings.HasPrefix(raw, "/") || strings.Contains(raw, "//") || strings.Contains(raw, "\\") {
		return fmt.Errorf("API path %q must start with / and be relative to /api/v1", p)
	}
	if path.Clean(raw) != strings.TrimSuffix(raw, "/") && raw != "/" {
		return fmt.Errorf("API path %q must not contain . or .. segments", p)
	}
	return nil
}

// Do sends one request and returns the answer body. A JSON body is sent when body is not nil.
// Answers of 300 or more come back as *APIError; redirects are never followed.
func (c *Client) Do(method, p string, body []byte) ([]byte, error) {
	if err := CheckPath(p); err != nil {
		return nil, err
	}
	raw, query, _ := strings.Cut(p, "?")
	u := *c.base
	u.Path += raw
	u.RawQuery = query
	var rd io.Reader
	if body != nil {
		if !json.Valid(body) {
			return nil, errors.New("the request body is not valid JSON")
		}
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		apiErr := &APIError{Status: resp.StatusCode}
		var e struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if json.Unmarshal(out, &e) == nil {
			apiErr.Code, apiErr.Message = e.Error.Code, e.Error.Message
		}
		if resp.StatusCode < 400 {
			apiErr.Message = "the server answered with a redirect, which svmmctl does not follow"
		}
		return out, apiErr
	}
	return out, nil
}
