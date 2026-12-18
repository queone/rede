// Package agent runs one read-only agent call for rede's analysis, and keeps what rede knows about agent
// homes and session variables.
//
// A call gets the facts rede gathered and no tools, so it reads nothing else and acts on nothing.
package agent

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// sessionVars are the variables that carry a calling agent session's identity or messaging. rede starts no
// agent with them, so a call never runs as the caller's child session.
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
	// rede's own session that reads notes.
	"REDE_SESSION": true,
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

// CleanEnv returns env without the caller's session identity and messaging variables. Config and sign-in
// variables, such as CLAUDE_CONFIG_DIR, stay.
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
