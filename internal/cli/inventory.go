package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/virtmm/svmmctl/internal/client"
)

// pollEvery is how often command --wait asks for the command's status.
var pollEvery = time.Second

var powerActions = []string{"start", "stop", "force_stop", "reboot", "pause", "resume"}

type vm struct {
	AgentID     string `json:"agent_id"`
	UUID        string `json:"uuid"`
	Name        string `json:"name"`
	State       string `json:"state"`
	VCPUs       int    `json:"vcpus"`
	MemoryBytes int64  `json:"memory_bytes"`
	HostName    string `json:"host_name"`
	ClusterName string `json:"cluster_name"`
}

type command struct {
	ID     string          `json:"id"`
	Action string          `json:"action"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result"`
}

// subFlags parses the flags of a subcommand; Go's flag package stops at the first
// argument that is not a flag, so flags must come before the positional arguments.
func subFlags(name string, args []string, define func(*flag.FlagSet)) ([]string, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	define(fs)
	if err := fs.Parse(args); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	return fs.Args(), nil
}

func clusters(c *client.Client, stdout io.Writer, output string) error {
	out, err := c.Do("GET", "/clusters", nil)
	if err != nil || output == "json" {
		return write(stdout, out, err)
	}
	var r struct {
		Clusters []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			Hosts      int    `json:"hosts"`
			AliveHosts int    `json:"alive_hosts"`
			VMs        int    `json:"vms"`
		} `json:"clusters"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return fmt.Errorf("unexpected answer from /clusters: %w", err)
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tID\tHOSTS\tALIVE\tVMS")
	for _, cl := range r.Clusters {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\n", cl.Name, cl.ID, cl.Hosts, cl.AliveHosts, cl.VMs)
	}
	return tw.Flush()
}

func hosts(c *client.Client, stdout io.Writer, output string) error {
	out, err := c.Do("GET", "/hosts", nil)
	if err != nil || output == "json" {
		return write(stdout, out, err)
	}
	var r struct {
		Hosts []struct {
			UUID        string `json:"uuid"`
			Hostname    string `json:"hostname"`
			ClusterName string `json:"cluster_name"`
			Alive       bool   `json:"alive"`
			CPUCount    int    `json:"cpu_count"`
			MemoryBytes int64  `json:"memory_bytes"`
			VMCount     int    `json:"vm_count"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return fmt.Errorf("unexpected answer from /hosts: %w", err)
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "HOSTNAME\tUUID\tCLUSTER\tALIVE\tCPUS\tMEMORY\tVMS")
	for _, h := range r.Hosts {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%d\t%s\t%d\n", h.Hostname, h.UUID, dash(h.ClusterName), h.Alive, h.CPUCount, gib(h.MemoryBytes), h.VMCount)
	}
	return tw.Flush()
}

func vmsPath(q, cluster, host, state string) string {
	v := url.Values{}
	for k, val := range map[string]string{"q": q, "cluster_id": cluster, "host_uuid": host, "state": state} {
		if val != "" {
			v.Set(k, val)
		}
	}
	if len(v) == 0 {
		return "/vms"
	}
	return "/vms?" + v.Encode()
}

func listVMs(c *client.Client, p string) ([]byte, []vm, error) {
	out, err := c.Do("GET", p, nil)
	if err != nil {
		return out, nil, err
	}
	var r struct {
		VMs []vm `json:"vms"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return out, nil, fmt.Errorf("unexpected answer from /vms: %w", err)
	}
	return out, r.VMs, nil
}

func vms(c *client.Client, stdout io.Writer, output, p string) error {
	out, list, err := listVMs(c, p)
	if err != nil || output == "json" {
		return write(stdout, out, err)
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tHOST\tCLUSTER\tVCPUS\tMEMORY\tID")
	for _, v := range list {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s/%s\n", v.Name, v.State, dash(v.HostName), dash(v.ClusterName), v.VCPUs, gib(v.MemoryBytes), v.AgentID, v.UUID)
	}
	return tw.Flush()
}

// resolveVM turns AGENT_ID/UUID or a VM name into the VM's API path. A name must match exactly one VM.
func resolveVM(c *client.Client, ref string) (string, error) {
	if agent, uuid, ok := strings.Cut(ref, "/"); ok {
		if agent == "" || uuid == "" || strings.ContainsAny(uuid, "/?") {
			return "", fmt.Errorf("VM %q is not AGENT_ID/UUID", ref)
		}
		return "/vms/" + url.PathEscape(agent) + "/" + url.PathEscape(uuid), nil
	}
	_, list, err := listVMs(c, vmsPath(ref, "", "", ""))
	if err != nil {
		return "", err
	}
	var found []vm
	for _, v := range list {
		if v.Name == ref {
			found = append(found, v)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no VM named %q", ref)
	case 1:
		return "/vms/" + url.PathEscape(found[0].AgentID) + "/" + url.PathEscape(found[0].UUID), nil
	}
	ids := make([]string, len(found))
	for i, v := range found {
		ids[i] = v.AgentID + "/" + v.UUID
	}
	return "", fmt.Errorf("%d VMs are named %q, use AGENT_ID/UUID: %s", len(found), ref, strings.Join(ids, " "))
}

func vmShow(c *client.Client, stdout io.Writer, ref string) error {
	p, err := resolveVM(c, ref)
	if err != nil {
		return err
	}
	out, err := c.Do("GET", p, nil)
	return write(stdout, out, err)
}

func vmPower(c *client.Client, stdout io.Writer, output, action, ref string, wait time.Duration) error {
	p, err := resolveVM(c, ref)
	if err != nil {
		return err
	}
	out, err := c.Do("POST", p+"/actions/"+action, nil)
	if err != nil {
		return write(stdout, out, err)
	}
	var r struct {
		Command command `json:"command"`
	}
	if err := json.Unmarshal(out, &r); err != nil || r.Command.ID == "" {
		return fmt.Errorf("unexpected answer to %s: %s", action, strings.TrimSpace(string(out)))
	}
	if wait == 0 {
		if output == "json" {
			return write(stdout, out, nil)
		}
		_, err := fmt.Fprintf(stdout, "%s sent: command %s\n", action, r.Command.ID)
		return err
	}
	return commandShow(c, stdout, output, r.Command.ID, wait)
}

// commandShow prints a command. With wait > 0 it polls until the command leaves pending or wait
// passes. While waiting, a network error or a 5xx answer is retried until the deadline, and no
// single request outlives it: the action may well succeed while the network or a proxy blinks.
func commandShow(c *client.Client, stdout io.Writer, output, id string, wait time.Duration) error {
	start := time.Now()
	deadline := start.Add(wait)
	for {
		out, err := pollCommand(c, id, wait, deadline)
		if err != nil {
			if wait > 0 && retryable(err) && time.Now().Before(deadline) {
				sleepUntil(deadline)
				continue
			}
			var apiErr *client.APIError
			switch {
			case errors.As(err, &apiErr) && apiErr.Status == 404:
				return fmt.Errorf("command %s is not known to the server: a wrong id, or one it no longer keeps "+
					"(commands are kept for a while after they end, and not across a server restart); its outcome is unknown", id)
			case wait > 0 && errors.Is(err, context.DeadlineExceeded):
				return fmt.Errorf("no answer about command %s within %s: %w", id, wait, err)
			}
			return write(stdout, out, err)
		}
		var r struct {
			Command command `json:"command"`
		}
		if err := json.Unmarshal(out, &r); err != nil {
			return fmt.Errorf("unexpected answer from /commands: %w", err)
		}
		if r.Command.Status == "pending" && wait > 0 && time.Now().Before(deadline) {
			sleepUntil(deadline)
			continue
		}
		if output == "json" {
			if err := write(stdout, out, nil); err != nil {
				return err
			}
		} else if _, err := fmt.Fprintf(stdout, "command %s %s: %s\n", r.Command.ID, r.Command.Action, r.Command.Status); err != nil {
			return err
		}
		switch r.Command.Status {
		case "ok":
			return nil
		case "pending":
			if wait > 0 {
				return fmt.Errorf("command %s still pending after %s", id, time.Since(start).Round(time.Second))
			}
			return nil // asked for the state, not to wait: pending is an answer
		case "error", "timeout":
			return fmt.Errorf("command %s ended with %s: %s", id, r.Command.Status, resultMessage(r.Command.Result))
		default:
			return fmt.Errorf("command %s has a status svmmctl does not know: %q", id, r.Command.Status)
		}
	}
}

// pollCommand asks for a command once; while waiting, the request ends at the deadline.
func pollCommand(c *client.Client, id string, wait time.Duration, deadline time.Time) ([]byte, error) {
	ctx := context.Background()
	if wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	return c.DoContext(ctx, "GET", "/commands/"+url.PathEscape(id), nil)
}

// retryable is a failure worth asking again about: the network, or a server or proxy that is
// busy or briefly away. An answer such as 401, 403 or 404 will not change.
func retryable(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status >= 500 || apiErr.Status == 429
	}
	return true
}

// sleepUntil waits pollEvery, or less when the deadline is nearer.
func sleepUntil(deadline time.Time) {
	time.Sleep(min(pollEvery, max(time.Until(deadline), 0)))
}

func resultMessage(raw json.RawMessage) string {
	var r struct {
		Message   string `json:"message"`
		ErrorCode string `json:"error_code"`
	}
	if json.Unmarshal(raw, &r) == nil && (r.Message != "" || r.ErrorCode != "") {
		return strings.TrimSpace(r.ErrorCode + " " + r.Message)
	}
	return "no details"
}

// write prints an answer body, or returns err without printing the error body.
func write(stdout io.Writer, out []byte, err error) error {
	if err != nil {
		return err
	}
	return emit(stdout, out)
}

// emit prints a body with a final newline. A failed write is an error: a full disk or a closed
// pipe must not end in exit 0 with the answer lost.
func emit(stdout io.Writer, out []byte) error {
	if len(out) == 0 {
		return nil
	}
	if _, err := stdout.Write(out); err != nil {
		return err
	}
	if out[len(out)-1] != '\n' {
		_, err := fmt.Fprintln(stdout)
		return err
	}
	return nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func gib(b int64) string {
	if b <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1fGi", float64(b)/(1<<30))
}

var errNeedsVM = errors.New("needs a VM: NAME or AGENT_ID/UUID")
