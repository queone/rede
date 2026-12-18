// Package fakeagent holds a fake claude and a fake codex for tests. A test binary runs one when it is
// started under that name. They replay the message shapes that rede's live probe recorded (see arch.md).
//
// Each turn's text picks what the fake does:
//
//	prompt TOOL TARGET       claude: ask to use TOOL on TARGET, then reply with the answer
//	prompt command CMD       codex: ask to run CMD
//	prompt file P [P2]       codex: ask to change P (and P2, both outstanding at once)
//	prompt permissions P     codex: ask for write access to P
//	prompt other             codex: send a request rede does not handle
//	control                  claude: send a control request rede does not handle
//	replace-auth             codex: replace the CODEX_HOME auth.json link with a file
//	slow DURATION            sleep, then reply
//	anything else            reply "echo: TEXT"
//
// With REDE_FAKE_LOG set, each fake appends JSON lines to $REDE_FAKE_LOG/AGENT.jsonl: its launch (args,
// env, folder) and what it received.
package fakeagent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Run runs the fake named name (claude or codex) on stdin and stdout and returns its exit code.
func Run(name string) int {
	cwd, _ := os.Getwd()
	logEvent(name, map[string]any{"event": "launch", "args": os.Args[1:], "env": os.Environ(), "cwd": cwd})
	out := &writer{w: os.Stdout}
	switch name {
	case "claude":
		return runClaude(os.Stdin, out)
	case "codex":
		return runCodex(os.Stdin, out)
	}
	return 2
}

type writer struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *writer) send(v any) {
	b, _ := json.Marshal(v)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.w.Write(append(b, '\n'))
}

func logEvent(name string, v map[string]any) {
	dir := os.Getenv("REDE_FAKE_LOG")
	if dir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	v["pid"] = os.Getpid()
	b, _ := json.Marshal(v)
	f.Write(append(b, '\n'))
}

func runClaude(in io.Reader, out *writer) int {
	answers := map[string]chan map[string]any{}
	var mu sync.Mutex
	next := 0
	ask := func(req map[string]any) map[string]any {
		mu.Lock()
		next++
		id := fmt.Sprintf("req-%d", next)
		ch := make(chan map[string]any, 1)
		answers[id] = ch
		mu.Unlock()
		out.send(map[string]any{"type": "control_request", "request_id": id, "request": req})
		return <-ch
	}
	result := func(text string) {
		out.send(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant",
			"content": []any{map[string]any{"type": "text", "text": text}}}})
		out.send(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": text})
	}
	turn := func(text string) {
		f := strings.Fields(text)
		switch {
		case len(f) >= 3 && f[0] == "prompt":
			key := "file_path"
			if f[1] == "Bash" {
				key = "command"
			}
			target := strings.Join(f[2:], " ")
			resp := ask(map[string]any{"subtype": "can_use_tool", "tool_name": f[1],
				"input": map[string]any{key: target}, "tool_use_id": "toolu_fake"})
			logEvent("claude", map[string]any{"event": "answer", "response": resp})
			r, _ := resp["response"].(map[string]any)
			if r["behavior"] == "allow" {
				result("allowed " + f[1] + " " + target)
			} else {
				result(fmt.Sprintf("denied: %v", r["message"]))
			}
		case text == "control":
			resp := ask(map[string]any{"subtype": "hook_callback", "callback_id": "x"})
			result(fmt.Sprintf("control %v: %v", resp["subtype"], resp["error"]))
		case len(f) == 2 && f[0] == "slow":
			d, _ := time.ParseDuration(f[1])
			time.Sleep(d)
			result("slow done")
		default:
			result("echo: " + text)
		}
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch m["type"] {
		case "user":
			msg, _ := m["message"].(map[string]any)
			text, _ := msg["content"].(string)
			logEvent("claude", map[string]any{"event": "user", "text": text})
			go turn(text)
		case "control_response":
			resp, _ := m["response"].(map[string]any)
			id, _ := resp["request_id"].(string)
			mu.Lock()
			ch := answers[id]
			delete(answers, id)
			mu.Unlock()
			if ch != nil {
				ch <- resp
			}
		}
	}
	return 0
}

func runCodex(in io.Reader, out *writer) int {
	refuse := os.Getenv("REDE_FAKE_REFUSE")
	var mu sync.Mutex
	answers := map[string]chan map[string]any{}
	next := 0
	request := func(method string, params map[string]any) chan map[string]any {
		mu.Lock()
		next++
		id := fmt.Sprintf("%d", next)
		ch := make(chan map[string]any, 1)
		answers[id] = ch
		mu.Unlock()
		out.send(map[string]any{"jsonrpc": "2.0", "id": next, "method": method, "params": params})
		return ch
	}
	notify := func(method string, params map[string]any) {
		out.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	}
	finish := func(text string) {
		notify("item/completed", map[string]any{"item": map[string]any{"type": "agentMessage", "id": "msg",
			"text": text}})
		notify("turn/completed", map[string]any{"threadId": "thread-fake",
			"turn": map[string]any{"id": "turn", "status": "completed", "error": nil}})
	}
	decision := func(resp map[string]any) string {
		if e, ok := resp["error"].(map[string]any); ok {
			return fmt.Sprintf("error %v", e["message"])
		}
		r, _ := resp["result"].(map[string]any)
		if d, ok := r["decision"]; ok {
			return fmt.Sprint(d)
		}
		b, _ := json.Marshal(r)
		return string(b)
	}
	turn := func(text string) {
		f := strings.Fields(text)
		switch {
		case len(f) >= 3 && f[0] == "prompt" && f[1] == "command":
			cmd := strings.Join(f[2:], " ")
			resp := <-request("item/commandExecution/requestApproval", map[string]any{"itemId": "cmd-1",
				"threadId": "thread-fake", "turnId": "turn", "startedAtMs": 1, "command": cmd})
			logEvent("codex", map[string]any{"event": "answer", "response": resp})
			finish("command " + decision(resp))
		case len(f) >= 3 && f[0] == "prompt" && f[1] == "file":
			// Start every change first, then ask in reverse order, so only a match by item ID names the
			// right file.
			paths := f[2:]
			for i, p := range paths {
				notify("item/started", map[string]any{"item": map[string]any{"id": fmt.Sprintf("fc-%d", i+1),
					"type": "fileChange", "changes": []any{map[string]any{"path": p,
						"kind": map[string]any{"type": "add"}, "diff": "+" + p + "\n"}}}})
			}
			chans := make([]chan map[string]any, len(paths))
			for i := len(paths) - 1; i >= 0; i-- {
				chans[i] = request("item/fileChange/requestApproval", map[string]any{
					"itemId": fmt.Sprintf("fc-%d", i+1), "threadId": "thread-fake", "turnId": "turn",
					"startedAtMs": 1})
			}
			var parts []string
			for i, ch := range chans {
				resp := <-ch
				logEvent("codex", map[string]any{"event": "answer", "response": resp})
				parts = append(parts, "file "+f[2+i]+" "+decision(resp))
			}
			finish(strings.Join(parts, "; "))
		case len(f) == 3 && f[0] == "prompt" && f[1] == "permissions":
			resp := <-request("item/permissions/requestApproval", map[string]any{"itemId": "perm-1",
				"threadId": "thread-fake", "turnId": "turn", "startedAtMs": 1, "cwd": f[2],
				"permissions": map[string]any{"fileSystem": map[string]any{"write": []string{f[2]}}}})
			logEvent("codex", map[string]any{"event": "answer", "response": resp})
			finish("permissions " + decision(resp))
		case text == "prompt other":
			resp := <-request("item/tool/requestUserInput", map[string]any{"itemId": "x"})
			finish("other " + decision(resp))
		case text == "replace-auth":
			link := filepath.Join(os.Getenv("CODEX_HOME"), "auth.json")
			data, _ := os.ReadFile(link)
			os.Remove(link)
			os.WriteFile(link, data, 0o600)
			finish("replaced")
		case len(f) == 2 && f[0] == "slow":
			d, _ := time.ParseDuration(f[1])
			time.Sleep(d)
			finish("slow done")
		default:
			finish("echo: " + text)
		}
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		method, _ := m["method"].(string)
		id, hasID := m["id"]
		if method == "" && hasID {
			key := fmt.Sprint(id)
			mu.Lock()
			ch := answers[key]
			delete(answers, key)
			mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		params, _ := m["params"].(map[string]any)
		reply := func(result any) { out.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}) }
		refuseWith := func(msg string) {
			out.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600,
				"message": msg}})
		}
		switch method {
		case "initialize":
			logEvent("codex", map[string]any{"event": "initialize", "params": params})
			if refuse == "initialize" {
				refuseWith("experimentalApi is not supported")
				continue
			}
			reply(map[string]any{"userAgent": "fake"})
		case "thread/start":
			logEvent("codex", map[string]any{"event": "thread/start", "params": params})
			if refuse == "thread" {
				refuseWith("askForApproval.granular is not supported")
				continue
			}
			reply(map[string]any{"thread": map[string]any{"id": "thread-fake"}})
		case "turn/start":
			input, _ := params["input"].([]any)
			text := ""
			if len(input) > 0 {
				first, _ := input[0].(map[string]any)
				text, _ = first["text"].(string)
			}
			logEvent("codex", map[string]any{"event": "turn/start", "text": text})
			reply(map[string]any{"turn": map[string]any{"id": "turn"}})
			go turn(text)
		}
	}
	return 0
}
