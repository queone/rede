package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if got := getEnv(setEnv(env, "CODEX_HOME", "/s"), "CODEX_HOME"); got != "/s" {
		t.Errorf("setEnv: %s", got)
	}
}

func TestNewRefusesAnUnknownAgent(t *testing.T) {
	t.Parallel()
	if _, err := New("gemini"); err == nil || !strings.Contains(err.Error(), "claude or codex") {
		t.Errorf("err = %v", err)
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

func TestClaudeTargetNamesWhatTheToolActsOn(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`{"file_path":"/a","content":"x"}`: "/a",
		`{"command":"ls"}`:                 "ls",
		`{"url":"https://x"}`:              "https://x",
		`{"other":1}`:                      "",
	} {
		if got := claudeTarget(json.RawMessage(in)); got != want {
			t.Errorf("claudeTarget(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestClaudeArgsKeepGrantAndInstructionsApart(t *testing.T) {
	t.Parallel()
	args := strings.Join(ClaudeArgs("id", "n", "/g", "INSTR"), "|")
	for _, want := range []string{"--setting-sources||", "--permission-prompt-tool|stdio",
		"--append-system-prompt-file|/g", "--append-system-prompt|INSTR", "--strict-mcp-config"} {
		if !strings.Contains(args, want) {
			t.Errorf("args lack %s: %s", want, args)
		}
	}
}

func TestTailBufferKeepsTheLastTwoKiB(t *testing.T) {
	t.Parallel()
	var b tailBuffer
	b.Write([]byte(strings.Repeat("a", 3000)))
	b.Write([]byte("end"))
	if s := b.String(); len(s) != 2048 || !strings.HasSuffix(s, "end") {
		t.Errorf("tail len %d", len(s))
	}
}
