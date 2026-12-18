// Package agent runs one implementer agent process and turns its protocol into rede events.
//
// The host depends only on the Agent and Session interfaces, so a transport can change later. Each
// adapter launches its agent with no user, project or local setting, and no user rule, that could approve
// an action or run a hook: a session takes instructions from files, and approvals only from rede.
package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Prompt is one permission prompt that waits for the supervisor.
type Prompt struct {
	ID     string          `json:"id"`
	Tool   string          `json:"tool"`
	Target string          `json:"target"`
	Input  json.RawMessage `json:"input"`
}

// Event is one thing a session reports: a prompt, the end of a turn, a turn error, or the process exit.
type Event struct {
	Prompt *Prompt
	Reply  *string
	Err    error
	Exited bool
}

// Spec says where and how to start an implementer.
type Spec struct {
	Name      string   // session name
	Repo      string   // absolute path of the repository root
	Dir       string   // the session's folder in the state folder
	GrantFile string   // the grant file in Dir
	Env       []string // the process variables, already cleaned
}

// Session is one running implementer.
type Session interface {
	// ID returns the agent's own session ID.
	ID() string
	// Send starts a turn with text.
	Send(text string) error
	// Answer answers the waiting prompt id.
	Answer(id string, allow bool, reason string) error
	// Events returns the channel of the session's events; it closes after the process exits.
	Events() <-chan Event
	// Stop ends the agent process.
	Stop() error
}

// Agent starts sessions of one agent.
type Agent interface {
	Start(spec Spec) (Session, error)
}

// New returns the adapter for name: claude or codex.
func New(name string) (Agent, error) {
	switch name {
	case "claude":
		return claudeAgent{}, nil
	case "codex":
		return codexAgent{}, nil
	}
	return nil, fmt.Errorf("unknown agent %q; use claude or codex", name)
}

// sessionVars are the variables that carry a supervisor session's identity or messaging. The host starts
// no agent with them, so an implementer never runs as its supervisor's child session.
var sessionVars = map[string]bool{
	// Claude Code session.
	"CLAUDECODE":                                true,
	"CLAUDE_PID":                                true,
	"CLAUDE_EFFORT":                             true,
	"CLAUDE_CODE_SESSION_ID":                    true,
	"CLAUDE_CODE_CHILD_SESSION":                 true,
	"CLAUDE_CODE_CHILD_NOTES_DIR":               true,
	"CLAUDE_CODE_MESSAGING_SOCKET":              true,
	"CLAUDE_CODE_MESSAGING_TOKEN":               true,
	"CLAUDE_CODE_BRIDGE_SESSION_ID":             true,
	"CLAUDE_CODE_SESSION_ATTENDED":              true,
	"CLAUDE_CODE_ENTRYPOINT":                    true,
	"CLAUDE_CODE_EXECPATH":                      true,
	"CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS": true,
	// Codex session.
	"CODEX_CI":                                true,
	"CODEX_PERMISSION_PROFILE":                true,
	"CODEX_SANDBOX":                           true,
	"CODEX_SANDBOX_NETWORK_DISABLED":          true,
	"CODEX_SESSION_ID":                        true,
	"CODEX_THREAD_ID":                         true,
	"CODEX_TOOL_CALL_ID":                      true,
	"CODEX_VERSION":                           true,
	"CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS": true,
}

// SessionVars returns the names of the variables CleanEnv drops, sorted.
func SessionVars() []string {
	out := make([]string, 0, len(sessionVars))
	for k := range sessionVars {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CleanEnv returns env without the supervisor's session identity and messaging variables. Config and
// sign-in variables, such as CLAUDE_CONFIG_DIR, stay.
func CleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !sessionVars[k] {
			out = append(out, kv)
		}
	}
	return out
}

// setEnv returns env with key set to value.
func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k != key {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+value)
}

// getEnv returns key's value in env.
func getEnv(env []string, key string) string {
	for _, e := range slices.Backward(env) {
		if k, v, ok := strings.Cut(e, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// ClaudeHome returns the Claude agent home: $CLAUDE_CONFIG_DIR, else ~/.claude.
func ClaudeHome(env []string) string {
	if d := getEnv(env, "CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(userHome(env), ".claude")
}

// CodexHome returns the user's Codex agent home: $CODEX_HOME, else ~/.codex.
func CodexHome(env []string) string {
	if d := getEnv(env, "CODEX_HOME"); d != "" {
		return d
	}
	return filepath.Join(userHome(env), ".codex")
}

func userHome(env []string) string {
	if h := getEnv(env, "HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}
