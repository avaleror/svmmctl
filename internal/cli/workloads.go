package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/virtmm/svmmctl/internal/client"
)

// exitError carries an exit status. Its message, when there is one, is printed by Run.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

// worse keeps the status that wins: 1, then 5 (refused), then 4 (changes), then 0.
func worse(a, b int) int {
	rank := map[int]int{exitFailed: 4, exitRefused: 3, exitChanges: 2, exitOK: 0}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

type workload struct {
	ID         string         `json:"id"`
	Spec       map[string]any `json:"spec"`
	ManagedBy  string         `json:"managed_by"`
	Generation int            `json:"generation"`
	Status     struct {
		Phase    string `json:"phase"`
		HostUUID string `json:"host_uuid"`
	} `json:"status"`
}

func (w *workload) name() string {
	s, _ := w.Spec["name"].(string)
	return dash(s)
}

func workloadPath(id string) string { return "/workloads/" + url.PathEscape(id) }

func listWorkloads(c *client.Client, managedBy string) ([]byte, []workload, error) {
	p := "/workloads"
	if managedBy != "" {
		p += "?managed_by=" + url.QueryEscape(managedBy)
	}
	out, err := c.Do("GET", p, nil)
	if err != nil {
		return out, nil, err
	}
	var r struct {
		Workloads []workload `json:"workloads"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return out, nil, fmt.Errorf("unexpected answer from /workloads: %w", err)
	}
	return out, r.Workloads, nil
}

// getWorkload returns the stored workload, or nil when there is none.
func getWorkload(c *client.Client, id string) (*workload, error) {
	out, err := c.Do("GET", workloadPath(id), nil)
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r struct {
		Workload workload `json:"workload"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, fmt.Errorf("unexpected answer from /workloads/%s: %w", id, err)
	}
	return &r.Workload, nil
}

// outWriter keeps the first write error, so a command that prints many lines can still end in
// exit 1 when its output was lost.
type outWriter struct {
	w   io.Writer
	err error
}

func (o *outWriter) Write(b []byte) (int, error) {
	if o.err != nil {
		return 0, o.err
	}
	n, err := o.w.Write(b)
	if err != nil {
		o.err = err
	}
	return n, err
}

// withOutput runs f with stdout wrapped and turns a lost write into exit 1.
func withOutput(stdout io.Writer, f func(io.Writer) error) error {
	o := &outWriter{w: stdout}
	err := f(o)
	if o.err == nil {
		return err
	}
	code := exitFailed
	var exit *exitError
	if errors.As(err, &exit) && exit.msg != "" {
		return &exitError{code: code, msg: exit.msg + "; writing output: " + o.err.Error()}
	}
	return &exitError{code: code, msg: "writing output: " + o.err.Error()}
}

func workloadsTable(c *client.Client, stdout io.Writer, output string) error {
	out, list, err := listWorkloads(c, "")
	if err != nil || output == "json" {
		return write(stdout, out, err)
	}
	return withOutput(stdout, func(stdout io.Writer) error { return workloadsRows(stdout, list) })
}

func workloadsRows(stdout io.Writer, list []workload) error {
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tPHASE\tHOST\tLIFECYCLE\tMANAGED_BY")
	for _, w := range list {
		lifecycle, _ := w.Spec["lifecycle"].(string)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", w.ID, w.name(), dash(w.Status.Phase), dash(w.Status.HostUUID), dash(lifecycle), dash(w.ManagedBy))
	}
	return tw.Flush()
}

func workloadShow(c *client.Client, stdout io.Writer, id string) error {
	out, err := c.Do("GET", workloadPath(id), nil)
	return write(stdout, out, err)
}

// deleteChecked reads each workload first and deletes it only when manager manages it, or with
// force. The DELETE carries the generation read, so a workload taken over meanwhile stays.
func deleteChecked(c *client.Client, stdout, stderr io.Writer, ids []string, names map[string]string, manager string, force bool) error {
	code := 0
	for _, id := range ids {
		cur, err := getWorkload(c, id)
		if err != nil {
			fmt.Fprintf(stderr, "svmmctl: %s %s: %v\n", id, dash(names[id]), err)
			code = worse(code, exitFailed)
			continue
		}
		gens := map[string]int{}
		if cur != nil {
			if names[id] == "" {
				names[id] = cur.name()
			}
			if cur.ManagedBy != manager && !force {
				fmt.Fprintf(stderr, "svmmctl: %s %s: refused: managed by %s, not %s (-manager %s or -force deletes it)\n",
					id, dash(names[id]), dash(cur.ManagedBy), manager, dash(cur.ManagedBy))
				code = worse(code, exitRefused)
				continue
			}
			gens[id] = cur.Generation
		}
		// Not found: the DELETE answers 404 as before.
		if err := deleteWorkloads(c, stdout, stderr, []string{id}, names, gens); err != nil {
			code = worse(code, exitFailed)
		}
	}
	if code != 0 {
		return &exitError{code: code}
	}
	return nil
}

// deleteWorkloads deletes by id. With a generation in gens, the DELETE carries If-Match, so a
// workload changed or taken over since it was read is not removed (412).
func deleteWorkloads(c *client.Client, stdout, stderr io.Writer, ids []string, names map[string]string, gens map[string]int) error {
	code := 0
	for _, id := range ids {
		var header http.Header
		if g, ok := gens[id]; ok {
			header = http.Header{"If-Match": {strconv.Quote(strconv.Itoa(g))}}
		}
		if _, err := c.DoHeader("DELETE", workloadPath(id), nil, header); err != nil {
			fmt.Fprintf(stderr, "svmmctl: %s %s: %v\n", id, dash(names[id]), err)
			code = 1
			continue
		}
		if _, err := fmt.Fprintf(stdout, "%s %s: deleted\n", id, dash(names[id])); err != nil {
			return err
		}
	}
	if code != 0 {
		return &exitError{code: code}
	}
	return nil
}

type reconcileOpts struct {
	manager string
	diff    bool // report only: no PUT, no DELETE
	prune   bool
	orphans bool // the files are the whole desired state: look for workloads without one
	force   bool
}

// reconcile makes the server's workloads of opts.manager match files, or with opts.diff only says how it would.
func reconcile(c *client.Client, stdout, stderr io.Writer, files []workloadFile, opts reconcileOpts) error {
	return withOutput(stdout, func(stdout io.Writer) error { return reconcileAll(c, stdout, stderr, files, opts) })
}

func reconcileAll(c *client.Client, stdout, stderr io.Writer, files []workloadFile, opts reconcileOpts) error {
	var mine []workload
	if opts.orphans {
		var err error
		if _, mine, err = listWorkloads(c, opts.manager); err != nil {
			return err
		}
	}
	// No files at all is far more often a wrong path or a broken commit than a wish to
	// delete everything, and a prune deletes disks too.
	if opts.prune && !opts.diff && len(files) == 0 {
		n := 0
		for _, w := range mine {
			if w.ManagedBy == opts.manager {
				n++
			}
		}
		if n > 0 {
			return &exitError{code: exitRefused, msg: fmt.Sprintf("no workload files in the desired state: refusing to prune %d workload(s) of %s", n, opts.manager)}
		}
	}
	code := 0
	for _, f := range files {
		code = worse(code, reconcileOne(c, stdout, stderr, f, opts))
	}
	inFiles := map[string]bool{}
	for _, f := range files {
		inFiles[f.ID] = true
	}
	for _, w := range mine {
		if inFiles[w.ID] || w.ManagedBy != opts.manager {
			continue
		}
		switch {
		case opts.diff:
			fmt.Fprintf(stdout, "%s %s: orphan\n", w.ID, w.name())
			code = worse(code, exitChanges)
		case opts.prune:
			if err := deleteWorkloads(c, stdout, stderr, []string{w.ID}, map[string]string{w.ID: w.name()}, map[string]int{w.ID: w.Generation}); err != nil {
				code = worse(code, exitFailed)
			}
		default:
			fmt.Fprintf(stdout, "%s %s: orphan (apply -prune deletes it)\n", w.ID, w.name())
		}
	}
	if code != 0 {
		return &exitError{code: code}
	}
	return nil
}

// reconcileOne handles one file and returns its exit status.
func reconcileOne(c *client.Client, stdout, stderr io.Writer, f workloadFile, opts reconcileOpts) int {
	line := func(format string, a ...any) {
		fmt.Fprintf(stdout, "%s %s: "+format+"\n", append([]any{f.ID, f.Name}, a...)...)
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "svmmctl: %s %s: %v\n", f.ID, f.Name, err)
		return 1
	}
	cur, err := getWorkload(c, f.ID)
	if err != nil {
		return fail(err)
	}
	header := http.Header{}
	p := workloadPath(f.ID)
	var keys []string
	switch {
	case cur == nil:
		if opts.diff {
			line("create")
			return exitChanges
		}
		header.Set("If-None-Match", "*")
	case cur.ManagedBy != opts.manager && !opts.force:
		line("refused: managed by %s (-force takes it over)", dash(cur.ManagedBy))
		return exitRefused
	default:
		keys = changedKeys(cur.Spec, f.Spec)
		if cur.ManagedBy != opts.manager {
			keys = append(keys, "managed_by")
			p += "?force=true"
		}
		if len(keys) == 0 {
			if !opts.diff {
				line("unchanged")
			}
			return 0
		}
		if opts.diff {
			line("update (%s)", strings.Join(keys, ", "))
			return exitChanges
		}
		header.Set("If-Match", strconv.Quote(strconv.Itoa(cur.Generation)))
	}
	body, err := json.Marshal(map[string]any{"spec": f.Spec, "managed_by": opts.manager})
	if err != nil {
		return fail(err)
	}
	if _, err := c.DoHeader("PUT", p, body, header); err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && slices.Contains([]int{409, 412, 422}, apiErr.Status) {
			line("refused: %v", err)
			return exitRefused
		}
		return fail(err)
	}
	if cur == nil {
		line("created")
	} else {
		line("updated (%s)", strings.Join(keys, ", "))
	}
	return 0
}

// changedKeys lists the top-level keys whose values differ, compared as JSON values.
func changedKeys(have, want map[string]any) []string {
	var keys []string
	for k, v := range want {
		if !reflect.DeepEqual(have[k], v) {
			keys = append(keys, k)
		}
	}
	for k := range have {
		if _, ok := want[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}
