// Package cli parses the command line of svmmctl and prints the answers.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/virtmm/svmmctl/internal/client"
)

const usage = `usage: svmmctl [-o table|json] COMMAND

commands:
  whoami                      who the token is, its role and clusters
  clusters                    the clusters you can see
  hosts                       the hosts you can see
  vms [-q TEXT] [-cluster ID] [-host UUID] [-state STATE]
                              the VMs you can see; -q matches name, UUID, IP or MAC
  vm show VM                  one VM in JSON
  vm ACTION [-wait DUR] VM    ACTION is start, stop, force_stop, reboot, pause or resume;
                              -wait waits up to DUR (e.g. 2m) for the result
  command [-wait DUR] ID      a command's status; -wait waits while it is pending
  api METHOD PATH [-d -]      any API call; -d - reads a JSON body from stdin

VM is the VM's name (it must match one VM exactly) or AGENT_ID/UUID.
Flags go before the positional arguments.

environment:
  SVMM_SERVER      https://host:port of the SVMM server
  SVMM_TOKEN       API token (or SVMM_TOKEN_FILE, a file that holds it)
  SVMM_CA          PEM file of the CA that signed the server certificate

exit status: 0 ok, 1 the request failed, 2 bad usage, 3 the configuration cannot work
`

// Exit statuses.
const (
	exitOK     = 0
	exitFailed = 1 // the server or the network failed, or the command ended badly
	exitUsage  = 2 // bad arguments
	exitConfig = 3 // SVMM_SERVER, the token or the CA cannot work
)

// Run is svmmctl: it returns the exit status (exitOK, exitFailed, exitUsage, exitConfig).
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("svmmctl", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	output := fs.String("o", "table", "output: table or json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *output != "table" && *output != "json" {
		fmt.Fprintf(stderr, "svmmctl: -o must be table or json, not %q\n", *output)
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fs.Usage()
		return 2
	}

	var run func(*client.Client) error
	switch rest[0] {
	case "whoami":
		if len(rest) != 1 {
			return usageError(stderr, "whoami takes no arguments")
		}
		run = func(c *client.Client) error { return whoami(c, stdout, *output) }
	case "clusters", "hosts":
		if len(rest) != 1 {
			return usageError(stderr, rest[0]+" takes no arguments")
		}
		list := map[string]func(*client.Client, io.Writer, string) error{"clusters": clusters, "hosts": hosts}[rest[0]]
		run = func(c *client.Client) error { return list(c, stdout, *output) }
	case "vms":
		var q, cluster, host, state string
		extra, err := subFlags("vms", rest[1:], func(fs *flag.FlagSet) {
			fs.StringVar(&q, "q", "", "")
			fs.StringVar(&cluster, "cluster", "", "")
			fs.StringVar(&host, "host", "", "")
			fs.StringVar(&state, "state", "", "")
		})
		if err == nil && len(extra) > 0 {
			err = errors.New("vms takes only flags")
		}
		if err != nil {
			return usageError(stderr, err.Error())
		}
		run = func(c *client.Client) error { return vms(c, stdout, *output, vmsPath(q, cluster, host, state)) }
	case "vm":
		if len(rest) < 2 {
			return usageError(stderr, "vm needs show or an action")
		}
		action := rest[1]
		var wait time.Duration
		args, err := subFlags("vm "+action, rest[2:], func(fs *flag.FlagSet) {
			if action != "show" {
				fs.DurationVar(&wait, "wait", 0, "")
			}
		})
		switch {
		case err != nil:
		case action != "show" && !slices.Contains(powerActions, action):
			err = fmt.Errorf("vm: unknown action %q, use show or one of %s", action, strings.Join(powerActions, ", "))
		case len(args) != 1:
			err = fmt.Errorf("vm %s %w", action, errNeedsVM)
		case wait < 0:
			err = errors.New("-wait must not be negative")
		}
		if err != nil {
			return usageError(stderr, err.Error())
		}
		if action == "show" {
			run = func(c *client.Client) error { return vmShow(c, stdout, args[0]) }
		} else {
			run = func(c *client.Client) error { return vmPower(c, stdout, *output, action, args[0], wait) }
		}
	case "command":
		var wait time.Duration
		args, err := subFlags("command", rest[1:], func(fs *flag.FlagSet) { fs.DurationVar(&wait, "wait", 0, "") })
		if err == nil && (len(args) != 1 || args[0] == "") {
			err = errors.New("command needs one command ID")
		}
		if err == nil && wait < 0 {
			err = errors.New("-wait must not be negative")
		}
		if err != nil {
			return usageError(stderr, err.Error())
		}
		run = func(c *client.Client) error { return commandShow(c, stdout, *output, args[0], wait) }
	case "api":
		method, p, body, err := apiArgs(rest[1:], stdin)
		if err != nil {
			return usageError(stderr, err.Error())
		}
		run = func(c *client.Client) error {
			out, err := c.Do(method, p, body)
			// The body is printed on errors too: it is the server's explanation.
			if werr := emit(stdout, out); err == nil {
				err = werr
			}
			return err
		}
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		return usageError(stderr, fmt.Sprintf("unknown command %q", rest[0]))
	}

	c, err := client.New(client.Config{
		Server: getenv("SVMM_SERVER"), Token: getenv("SVMM_TOKEN"),
		TokenFile: getenv("SVMM_TOKEN_FILE"), CAFile: getenv("SVMM_CA"),
	})
	if err != nil {
		fmt.Fprintln(stderr, "svmmctl:", err)
		return exitConfig
	}
	if err := run(c); err != nil {
		fmt.Fprintln(stderr, "svmmctl:", err)
		return exitFailed
	}
	return exitOK
}

func usageError(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "svmmctl: %s\n\n%s", msg, usage)
	return 2
}

func apiArgs(args []string, stdin io.Reader) (method, p string, body []byte, err error) {
	if len(args) != 2 && !(len(args) == 4 && args[2] == "-d" && args[3] == "-") {
		return "", "", nil, errors.New("api needs METHOD PATH, and -d - to send a JSON body from stdin")
	}
	method = strings.ToUpper(args[0])
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return "", "", nil, fmt.Errorf("method %q is not GET, POST, PUT, PATCH or DELETE", args[0])
	}
	p = args[1]
	if err := client.CheckPath(p); err != nil {
		return "", "", nil, err
	}
	if len(args) == 4 {
		if body, err = io.ReadAll(stdin); err != nil {
			return "", "", nil, err
		}
		if !json.Valid(body) {
			return "", "", nil, errors.New("the body on stdin is not valid JSON")
		}
	}
	return method, p, body, nil
}

func whoami(c *client.Client, stdout io.Writer, output string) error {
	out, err := c.Do("GET", "/me", nil)
	if err != nil {
		return err
	}
	if output == "json" {
		_, err = stdout.Write(out)
		return err
	}
	var me struct {
		User struct {
			Username string          `json:"username"`
			Role     string          `json:"role"`
			Clusters json.RawMessage `json:"clusters"`
			Via      string          `json:"via"`
			TokenID  string          `json:"token_id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(out, &me); err != nil {
		return fmt.Errorf("unexpected answer from /me: %w", err)
	}
	clusters := strings.Trim(string(me.User.Clusters), `"`)
	var list []string
	if json.Unmarshal(me.User.Clusters, &list) == nil {
		clusters = strings.Join(list, ",")
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "USER\tROLE\tCLUSTERS\tVIA\tTOKEN")
	fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", me.User.Username, me.User.Role, clusters, me.User.Via, me.User.TokenID)
	return tw.Flush()
}
