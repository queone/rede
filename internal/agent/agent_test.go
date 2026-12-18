package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanEnvDropsSessionVariablesOnly(t *testing.T) {
	t.Parallel()
	env := []string{"PATH=/bin", "HOME=/h", "CLAUDE_CONFIG_DIR=/c", "CLAUDE_CODE_USE_BEDROCK=1",
		"ANTHROPIC_API_KEY=k", "CODEX_HOME=/x", "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=s",
		"CLAUDE_CODE_MESSAGING_TOKEN=t", "CODEX_THREAD_ID=th", "CODEX_SANDBOX=seatbelt"}
	got := strings.Join(CleanEnv(env), " ")
	want := "PATH=/bin HOME=/h CLAUDE_CONFIG_DIR=/c CLAUDE_CODE_USE_BEDROCK=1 ANTHROPIC_API_KEY=k CODEX_HOME=/x"
	if got != want {
		t.Errorf("CleanEnv = %s\nwant %s", got, want)
	}
	if len(SessionVars()) != len(sessionVars) || SessionVars()[0] != "CLAUDECODE" {
		t.Errorf("SessionVars = %v", SessionVars())
	}
}

func TestAgentHomesUseTheirVariableElseTheDefault(t *testing.T) {
	t.Parallel()
	env := []string{"HOME=/h"}
	if ClaudeHome(env) != "/h/.claude" || CodexHome(env) != "/h/.codex" {
		t.Errorf("defaults: %s %s", ClaudeHome(env), CodexHome(env))
	}
	env = append(env, "CLAUDE_CONFIG_DIR=/c", "CODEX_HOME=/x")
	if ClaudeHome(env) != "/c" || CodexHome(env) != "/x" {
		t.Errorf("set: %s %s", ClaudeHome(env), CodexHome(env))
	}
	if got := getEnv(append(env, "CODEX_HOME=/s"), "CODEX_HOME"); got != "/s" {
		t.Errorf("getEnv takes the last value: %s", got)
	}
}

func TestCodexOverridesPassOnlyTopLevelModelAndEffort(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if got := CodexOverrides(home); got != nil {
		t.Errorf("no config: %v", got)
	}
	cfg := "approval_policy = \"never\"\nmodel = \"m1 \\\"x\\\"\" # main\nmodel_reasoning_effort = \"max\"\n" +
		"model_provider = \"p\"\n[profiles.x]\nmodel = \"m2\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(CodexOverrides(home), " ")
	if got != `-c model="m1 \"x\"" -c model_reasoning_effort="max"` {
		t.Errorf("overrides = %s", got)
	}
	// A literal string and a quoted key are valid TOML too.
	cfg = "\"model\" = 'm3'\nmodel_reasoning_effort='low'\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(CodexOverrides(home), " "); got != `-c model='m3' -c model_reasoning_effort='low'` {
		t.Errorf("literal overrides = %s", got)
	}
	// A line inside a multiline string, array or inline table is part of a value, not a key; a bracket or
	// quote in a comment or a string counts for nothing.
	cfg = "notes = \"\"\"\nmodel = \"in-basic\"\n\"\"\"\n" +
		"more = '''\nmodel = \"in-literal\"\n'''\n" +
		"list = [ # [ in a comment\n  \"]\",\nmodel = \"in-array\"\n]\n" +
		"tbl = { a = \"{\",\nmodel = \"in-table\"\n}\n" +
		"quote = \"\"\"a \\\"\"\" b\"\"\"\"\"\n" +
		"'model' = 'top'\n[profiles.x]\nmodel = \"m2\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(CodexOverrides(home), " "); got != `-c model='top'` {
		t.Errorf("overrides with values over several lines = %s", got)
	}
	// A one-line value in triple quotes is a string too.
	cfg = "model = \"\"\"m3 \"x\" \\\"\"\"\" # c\nmodel_reasoning_effort = '''high'''\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	want := `-c model="""m3 "x" \"""" -c model_reasoning_effort='''high'''`
	if got := strings.Join(CodexOverrides(home), " "); got != want {
		t.Errorf("triple-quoted overrides = %s", got)
	}
}

func TestMakeCodexHomeLinksSignInAndCopiesAgentsOnly(t *testing.T) {
	t.Parallel()
	user := t.TempDir()
	home := filepath.Join(t.TempDir(), "codex-home")
	if err := MakeCodexHome(home, user); err == nil || !strings.Contains(err.Error(), "codex login") {
		t.Errorf("no sign-in: %v", err)
	}
	for name, body := range map[string]string{"auth.json": "{}", "AGENTS.md": "U", "config.toml": "x"} {
		if err := os.WriteFile(filepath.Join(user, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(user, "rules"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := MakeCodexHome(home, user); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(home)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, " ") != "AGENTS.md auth.json" {
		t.Errorf("home holds %v", names)
	}
	if err := CheckCodexLink(home, user); err != nil {
		t.Errorf("fresh link: %v", err)
	}
	link := filepath.Join(home, "auth.json")
	os.Remove(link)
	os.WriteFile(link, []byte("{}"), 0o600)
	err := CheckCodexLink(home, user)
	if err == nil || !strings.Contains(err.Error(), "ln -sfn "+filepath.Join(user, "auth.json")+" "+link) {
		t.Errorf("replaced link: %v", err)
	}
	os.Remove(link)
	os.Symlink("/elsewhere/auth.json", link)
	if CheckCodexLink(home, user) == nil {
		t.Error("a link to another file passed")
	}
	// An unreadable global AGENTS.md is an error, not an absent file.
	if os.Getuid() != 0 {
		os.Chmod(filepath.Join(user, "AGENTS.md"), 0)
		err := MakeCodexHome(filepath.Join(t.TempDir(), "h2"), user)
		if err == nil || !strings.Contains(err.Error(), "cannot read the global instructions") {
			t.Errorf("unreadable AGENTS.md: %v", err)
		}
	}
}

// fakeClaude puts a claude script that runs body on a new PATH and returns that PATH's environment.
func fakeClaude(t *testing.T, body string) []string {
	t.Helper()
	return append(withPath(script(t, "claude", body)+":/usr/bin:/bin"), "CLAUDECODE=1", "CODEX_THREAD_ID=th")
}

func TestClaudeRunReturnsTheStructuredAnswerAndCost(t *testing.T) {
	t.Parallel()
	seen := filepath.Join(t.TempDir(), "seen")
	env := fakeClaude(t, `cat > `+seen+`.in; pwd > `+seen+`.dir; ls -A >> `+seen+`.dir; env > `+seen+`.env
echo '{"type":"result","subtype":"success","is_error":false,"session_id":"s1","total_cost_usd":0.25,`+
		`"modelUsage":{"claude-opus-5-5":{}},"structured_output":{"notes":[]}}'
`)
	a, err := ClaudeCall{Model: "opus", Budget: 2, Schema: "{}", SystemPrompt: "P", Timeout: 5 * time.Second,
		Env: env, Input: []byte("FACTS")}.Run()
	if err != nil || string(a.Output) != `{"notes":[]}` || !a.CostKnown || a.Cost != 0.25 || a.SessionID != "s1" ||
		a.Model != "claude-opus-5-5" {
		t.Fatalf("answer %+v err %v", a, err)
	}
	in, _ := os.ReadFile(seen + ".in")
	dir, _ := os.ReadFile(seen + ".dir")
	envText, _ := os.ReadFile(seen + ".env")
	if string(in) != "FACTS" {
		t.Errorf("input %q", in)
	}
	// The call ran in a folder of its own that held nothing, and rede removed it after.
	lines := strings.Split(strings.TrimSpace(string(dir)), "\n")
	if len(lines) != 1 || !strings.HasPrefix(filepath.Base(lines[0]), "call-") {
		t.Errorf("call folder %q", dir)
	} else if _, err := os.Stat(lines[0]); err == nil {
		t.Errorf("call folder %s remains", lines[0])
	}
	if strings.Contains(string(envText), "CLAUDECODE=") || strings.Contains(string(envText), "CODEX_THREAD_ID=") {
		t.Error("a session variable reached the call")
	}
}

func TestClaudeRunReportsEachFailure(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ body, want string }{
		"exit":   {"echo broke >&2; exit 4\n", "status 4; its stderr ends: broke"},
		"text":   {"echo hello\n", "printed no JSON result"},
		"error":  {`echo '{"subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":2}'` + "\n", "reported an error"},
		"schema": {`echo '{"subtype":"success","total_cost_usd":0.5,"result":"prose"}'` + "\n", "did not match the notes schema"},
	} {
		a, err := ClaudeCall{Model: "m", Timeout: 5 * time.Second, Env: fakeClaude(t, c.body)}.Run()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if (name == "error" || name == "schema") != a.CostKnown {
			t.Errorf("%s: cost known %v", name, a.CostKnown)
		}
	}
}

func TestClaudeArgsMakeAReadOnlyToolFreeCall(t *testing.T) {
	t.Parallel()
	got := strings.Join(ClaudeArgs("opus", 2, "S", "P"), "|")
	want := "-p|--output-format|json|--tools||--safe-mode|--permission-mode|plan|--setting-sources||" +
		"--strict-mcp-config|--no-session-persistence|--disable-slash-commands|--model|opus|--max-budget-usd|2|" +
		"--json-schema|S|--system-prompt|P"
	if got != want {
		t.Errorf("args\n%s\nwant\n%s", got, want)
	}
}
