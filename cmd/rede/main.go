// Command rede lets a supervisor agent start implementer agent sessions in a repository, send them tasks,
// read their replies, and answer their permission prompts.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/queone/rede/internal/host"
	"github.com/queone/rede/internal/state"
)

const programVersion = "0.1.0"

const (
	programName = "rede"
	description = "Start agent implementer sessions and pass their permission prompts to a supervisor"
	programURL  = "github.com/queone/rede"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// usageError is an error in how rede was called.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// flagSpec maps each accepted flag form to its long name; takesValue says whether it reads a value.
type flagSpec map[string]string

var commandFlags = map[string]flagSpec{
	"start":  {"-a": "agent", "--agent": "agent", "-n": "name", "--name": "name"},
	"send":   {"-f": "file", "--file": "file", "-t": "timeout", "--timeout": "timeout"},
	"wait":   {"-t": "timeout", "--timeout": "timeout"},
	"answer": {"-r": "reason", "--reason": "reason", "-t": "timeout", "--timeout": "timeout"},
	"list":   {},
	"stop":   {},
	"serve":  {},
}

// parse splits args into flag values and positional arguments. Flags may come anywhere.
func parse(cmd string, args []string) (map[string]string, []string, error) {
	spec := commandFlags[cmd]
	vals := map[string]string{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		key, val, hasVal := strings.Cut(a, "=")
		name, ok := spec[key]
		if !ok {
			return nil, nil, usageError{fmt.Sprintf("rede %s does not take %s; see: rede help", cmd, key)}
		}
		if !hasVal {
			if i+1 >= len(args) {
				return nil, nil, usageError{fmt.Sprintf("%s needs a value; see: rede help", key)}
			}
			i++
			val = args[i]
		}
		vals[name] = val
	}
	return vals, pos, nil
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeHelp(stdout)
		return 0
	}
	cmd := args[0]
	switch cmd {
	case "-h", "-?", "--help", "help":
		writeHelp(stdout)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "%s v%s\n", programName, programVersion)
		return 0
	}
	if _, ok := commandFlags[cmd]; !ok {
		fmt.Fprintf(stderr, "rede: unknown command %q; see: rede help\n", cmd)
		return 2
	}
	for _, a := range args[1:] {
		if a == "-h" || a == "-?" || a == "--help" {
			writeHelp(stdout)
			return 0
		}
	}
	vals, pos, err := parse(cmd, args[1:])
	if err == nil {
		err = dispatch(cmd, vals, pos, stdout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "rede: %v\n", err)
		if _, ok := errors.AsType[usageError](err); ok {
			return 2
		}
		return 1
	}
	return 0
}

func dispatch(cmd string, vals map[string]string, pos []string, stdout io.Writer) error {
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	timeout := time.Duration(0)
	if t, ok := vals["timeout"]; ok {
		timeout, err = time.ParseDuration(t)
		if err != nil || timeout <= 0 {
			return usageError{fmt.Sprintf("timeout %q is not a duration such as 90s or 10m", t)}
		}
	}
	ms := int64(timeout / time.Millisecond)
	switch cmd {
	case "serve":
		if len(pos) != 0 {
			return usageError{"rede serve takes no arguments"}
		}
		return host.Serve(dir)
	case "start":
		if len(pos) != 1 || vals["agent"] == "" || vals["name"] == "" {
			return usageError{"usage: rede start -a claude|codex -n NAME REPO"}
		}
		repo, err := filepath.Abs(pos[0])
		if err != nil {
			return err
		}
		if err := ensureHost(dir); err != nil {
			return err
		}
		// The agent runs with this caller's variables, such as its CLAUDE_CONFIG_DIR, not the host's.
		resp, err := call(dir, host.Request{Op: "start", Agent: vals["agent"], Name: vals["name"], Repo: repo,
			Env: os.Environ()})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "started %s session %s\n", resp.Name, resp.SessionID)
		return nil
	case "send":
		name, text := "", ""
		if f, ok := vals["file"]; ok {
			if len(pos) != 1 {
				return usageError{"usage: rede send -f FILE NAME"}
			}
			data, err := os.ReadFile(f)
			if err != nil {
				return fmt.Errorf("cannot read %s: %w", f, err)
			}
			name, text = pos[0], string(data)
		} else {
			if len(pos) < 2 {
				return usageError{"usage: rede send NAME TEXT"}
			}
			name, text = pos[0], strings.Join(pos[1:], " ")
		}
		if strings.TrimSpace(text) == "" {
			return usageError{"the turn's text is empty"}
		}
		return report(dir, host.Request{Op: "send", Name: name, Text: text, TimeoutMS: ms}, stdout)
	case "wait":
		if len(pos) != 1 {
			return usageError{"usage: rede wait NAME"}
		}
		return report(dir, host.Request{Op: "wait", Name: pos[0], TimeoutMS: ms}, stdout)
	case "answer":
		if len(pos) != 3 || (pos[2] != "allow" && pos[2] != "deny") {
			return usageError{"usage: rede answer NAME ID allow|deny [-r REASON]"}
		}
		return report(dir, host.Request{Op: "answer", Name: pos[0], ID: pos[1], Allow: pos[2] == "allow",
			Reason: vals["reason"], TimeoutMS: ms}, stdout)
	case "list":
		if len(pos) != 0 {
			return usageError{"rede list takes no arguments"}
		}
		resp, err := call(dir, host.Request{Op: "list"})
		if err != nil {
			return err
		}
		writeList(stdout, resp.Sessions)
		return nil
	case "stop":
		if len(pos) != 1 {
			return usageError{"usage: rede stop NAME"}
		}
		resp, err := call(dir, host.Request{Op: "stop", Name: pos[0]})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "stopped %s\n", resp.Name)
		return nil
	}
	return usageError{"unknown command " + cmd}
}

// report sends req and prints the reply or the waiting prompts.
func report(dir string, req host.Request, stdout io.Writer) error {
	resp, err := call(dir, req)
	if err != nil {
		return err
	}
	if len(resp.Prompts) > 0 {
		for _, p := range resp.Prompts {
			fmt.Fprintf(stdout, "prompt %s %s %s\n%s\n", p.ID, p.Tool, p.Target, compact(p.Input))
		}
		return nil
	}
	text := ""
	if resp.Reply != nil {
		text = *resp.Reply
	}
	fmt.Fprintf(stdout, "reply\n%s", text)
	if !strings.HasSuffix(text, "\n") {
		fmt.Fprintln(stdout)
	}
	return nil
}

func compact(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return string(raw)
	}
	return b.String()
}

func writeList(w io.Writer, recs []host.Record) {
	if len(recs) == 0 {
		fmt.Fprintln(w, "no sessions")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tAGENT\tSTATE\tREPO")
	for _, r := range recs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Name, r.Agent, r.State, r.Repo)
	}
	tw.Flush()
}

// call sends req to the host. With no host running, it answers from the saved records: every session is
// then stopped.
func call(dir string, req host.Request) (host.Response, error) {
	sock, err := state.Socket(dir)
	if err != nil {
		return host.Response{}, err
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		return offline(dir, req)
	}
	defer c.Close()
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return host.Response{}, fmt.Errorf("cannot reach the rede host: %w; rerun the command", err)
	}
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return host.Response{}, fmt.Errorf("the rede host closed the connection: %w; check it with: rede list", err)
	}
	var resp host.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return host.Response{}, err
	}
	if resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

// offline answers req from the saved records when no host runs.
func offline(dir string, req host.Request) (host.Response, error) {
	recs, _ := host.LoadRecords(dir)
	for i := range recs {
		recs[i].State = host.Stopped
	}
	if req.Op == "list" {
		return host.Response{Sessions: recs}, nil
	}
	for _, r := range recs {
		if r.Name == req.Name {
			if req.Op == "stop" {
				return host.Response{Name: r.Name}, nil
			}
			n := host.SuggestName(dir, r.Name, func(n string) bool {
				for _, r := range recs {
					if strings.EqualFold(r.Name, n) {
						return true
					}
				}
				return false
			})
			return host.Response{}, fmt.Errorf("session %s is stopped, since no rede host runs; start a new one "+
				"and run: rede start -a %s -n %s %s", r.Name, r.Agent, n, r.Repo)
		}
	}
	return host.Response{}, fmt.Errorf("no session named %s; see the sessions with: rede list", req.Name)
}

// ensureHost starts the host in the background unless one answers on the socket.
func ensureHost(dir string) error {
	if err := state.Ensure(dir); err != nil {
		return err
	}
	sock, err := state.Socket(dir)
	if err != nil {
		return err
	}
	if c, err := net.Dial("unix", sock); err == nil {
		c.Close()
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logPath := filepath.Join(dir, "host.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(exe, "serve")
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot start the rede host: %w", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	for range 100 {
		if c, err := net.Dial("unix", sock); err == nil {
			c.Close()
			return nil
		}
		select {
		case <-exited:
			// Another start may have won the race and bound the socket.
			if c, err := net.Dial("unix", sock); err == nil {
				c.Close()
				return nil
			}
			return fmt.Errorf("the rede host stopped at start; see %s, fix the cause, then rerun", logPath)
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("the rede host did not answer within 10s; see %s, then rerun", logPath)
}
