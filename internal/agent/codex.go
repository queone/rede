package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type codexAgent struct{}

// codexStartTimeout bounds each start-up call to codex app-server.
var codexStartTimeout = 90 * time.Second

// CodexArgs returns the arguments rede passes to codex for a new session.
func CodexArgs(userHome string) []string {
	args := []string{"app-server", "--enable", "request_permissions_tool", "-c", `project_root_markers=[".git"]`}
	return append(args, CodexOverrides(userHome)...)
}

// codexApprovalPolicy asks for every approval kind, the permissions request included.
var codexApprovalPolicy = map[string]any{"granular": map[string]any{
	"sandbox_approval": true, "rules": true, "mcp_elicitations": true,
	"request_permissions": true, "skill_approval": true,
}}

// Start launches codex app-server in spec.Repo with its own Codex home and rede's grant.
func (codexAgent) Start(spec Spec) (Session, error) {
	userHome := CodexHome(spec.Env)
	home := SessionCodexHome(spec.Dir)
	if err := MakeCodexHome(home, userHome); err != nil {
		return nil, err
	}
	grant, err := os.ReadFile(spec.GrantFile)
	if err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(spec.Dir, "agent.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	tail := &tailBuffer{}
	p, err := startProc("codex", CodexArgs(userHome), spec.Repo, setEnv(spec.Env, "CODEX_HOME", home),
		io.MultiWriter(log, tail))
	if err != nil {
		log.Close()
		return nil, fmt.Errorf("cannot start codex: %w; install Codex and put codex on PATH", err)
	}
	s := &codexSession{p: p, log: log, home: home, userHome: userHome, events: make(chan Event, 64),
		calls: map[int]chan rpcReply{}, turnCalls: map[int]bool{}, waiting: map[string]codexPrompt{},
		files: map[string]json.RawMessage{}}
	go s.read()
	fail := func(step string, err error) (Session, error) {
		s.Stop()
		msg := strings.TrimSpace(tail.String())
		if msg != "" {
			msg = "; codex said: " + msg
		}
		return nil, fmt.Errorf("codex refused %s: %v%s", step, err, msg)
	}
	if _, err := s.call("initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "rede", "version": "1"},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		return fail("the experimental API that rede needs for permission prompts", err)
	}
	if err := s.write(map[string]any{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		return fail("the initialized notice", err)
	}
	res, err := s.call("thread/start", map[string]any{
		"cwd": spec.Repo, "developerInstructions": string(grant),
		"approvalPolicy": codexApprovalPolicy, "sandbox": "read-only",
	})
	if err != nil {
		return fail("rede's thread settings (granular approvals, read-only sandbox)", err)
	}
	var started struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if json.Unmarshal(res, &started) != nil || started.Thread.ID == "" {
		return fail("to start a thread", errors.New("no thread ID in its answer"))
	}
	s.id = started.Thread.ID
	return s, nil
}

type rpcReply struct {
	result json.RawMessage
	err    error
}

type codexPrompt struct {
	rpcID  json.RawMessage
	method string
	params json.RawMessage
}

type codexSession struct {
	id       string
	p        *proc
	log      *os.File
	home     string
	userHome string
	events   chan Event

	mu        sync.Mutex
	nextRPC   int
	calls     map[int]chan rpcReply // start-up calls waiting for an answer
	turnCalls map[int]bool          // turn/start calls; the reader reports their errors
	next      int
	waiting   map[string]codexPrompt
	files     map[string]json.RawMessage // fileChange item ID -> its changes
	last      string
}

func (s *codexSession) ID() string           { return s.id }
func (s *codexSession) Events() <-chan Event { return s.events }
func (s *codexSession) Stop() error          { s.p.stop(); return nil }

func (s *codexSession) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.p.write(b)
}

// call sends a start-up request and waits for its answer, the process exit, or the start-up timeout.
func (s *codexSession) call(method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	s.nextRPC++
	id := s.nextRPC
	ch := make(chan rpcReply, 1)
	s.calls[id] = ch
	s.mu.Unlock()
	if err := s.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		return r.result, r.err
	case <-s.p.exited:
		return nil, errors.New("codex exited")
	case <-time.After(codexStartTimeout):
		return nil, errors.New("no answer to " + method)
	}
}

func (s *codexSession) Send(text string) error {
	s.mu.Lock()
	s.nextRPC++
	id := s.nextRPC
	s.turnCalls[id] = true
	s.mu.Unlock()
	return s.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": "turn/start", "params": map[string]any{
		"threadId": s.id, "input": []any{map[string]any{"type": "text", "text": text}}}})
}

func (s *codexSession) Answer(id string, allow bool, reason string) error {
	s.mu.Lock()
	p, ok := s.waiting[id]
	delete(s.waiting, id)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("no waiting prompt %s", id)
	}
	// A Codex answer carries no reason; the host keeps the reason in the session record.
	var result any
	switch p.method {
	case "item/permissions/requestApproval":
		if allow {
			var params struct {
				Permissions json.RawMessage `json:"permissions"`
			}
			json.Unmarshal(p.params, &params)
			result = map[string]any{"permissions": params.Permissions, "scope": "turn"}
		} else {
			result = map[string]any{"permissions": map[string]any{}}
		}
	default:
		d := "decline"
		if allow {
			d = "accept"
		}
		result = map[string]any{"decision": d}
	}
	return s.write(map[string]any{"jsonrpc": "2.0", "id": p.rpcID, "result": result})
}

// read turns codex's output into events. It alone sends on and closes the events channel.
func (s *codexSession) read() {
	defer func() {
		<-s.p.exited
		s.log.Close()
		s.events <- Event{Exited: true}
		close(s.events)
	}()
	sc := bufio.NewScanner(s.p.out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch {
		case m.Method == "" && len(m.ID) > 0:
			s.response(m.ID, m.Result, m.Error)
		case m.Method != "" && len(m.ID) > 0:
			s.serverRequest(m.ID, m.Method, m.Params)
		default:
			s.notification(m.Method, m.Params)
		}
	}
	s.p.out.Close()
}

func (s *codexSession) response(rawID, result json.RawMessage, rpcErr *struct {
	Message string `json:"message"`
}) {
	n, err := strconv.Atoi(string(rawID))
	if err != nil {
		return
	}
	s.mu.Lock()
	ch := s.calls[n]
	delete(s.calls, n)
	turn := s.turnCalls[n]
	delete(s.turnCalls, n)
	s.mu.Unlock()
	var e error
	if rpcErr != nil {
		e = errors.New(rpcErr.Message)
	}
	if ch != nil {
		ch <- rpcReply{result: result, err: e}
	}
	if turn && e != nil {
		s.events <- Event{Err: fmt.Errorf("codex refused the turn: %v", e)}
	}
}

func (s *codexSession) serverRequest(id json.RawMessage, method string, params json.RawMessage) {
	var tool, target string
	input := params
	switch method {
	case "item/commandExecution/requestApproval":
		var p struct {
			Command string `json:"command"`
		}
		json.Unmarshal(params, &p)
		tool, target = "command", p.Command
	case "item/fileChange/requestApproval":
		var p struct {
			ItemID string `json:"itemId"`
		}
		json.Unmarshal(params, &p)
		s.mu.Lock()
		changes := s.files[p.ItemID]
		s.mu.Unlock()
		var list []struct {
			Path string `json:"path"`
		}
		json.Unmarshal(changes, &list)
		var paths []string
		for _, c := range list {
			paths = append(paths, c.Path)
		}
		tool, target = "file", strings.Join(paths, " ")
		if len(changes) == 0 {
			changes = json.RawMessage("null")
		}
		if raw, err := json.Marshal(map[string]any{"request": params, "changes": changes}); err == nil {
			input = raw
		}
	case "item/permissions/requestApproval":
		tool, target = "permissions", permissionsTarget(params)
	default:
		s.write(map[string]any{"jsonrpc": "2.0", "id": id,
			"error": map[string]any{"code": -32601, "message": "rede does not handle " + method}})
		return
	}
	s.mu.Lock()
	s.next++
	pid := strconv.Itoa(s.next)
	s.waiting[pid] = codexPrompt{rpcID: id, method: method, params: params}
	s.mu.Unlock()
	s.events <- Event{Prompt: &Prompt{ID: pid, Tool: tool, Target: target, Input: input}}
}

// permissionsTarget sums up what a permissions request asks for.
func permissionsTarget(params json.RawMessage) string {
	var p struct {
		Permissions struct {
			FileSystem *struct {
				Read  []string `json:"read"`
				Write []string `json:"write"`
			} `json:"fileSystem"`
			Network *struct {
				Enabled *bool `json:"enabled"`
			} `json:"network"`
		} `json:"permissions"`
	}
	json.Unmarshal(params, &p)
	var parts []string
	if fs := p.Permissions.FileSystem; fs != nil {
		for _, w := range fs.Write {
			parts = append(parts, "write "+w)
		}
		for _, r := range fs.Read {
			parts = append(parts, "read "+r)
		}
	}
	if n := p.Permissions.Network; n != nil && n.Enabled != nil && *n.Enabled {
		parts = append(parts, "network")
	}
	return strings.Join(parts, ", ")
}

func (s *codexSession) notification(method string, params json.RawMessage) {
	switch method {
	case "item/started", "item/completed":
		var p struct {
			Item struct {
				ID      string          `json:"id"`
				Type    string          `json:"type"`
				Text    string          `json:"text"`
				Changes json.RawMessage `json:"changes"`
			} `json:"item"`
		}
		json.Unmarshal(params, &p)
		s.mu.Lock()
		switch p.Item.Type {
		case "fileChange":
			if method == "item/started" {
				s.files[p.Item.ID] = p.Item.Changes
			} else {
				delete(s.files, p.Item.ID)
			}
		case "agentMessage":
			if method == "item/completed" && p.Item.Text != "" {
				s.last = p.Item.Text
			}
		}
		s.mu.Unlock()
	case "turn/completed":
		var p struct {
			Turn struct {
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"turn"`
		}
		json.Unmarshal(params, &p)
		s.mu.Lock()
		text := s.last
		s.last = ""
		s.mu.Unlock()
		if err := CheckCodexLink(s.home, s.userHome); err != nil {
			s.events <- Event{Err: err}
			return
		}
		if p.Turn.Error != nil {
			s.events <- Event{Err: fmt.Errorf("codex ended the turn with an error: %s", p.Turn.Error.Message)}
			return
		}
		s.events <- Event{Reply: &text}
	}
}

// tailBuffer keeps the last 2 KiB written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2048 {
		t.buf = t.buf[len(t.buf)-2048:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
