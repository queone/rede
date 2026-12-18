package agent

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/queone/rede/internal/instructions"
)

type claudeAgent struct{}

// ClaudeArgs returns the arguments rede passes to claude for a new session.
func ClaudeArgs(sessionID, name, grantFile, instructionText string) []string {
	return []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--permission-prompts", "host",
		"--permission-prompt-tool", "stdio",
		"--setting-sources", "",
		"--strict-mcp-config",
		"--session-id", sessionID,
		"--name", name,
		"--append-system-prompt-file", grantFile,
		"--append-system-prompt", instructionText,
	}
}

// Start launches claude in spec.Repo with rede's grant and instructions.
func (claudeAgent) Start(spec Spec) (Session, error) {
	text, _, err := instructions.Build(spec.Repo, ClaudeHome(spec.Env))
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(spec.Dir, "instructions.md"), []byte(text), 0o600); err != nil {
		return nil, fmt.Errorf("cannot write the instructions file: %w", err)
	}
	log, err := os.OpenFile(filepath.Join(spec.Dir, "agent.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	id := newUUID()
	p, err := startProc("claude", ClaudeArgs(id, spec.Name, spec.GrantFile, text), spec.Repo, spec.Env, log)
	if err != nil {
		log.Close()
		return nil, fmt.Errorf("cannot start claude: %w; install Claude Code and put claude on PATH", err)
	}
	s := &claudeSession{id: id, p: p, log: log, events: make(chan Event, 64), waiting: map[string]claudePrompt{}}
	go s.read()
	return s, nil
}

type claudePrompt struct {
	requestID string
	input     json.RawMessage
}

type claudeSession struct {
	id     string
	p      *proc
	log    *os.File
	events chan Event

	mu      sync.Mutex
	next    int
	waiting map[string]claudePrompt
}

func (s *claudeSession) ID() string           { return s.id }
func (s *claudeSession) Events() <-chan Event { return s.events }
func (s *claudeSession) Stop() error          { s.p.stop(); return nil }

func (s *claudeSession) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.p.write(b)
}

func (s *claudeSession) Send(text string) error {
	return s.write(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
}

func (s *claudeSession) Answer(id string, allow bool, reason string) error {
	s.mu.Lock()
	p, ok := s.waiting[id]
	delete(s.waiting, id)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("no waiting prompt %s", id)
	}
	var resp map[string]any
	if allow {
		resp = map[string]any{"behavior": "allow", "updatedInput": p.input}
	} else {
		if reason == "" {
			reason = "The supervisor denied this request."
		}
		resp = map[string]any{"behavior": "deny", "message": reason}
	}
	return s.write(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": p.requestID, "response": resp}})
}

// read turns claude's output into events. It alone sends on and closes the events channel.
func (s *claudeSession) read() {
	defer func() {
		<-s.p.exited
		s.log.Close()
		s.events <- Event{Exited: true}
		close(s.events)
	}()
	var last string
	sc := bufio.NewScanner(s.p.out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m struct {
			Type      string          `json:"type"`
			RequestID string          `json:"request_id"`
			Request   json.RawMessage `json:"request"`
			Message   struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
			Result  *string `json:"result"`
			IsError bool    `json:"is_error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch m.Type {
		case "control_request":
			s.controlRequest(m.RequestID, m.Request)
		case "assistant":
			for _, c := range m.Message.Content {
				if c.Type == "text" && c.Text != "" {
					last = c.Text
				}
			}
		case "result":
			text := last
			if m.Result != nil {
				text = *m.Result
			}
			last = ""
			if m.IsError {
				s.events <- Event{Err: fmt.Errorf("claude ended the turn with an error: %s", text)}
				continue
			}
			s.events <- Event{Reply: &text}
		}
	}
	s.p.out.Close()
}

func (s *claudeSession) controlRequest(requestID string, raw json.RawMessage) {
	var req struct {
		Subtype  string          `json:"subtype"`
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
	}
	json.Unmarshal(raw, &req)
	if req.Subtype != "can_use_tool" {
		s.write(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": requestID,
			"error": "rede does not handle control request " + req.Subtype}})
		return
	}
	s.mu.Lock()
	s.next++
	id := strconv.Itoa(s.next)
	s.waiting[id] = claudePrompt{requestID: requestID, input: req.Input}
	s.mu.Unlock()
	s.events <- Event{Prompt: &Prompt{ID: id, Tool: req.ToolName, Target: claudeTarget(req.Input), Input: req.Input}}
}

// claudeTarget returns the path, command or address that a tool input acts on.
func claudeTarget(input json.RawMessage) string {
	var m map[string]any
	json.Unmarshal(input, &m)
	for _, k := range []string{"file_path", "notebook_path", "path", "command", "url", "pattern"} {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
