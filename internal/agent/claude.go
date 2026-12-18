package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ClaudeArgs returns the arguments of one read-only Claude call: no tools, no user, project or plugin
// customization, no MCP server, no saved transcript, and an answer in schema.
func ClaudeArgs(model string, budget float64, schema, systemPrompt string) []string {
	return []string{
		"-p",
		"--output-format", "json",
		"--tools", "",
		"--safe-mode",
		"--permission-mode", "plan",
		"--setting-sources", "",
		"--strict-mcp-config",
		"--no-session-persistence",
		"--disable-slash-commands",
		"--model", model,
		"--max-budget-usd", strconv.FormatFloat(budget, 'f', -1, 64),
		"--json-schema", schema,
		"--system-prompt", systemPrompt,
	}
}

// ClaudeCall is one read-only Claude call with the facts on its standard input.
type ClaudeCall struct {
	Model        string
	Budget       float64 // the most it may spend, in US dollars
	Schema       string
	SystemPrompt string
	Timeout      time.Duration
	Env          []string // the caller's variables; the session variables are dropped
	Input        []byte
	Lock         *os.File // held by the call too, so a call that outlives rede keeps others out
	Dir          string   // the folder that holds the call's own new empty folder, removed after
	// Started is called with claude's process group and path once the group exists and before claude runs.
	// An error stops it before it runs.
	Started func(pgid int, path string) error
}

// Answer is what a call returned.
type Answer struct {
	Output    json.RawMessage // the structured answer
	Cost      float64         // in US dollars, when CostKnown
	CostKnown bool
	SessionID string
	Model     string
}

// claudeResult is the part of claude's JSON result that rede reads.
type claudeResult struct {
	Subtype          string                     `json:"subtype"`
	IsError          bool                       `json:"is_error"`
	Result           string                     `json:"result"`
	SessionID        string                     `json:"session_id"`
	TotalCostUSD     *float64                   `json:"total_cost_usd"`
	StructuredOutput json.RawMessage            `json:"structured_output"`
	ModelUsage       map[string]json.RawMessage `json:"modelUsage"`
}

// Run makes the call in a new empty folder and returns its answer. An answer with a known cost comes back
// with an error too, when claude spent before it failed.
func (c ClaudeCall) Run() (Answer, error) {
	dir, err := os.MkdirTemp(c.Dir, "call-")
	if err != nil {
		return Answer{}, fmt.Errorf("cannot create the call's empty folder: %w", err)
	}
	defer os.RemoveAll(dir)
	var extra []*os.File
	if c.Lock != nil {
		extra = []*os.File{c.Lock}
	}
	out, stderr, runErr := runProc(runSpec{
		name: "claude", args: ClaudeArgs(c.Model, c.Budget, c.Schema, c.SystemPrompt), dir: dir,
		env: CleanEnv(c.Env), stdin: c.Input, timeout: c.Timeout, extra: extra, started: c.Started,
	})
	var res claudeResult
	var a Answer
	parseErr := json.Unmarshal(out, &res)
	if parseErr == nil {
		a.SessionID = res.SessionID
		if res.TotalCostUSD != nil {
			a.Cost, a.CostKnown = *res.TotalCostUSD, true
		}
		models := make([]string, 0, len(res.ModelUsage))
		for m := range res.ModelUsage {
			models = append(models, m)
		}
		sort.Strings(models)
		a.Model = strings.Join(models, ",")
	}
	switch {
	case parseErr == nil && (res.IsError || res.Subtype != "success"):
		return a, fmt.Errorf("claude reported an error (%s): %s", res.Subtype, oneLine(res.Result))
	case runErr != nil:
		return a, fmt.Errorf("the claude call failed: %w%s", runErr, tail(stderr))
	case parseErr != nil:
		return a, fmt.Errorf("claude printed no JSON result: %v%s", parseErr, tail(stderr))
	case len(res.StructuredOutput) == 0 || string(res.StructuredOutput) == "null":
		return a, fmt.Errorf("claude's answer did not match the notes schema: %s", oneLine(res.Result))
	}
	a.Output = res.StructuredOutput
	return a, nil
}

// tail returns stderr as a suffix for an error, or nothing.
func tail(stderr string) string {
	if s := oneLine(stderr); s != "" {
		return "; its stderr ends: " + s
	}
	return ""
}

// oneLine returns s on one line, at most 300 bytes of it.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[len(s)-300:]
	}
	return s
}
