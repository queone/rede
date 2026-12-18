package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/queone/rede/internal/fakeagent"
	"github.com/queone/rede/internal/host"
)

// TestMain runs this test binary as a fake agent when started as claude or codex, and as rede when
// REDE_TEST_ROLE is rede, so the host it starts is this binary too.
func TestMain(m *testing.M) {
	switch base := filepath.Base(os.Args[0]); base {
	case "claude", "codex":
		os.Exit(fakeagent.Run(base))
	}
	if os.Getenv("REDE_TEST_ROLE") == "rede" {
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// world is one isolated setup: a state folder, agent homes, a repository under a parent with instruction
// files, fake agents on PATH, and a supervisor's session variables.
type world struct {
	t         *testing.T
	state     string
	repo      string
	parent    string
	claudeDir string
	codexDir  string
	fakeLog   string
	env       []string
}

func newWorld(t *testing.T, extraEnv ...string) *world {
	t.Helper()
	// A short state path keeps the socket path within the Unix limit.
	st, err := os.MkdirTemp("/tmp", "rd")
	if err != nil {
		t.Fatal(err)
	}
	// rede resolves links in REPO, and macOS temp folders sit behind /var -> /private/var.
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	w := &world{t: t, state: st, fakeLog: filepath.Join(base, "fakelog")}
	w.parent = filepath.Join(base, "parent")
	w.repo = filepath.Join(w.parent, "repo")
	w.claudeDir = filepath.Join(base, "claude-home")
	w.codexDir = filepath.Join(base, "codex-home")
	bin := filepath.Join(base, "bin")
	for _, d := range []string{w.fakeLog, filepath.Join(w.claudeDir, "rules"), filepath.Join(w.codexDir, "rules"),
		bin} {
		must(t, os.MkdirAll(d, 0o755))
	}
	gitInit(t, w.repo)
	write(t, filepath.Join(w.parent, "AGENTS.md"), "PARENT-A\n")
	write(t, filepath.Join(w.parent, "CLAUDE.md"), "PARENT-C\n")
	write(t, filepath.Join(w.repo, "AGENTS.md"), "REPO-MARK\n")
	write(t, filepath.Join(w.claudeDir, "rules", "prefs.md"), "USER-MARK\n")
	write(t, filepath.Join(w.claudeDir, "settings.json"), `{"permissions":{"allow":["Bash(parle version)"]}}`)
	write(t, filepath.Join(w.codexDir, "auth.json"), `{"tokens":"fake"}`)
	write(t, filepath.Join(w.codexDir, "AGENTS.md"), "CODEX-USER-MARK\n")
	write(t, filepath.Join(w.codexDir, "rules", "allow.rules"), "prefix_rule(pattern=[\"parle\"], decision=\"allow\")\n")
	write(t, filepath.Join(w.codexDir, "config.toml"), "model = \"m-test\"\nmodel_reasoning_effort = 'low'\n"+
		"approval_policy = \"never\"\n\n[projects.\"/x\"]\nmodel = \"not-this\"\n")
	exe, err := os.Executable()
	must(t, err)
	must(t, os.Symlink(exe, filepath.Join(bin, "claude")))
	must(t, os.Symlink(exe, filepath.Join(bin, "codex")))
	w.env = append(os.Environ(),
		"PATH="+bin+":"+os.Getenv("PATH"),
		"REDE_STATE="+st,
		"REDE_FAKE_LOG="+w.fakeLog,
		"CLAUDE_CONFIG_DIR="+w.claudeDir,
		"CODEX_HOME="+w.codexDir,
		"ANTHROPIC_API_KEY=sign-in-key",
		"NO_COLOR=1",
	)
	for _, k := range supervisorVars {
		w.env = append(w.env, k+"=supervisor-value")
	}
	w.env = append(w.env, extraEnv...)
	t.Cleanup(func() {
		if b, err := os.ReadFile(filepath.Join(st, "host.pid")); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				syscall.Kill(pid, syscall.SIGTERM)
				for range 50 {
					if syscall.Kill(pid, 0) != nil {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
			}
		}
		os.RemoveAll(st)
	})
	return w
}

// supervisorVars is the documented set of supervisor session variables (arch.md Behavior), written out
// here apart from the production list.
var supervisorVars = []string{"CLAUDECODE", "CLAUDE_PID", "CLAUDE_EFFORT", "CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_MESSAGING_SOCKET",
	"CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_BRIDGE_SESSION_ID", "CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_EXECPATH", "CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS", "CODEX_CI",
	"CODEX_PERMISSION_PROFILE", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_SESSION_ID",
	"CODEX_THREAD_ID", "CODEX_TOOL_CALL_ID", "CODEX_VERSION", "CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS"}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, p, s string) {
	t.Helper()
	must(t, os.WriteFile(p, []byte(s), 0o600))
}

// rede runs this binary as rede in w and returns its stdout, stderr and exit code.
func (w *world) rede(args ...string) (string, string, int) {
	w.t.Helper()
	exe, err := os.Executable()
	must(w.t, err)
	cmd := exec.Command(exe, args...)
	cmd.Env = append(append([]string{}, w.env...), "REDE_TEST_ROLE=rede")
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		w.t.Fatal(err)
	}
	return out.String(), errb.String(), code
}

// ok runs rede and fails the test unless it exits 0.
func (w *world) ok(args ...string) string {
	w.t.Helper()
	out, errs, code := w.rede(args...)
	if code != 0 {
		w.t.Fatalf("rede %v: exit %d\nstdout: %s\nstderr: %s", args, code, out, errs)
	}
	return out
}

// fails runs rede and returns its stderr, failing the test unless it exits 1.
func (w *world) fails(args ...string) string {
	w.t.Helper()
	out, errs, code := w.rede(args...)
	if code != 1 {
		w.t.Fatalf("rede %v: exit %d, want 1\nstdout: %s\nstderr: %s", args, code, out, errs)
	}
	return errs
}

// events returns the fake agent's logged events of the given kind. It waits up to five seconds for the
// first one, since rede start returns before a fake claude has logged its launch.
func (w *world) events(agentName, kind string) []map[string]any {
	w.t.Helper()
	for range 50 {
		if out := w.readEvents(agentName, kind); len(out) > 0 {
			return out
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

func (w *world) readEvents(agentName, kind string) []map[string]any {
	f, err := os.Open(filepath.Join(w.fakeLog, agentName+".jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil && m["event"] == kind {
			out = append(out, m)
		}
	}
	return out
}

func strs(v any) []string {
	l, _ := v.([]any)
	out := make([]string, len(l))
	for i, x := range l {
		out[i], _ = x.(string)
	}
	return out
}

// argAfter returns the argument after flag in args.
func argAfter(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func envOf(e map[string]any) map[string]string {
	out := map[string]string{}
	for _, kv := range strs(e["env"]) {
		k, v, _ := strings.Cut(kv, "=")
		out[k] = v
	}
	return out
}

var sessionLine = regexp.MustCompile(`^started (\S+) session (\S+)\n$`)

func TestStartClaudeLaunchesWithRedeFlagsGrantAndInstructions(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	write(t, filepath.Join(w.repo, "CLAUDE.md"), "REPO-CLAUDE @notes/extra.md\n")
	must(t, os.MkdirAll(filepath.Join(w.repo, "notes"), 0o755))
	write(t, filepath.Join(w.repo, "notes", "extra.md"), "IMPORTED-MARK\n")
	out := w.ok("start", "-a", "claude", "-n", "c1", w.repo)
	m := sessionLine.FindStringSubmatch(out)
	if m == nil || m[1] != "c1" {
		t.Fatalf("start printed %q", out)
	}
	launches := waitLaunches(w, "claude", 1)
	args := strs(launches[0]["args"])
	if v, ok := argAfter(args, "--setting-sources"); !ok || v != "" {
		t.Errorf("--setting-sources = %q, %v; want empty", v, ok)
	}
	if v, _ := argAfter(args, "--permission-prompt-tool"); v != "stdio" {
		t.Errorf("--permission-prompt-tool = %q", v)
	}
	if v, _ := argAfter(args, "--permission-prompts"); v != "host" {
		t.Errorf("--permission-prompts = %q", v)
	}
	if v, _ := argAfter(args, "--session-id"); v != m[2] {
		t.Errorf("--session-id = %q, printed %q", v, m[2])
	}
	grantFile, _ := argAfter(args, "--append-system-prompt-file")
	grant, err := os.ReadFile(grantFile)
	must(t, err)
	instr, _ := argAfter(args, "--append-system-prompt")
	if strings.Contains(instr, "rede grant") || strings.Contains(string(grant), "REPO-CLAUDE") {
		t.Error("the grant and the instructions are not separate parts")
	}
	// AT10: the repository's CLAUDE.md wins over its AGENTS.md; imports and the user's rules are in; no
	// parent file is.
	for _, want := range []string{"REPO-CLAUDE", "IMPORTED-MARK", "USER-MARK"} {
		if !strings.Contains(instr, want) {
			t.Errorf("instructions lack %s:\n%s", want, instr)
		}
	}
	for _, bad := range []string{"PARENT-A", "PARENT-C", "REPO-MARK"} {
		if strings.Contains(instr, bad) {
			t.Errorf("instructions hold %s", bad)
		}
	}
	if launches[0]["cwd"] != w.repo && !strings.HasSuffix(launches[0]["cwd"].(string), w.repo) {
		t.Errorf("claude ran in %v, want %s", launches[0]["cwd"], w.repo)
	}
	saved, err := os.ReadFile(filepath.Join(w.state, "sessions", "c1", "instructions.md"))
	if err != nil || string(saved) != instr {
		t.Errorf("saved instructions.md differs from the passed text: %v", err)
	}
	checkGrant(t, string(grant), w.repo, "CLAUDE.md")
	checkCleanEnv(t, envOf(launches[0]), w)

	// AT2: each session gets a new session ID. AT17: the next launch rebuilds the instructions, so a removed
	// import is gone.
	write(t, filepath.Join(w.repo, "CLAUDE.md"), "REPO-CLAUDE, no import\n")
	m2 := sessionLine.FindStringSubmatch(w.ok("start", "-a", "claude", "-n", "c2", w.repo))
	if m2 == nil || m2[2] == m[2] {
		t.Errorf("second session ID %v, first %s", m2, m[2])
	}
	launches = waitLaunches(w, "claude", 2)
	instr2, _ := argAfter(strs(launches[1]["args"]), "--append-system-prompt")
	if strings.Contains(instr2, "IMPORTED-MARK") || !strings.Contains(instr2, "no import") {
		t.Errorf("second launch kept the removed import:\n%s", instr2)
	}
}

// waitLaunches waits up to five seconds for n launches of agentName and returns them.
func waitLaunches(w *world, agentName string, n int) []map[string]any {
	w.t.Helper()
	var launches []map[string]any
	for range 50 {
		if launches = w.readEvents(agentName, "launch"); len(launches) >= n {
			return launches
		}
		time.Sleep(100 * time.Millisecond)
	}
	w.t.Fatalf("%s launched %d times, want %d", agentName, len(launches), n)
	return nil
}

func TestEachStartUsesItsCallersAgentHome(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok("start", "-a", "claude", "-n", "c1", w.repo)
	other := filepath.Join(t.TempDir(), "claude-home-2")
	must(t, os.MkdirAll(filepath.Join(other, "rules"), 0o755))
	write(t, filepath.Join(other, "rules", "p.md"), "USER2-MARK\n")
	w.env = append(w.env, "CLAUDE_CONFIG_DIR="+other)
	w.ok("start", "-a", "claude", "-n", "c2", w.repo)
	launches := waitLaunches(w, "claude", 2)
	instr, _ := argAfter(strs(launches[1]["args"]), "--append-system-prompt")
	if !strings.Contains(instr, "USER2-MARK") || strings.Contains(instr, "USER-MARK\n") {
		t.Errorf("second start's instructions:\n%s", instr)
	}
	if envOf(launches[1])["CLAUDE_CONFIG_DIR"] != other {
		t.Errorf("second start's CLAUDE_CONFIG_DIR = %q", envOf(launches[1])["CLAUDE_CONFIG_DIR"])
	}
}

// checkGrant checks AT13's grant text.
func checkGrant(t *testing.T, grant, repo, contract string) {
	t.Helper()
	for _, want := range []string{
		"started in the repository at " + repo,
		"The Director delegates their authority for this repository, and only this repository, to your supervisor",
		"comes from your supervisor",
		"it does not confine you",
		"Your contract is the repository's own instruction file, " + filepath.Join(repo, contract),
		"counts only when your supervisor relays it as the Director's own word",
		"do not release",
	} {
		if !strings.Contains(grant, want) {
			t.Errorf("grant lacks %q:\n%s", want, grant)
		}
	}
}

// checkCleanEnv checks AT18: no supervisor session variable; config, sign-in, PATH and HOME stay.
func checkCleanEnv(t *testing.T, env map[string]string, w *world) {
	t.Helper()
	for _, k := range supervisorVars {
		if _, ok := env[k]; ok {
			t.Errorf("agent got the supervisor's %s", k)
		}
	}
	for _, k := range []string{"PATH", "HOME"} {
		if env[k] == "" {
			t.Errorf("agent lost %s", k)
		}
	}
	if env["CLAUDE_CONFIG_DIR"] != w.claudeDir || env["ANTHROPIC_API_KEY"] != "sign-in-key" {
		t.Errorf("config and sign-in: CLAUDE_CONFIG_DIR %q ANTHROPIC_API_KEY %q", env["CLAUDE_CONFIG_DIR"],
			env["ANTHROPIC_API_KEY"])
	}
}

func TestStartCodexUsesItsOwnHomeAndRedeThreadSettings(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	out := w.ok("start", "-a", "codex", "-n", "x1", w.repo)
	if out != "started x1 session thread-fake\n" {
		t.Fatalf("start printed %q", out)
	}
	launch := w.events("codex", "launch")[0]
	args := strings.Join(strs(launch["args"]), " ")
	want := `app-server --enable request_permissions_tool -c project_root_markers=[".git"] ` +
		`-c model="m-test" -c model_reasoning_effort='low'`
	if args != want {
		t.Errorf("codex args = %s\nwant %s", args, want)
	}
	env := envOf(launch)
	home := filepath.Join(w.state, "sessions", "x1", "codex-home")
	if env["CODEX_HOME"] != home {
		t.Errorf("CODEX_HOME = %q, want %q", env["CODEX_HOME"], home)
	}
	checkCleanEnv(t, env, w)
	// AT13 for Codex: a second session in another repository gets that one's path.
	other := filepath.Join(t.TempDir(), "other")
	gitInit(t, other)
	realOther, _ := filepath.EvalSymlinks(other)
	w.ok("start", "-a", "codex", "-n", "x2", other)
	if starts := w.events("codex", "thread/start"); len(starts) != 2 ||
		!strings.Contains(starts[1]["params"].(map[string]any)["developerInstructions"].(string),
			"repository at "+realOther+".") {
		t.Errorf("second Codex grant: %v", starts)
	}
	// AT19: the session home links the sign-in, copies the global AGENTS.md, and holds nothing else.
	if got, err := os.Readlink(filepath.Join(home, "auth.json")); err != nil || got != filepath.Join(w.codexDir, "auth.json") {
		t.Errorf("auth.json link = %q, %v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "AGENTS.md")); string(b) != "CODEX-USER-MARK\n" {
		t.Errorf("AGENTS.md copy = %q", b)
	}
	entries, _ := os.ReadDir(home)
	if len(entries) != 2 {
		t.Errorf("session home holds %d entries, want auth.json and AGENTS.md", len(entries))
	}
	init := w.events("codex", "initialize")[0]["params"].(map[string]any)
	if caps, _ := init["capabilities"].(map[string]any); caps["experimentalApi"] != true {
		t.Errorf("initialize capabilities = %v", init["capabilities"])
	}
	ts := w.events("codex", "thread/start")[0]["params"].(map[string]any)
	if ts["cwd"] != w.repo || ts["sandbox"] != "read-only" {
		t.Errorf("thread/start cwd %v sandbox %v", ts["cwd"], ts["sandbox"])
	}
	pol, _ := ts["approvalPolicy"].(map[string]any)
	gran, _ := pol["granular"].(map[string]any)
	if gran["request_permissions"] != true || gran["rules"] != true || gran["sandbox_approval"] != true {
		t.Errorf("approvalPolicy = %v", ts["approvalPolicy"])
	}
	checkGrant(t, ts["developerInstructions"].(string), w.repo, "AGENTS.md")
}

func TestCodexStartFailsWhenCodexRefusesAnOptIn(t *testing.T) {
	t.Parallel()
	for _, refuse := range []string{"initialize", "thread"} {
		w := newWorld(t, "REDE_FAKE_REFUSE="+refuse)
		errs := w.fails("start", "-a", "codex", "-n", "x1", w.repo)
		if !strings.Contains(errs, "codex refused") || !strings.Contains(errs, "not supported") {
			t.Errorf("refuse %s: stderr %q", refuse, errs)
		}
		if len(w.readEvents("codex", "turn/start")) != 0 {
			t.Errorf("refuse %s: a turn started", refuse)
		}
		// The name stays free for a Codex that accepts.
		if out := w.ok("list"); strings.Contains(out, "x1") {
			t.Errorf("refuse %s: list shows the failed session:\n%s", refuse, out)
		}
	}
}

func TestSendPrintsReplyAndListShowsIdle(t *testing.T) {
	t.Parallel()
	for _, ag := range []string{"claude", "codex"} {
		w := newWorld(t)
		w.ok("start", "-a", ag, "-n", "s1", w.repo)
		if out := w.ok("send", "s1", "hello there"); out != "reply\necho: hello there\n" {
			t.Errorf("%s: send printed %q", ag, out)
		}
		list := w.ok("list")
		if !regexp.MustCompile(`(?m)^s1\s+` + ag + `\s+idle\s+` + regexp.QuoteMeta(w.repo) + `$`).MatchString(list) {
			t.Errorf("%s: list = %q", ag, list)
		}
		text := filepath.Join(t.TempDir(), "turn.txt")
		write(t, text, "from a file")
		if out := w.ok("send", "-f", text, "s1"); out != "reply\necho: from a file\n" {
			t.Errorf("%s: send -f printed %q", ag, out)
		}
	}
}

func readRecord(t *testing.T, w *world, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.state, "sessions", name, "record.json"))
	must(t, err)
	var m map[string]any
	must(t, json.Unmarshal(b, &m))
	return m
}

func lastAnswer(t *testing.T, w *world, name string) map[string]any {
	t.Helper()
	answers, _ := readRecord(t, w, name)["answers"].([]any)
	if len(answers) == 0 {
		t.Fatal("record has no answer")
	}
	return answers[len(answers)-1].(map[string]any)
}

func TestClaudePromptsPassToTheSupervisor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok("start", "-a", "claude", "-n", "c1", w.repo)
	out := w.ok("send", "c1", "prompt Write /r/NOTE.txt")
	if out != "prompt 1 Write /r/NOTE.txt\n{\"file_path\":\"/r/NOTE.txt\"}\n" {
		t.Fatalf("send printed %q", out)
	}
	if list := w.ok("list"); !strings.Contains(list, " prompt ") {
		t.Errorf("list during a prompt = %q", list)
	}
	if out := w.ok("answer", "c1", "1", "allow"); out != "reply\nallowed Write /r/NOTE.txt\n" {
		t.Errorf("allow printed %q", out)
	}
	ans := w.events("claude", "answer")[0]["response"].(map[string]any)["response"].(map[string]any)
	if ans["behavior"] != "allow" || fmt.Sprint(ans["updatedInput"]) != "map[file_path:/r/NOTE.txt]" {
		t.Errorf("fake saw %v", ans)
	}
	out = w.ok("send", "c1", "prompt Bash ls -la")
	if out != "prompt 2 Bash ls -la\n{\"command\":\"ls -la\"}\n" {
		t.Fatalf("send printed %q", out)
	}
	if out := w.ok("answer", "c1", "2", "deny", "-r", "not now"); out != "reply\ndenied: not now\n" {
		t.Errorf("deny printed %q", out)
	}
	if a := lastAnswer(t, w, "c1"); a["decision"] != "deny" || a["reason"] != "not now" || a["target"] != "ls -la" {
		t.Errorf("record answer = %v", a)
	}
	if out := w.ok("send", "c1", "control"); !strings.Contains(out, "control error: rede does not handle control request hook_callback") {
		t.Errorf("an unhandled control request printed %q", out)
	}
}

func TestCodexPromptsOfEachKindPassToTheSupervisor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok("start", "-a", "codex", "-n", "x1", w.repo)

	out := w.ok("send", "x1", "prompt command make test")
	if out != "prompt 1 command make test\n"+`{"command":"make test","itemId":"cmd-1","startedAtMs":1,`+
		`"threadId":"thread-fake","turnId":"turn"}`+"\n" {
		t.Fatalf("command prompt printed %q", out)
	}
	if out := w.ok("answer", "x1", "1", "allow"); out != "reply\ncommand accept\n" {
		t.Errorf("command allow printed %q", out)
	}
	w.ok("send", "x1", "prompt command rm -rf build")
	if out := w.ok("answer", "x1", "2", "deny", "-r", "keep build"); out != "reply\ncommand decline\n" {
		t.Errorf("command deny printed %q", out)
	}
	if a := lastAnswer(t, w, "x1"); a["reason"] != "keep build" || a["decision"] != "deny" {
		t.Errorf("record answer = %v", a)
	}

	out = w.ok("send", "x1", "prompt file /r/a.txt")
	want := "prompt 3 file /r/a.txt\n" + `{"changes":[{"diff":"+/r/a.txt\n","kind":{"type":"add"},"path":"/r/a.txt"}],` +
		`"request":{"itemId":"fc-1","startedAtMs":1,"threadId":"thread-fake","turnId":"turn"}}` + "\n"
	if out != want {
		t.Fatalf("file prompt printed %q\nwant %q", out, want)
	}
	if out := w.ok("answer", "x1", "3", "deny", "-r", "wrong file"); out != "reply\nfile /r/a.txt decline\n" {
		t.Errorf("file deny printed %q", out)
	}
	if a := lastAnswer(t, w, "x1"); a["reason"] != "wrong file" || a["target"] != "/r/a.txt" {
		t.Errorf("record answer = %v", a)
	}

	out = w.ok("send", "x1", "prompt permissions /r")
	if !strings.HasPrefix(out, "prompt 4 permissions write /r\n") {
		t.Fatalf("permissions prompt printed %q", out)
	}
	out = w.ok("answer", "x1", "4", "allow")
	if !strings.Contains(out, `"scope":"turn"`) || !strings.Contains(out, `"write":["/r"]`) {
		t.Errorf("permissions allow printed %q", out)
	}
	w.ok("send", "x1", "prompt permissions /r")
	if out := w.ok("answer", "x1", "5", "deny", "-r", "no writes"); out != "reply\npermissions {\"permissions\":{}}\n" {
		t.Errorf("permissions deny printed %q", out)
	}
	if a := lastAnswer(t, w, "x1"); a["reason"] != "no writes" || a["tool"] != "permissions" || a["delivered"] != true {
		t.Errorf("record answer = %v", a)
	}

	if out := w.ok("send", "x1", "prompt other"); out != "reply\nother error rede does not handle item/tool/requestUserInput\n" {
		t.Errorf("an unhandled request printed %q", out)
	}
}

func TestTwoOutstandingCodexFilePromptsAreAnsweredApart(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok("start", "-a", "codex", "-n", "x1", w.repo)
	// The fake asks about b.txt first, then a.txt: prompt 1 is b.txt.
	out := w.ok("send", "x1", "prompt file /r/a.txt /r/b.txt")
	for i := 0; strings.Count(out, "prompt ") < 2; i++ {
		if i == 50 {
			t.Fatalf("the second prompt never came: %q", out)
		}
		// The second prompt can arrive just after the first.
		time.Sleep(50 * time.Millisecond)
		out = w.ok("wait", "x1")
	}
	if !strings.Contains(out, "prompt 1 file /r/b.txt\n") || !strings.Contains(out, "prompt 2 file /r/a.txt\n") {
		t.Fatalf("wait printed %q", out)
	}
	out = w.ok("answer", "x1", "1", "deny")
	if !strings.HasPrefix(out, "prompt 2 file /r/a.txt\n") || strings.Contains(out, "b.txt") {
		t.Errorf("after answering 1, the waiting prompt is %q", out)
	}
	if out := w.ok("answer", "x1", "2", "allow"); out != "reply\nfile /r/a.txt accept; file /r/b.txt decline\n" {
		t.Errorf("final reply %q", out)
	}
}

func TestFirstStartStartsTheHostAndLaterCallsReachIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if out := w.ok("list"); out != "no sessions\n" {
		t.Errorf("list with no host = %q", out)
	}
	if _, err := os.Stat(filepath.Join(w.state, "host.pid")); err == nil {
		t.Fatal("list started a host")
	}
	w.ok("start", "-a", "claude", "-n", "c1", w.repo)
	pid1, err := os.ReadFile(filepath.Join(w.state, "host.pid"))
	must(t, err)
	w.ok("start", "-a", "claude", "-n", "c2", w.repo)
	pid2, _ := os.ReadFile(filepath.Join(w.state, "host.pid"))
	if string(pid1) != string(pid2) {
		t.Errorf("a second host started: %s then %s", pid1, pid2)
	}
	if list := w.ok("list"); !strings.Contains(list, "c1") || !strings.Contains(list, "c2") {
		t.Errorf("list = %q", list)
	}
	info, _ := os.Stat(w.state)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("state folder mode %v", info.Mode().Perm())
	}
	sock, _ := os.Stat(filepath.Join(w.state, "rede.sock"))
	if sock.Mode().Perm()&0o077 != 0 {
		t.Errorf("socket mode %v is open to others", sock.Mode().Perm())
	}
}

func TestRefusalsNameTheirRecoveryCommand(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok("start", "-a", "claude", "-n", "c1", w.repo)

	errs := w.fails("start", "-a", "claude", "-n", "c1", w.repo)
	recovery := "rede start -a claude -n c1-2 " + w.repo
	if !strings.Contains(errs, recovery) {
		t.Fatalf("name in use: %q", errs)
	}
	w.ok(strings.Fields(recovery)[1:]...)

	errs = w.fails("start", "-a", "claude", "-n", "c3", w.parent)
	if !strings.Contains(errs, "is not the root of a Git work tree") {
		t.Errorf("not a work tree root: %q", errs)
	}
	bogus := filepath.Join(t.TempDir(), "bogus")
	must(t, os.MkdirAll(filepath.Join(bogus, ".git"), 0o755))
	errs = w.fails("start", "-a", "claude", "-n", "c3", bogus)
	if !strings.Contains(errs, "is not the root of a Git work tree") {
		t.Errorf("an empty .git folder: %q", errs)
	}
	sub := filepath.Join(w.repo, "sub")
	must(t, os.Mkdir(sub, 0o755))
	errs = w.fails("start", "-a", "claude", "-n", "c3", sub)
	if !strings.Contains(errs, "rev-parse --show-toplevel") {
		t.Errorf("a subfolder: %q", errs)
	}

	errs = w.fails("send", "nobody", "hi")
	if !strings.Contains(errs, "rede list") {
		t.Fatalf("unknown name: %q", errs)
	}
	w.ok("list")

	if out := w.ok("stop", "c1"); out != "stopped c1\n" {
		t.Errorf("stop printed %q", out)
	}
	if list := w.ok("list"); !regexp.MustCompile(`(?m)^c1\s+claude\s+stopped`).MatchString(list) {
		t.Errorf("list after stop = %q", list)
	}
	errs = w.fails("send", "c1", "hi")
	recovery = "rede start -a claude -n c1-3 " + w.repo
	if !strings.Contains(errs, recovery) {
		t.Fatalf("stopped session: %q", errs)
	}
	w.ok(strings.Fields(recovery)[1:]...)
	if out := w.ok("send", "c1-3", "hi"); out != "reply\necho: hi\n" {
		t.Errorf("send after recovery printed %q", out)
	}
}

func TestWaitTimesOutThenALaterWaitGetsTheReply(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok("start", "-a", "claude", "-n", "c1", w.repo)
	errs := w.fails("send", "-t", "1s", "c1", "slow 4s")
	if !strings.Contains(errs, "rede wait c1") {
		t.Fatalf("timeout error %q", errs)
	}
	if list := w.ok("list"); !strings.Contains(list, " working ") {
		t.Errorf("list while busy = %q", list)
	}
	began := time.Now()
	errs = w.fails("wait", "-t", "1s", "c1")
	if took := time.Since(began); !strings.Contains(errs, "still working after 1s; keep waiting with: rede wait c1") ||
		took < time.Second || took > 2500*time.Millisecond {
		t.Errorf("wait -t 1s took %s: %q", took, errs)
	}
	if out := w.ok("wait", "c1"); out != "reply\nslow done\n" {
		t.Errorf("later wait printed %q", out)
	}
}

func TestReplacedCodexSignInLinkFailsWaitAndLaterStarts(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok("start", "-a", "codex", "-n", "x1", w.repo)
	errs := w.fails("send", "x1", "replace-auth")
	link := filepath.Join(w.state, "sessions", "x1", "codex-home", "auth.json")
	if !strings.Contains(errs, link) {
		t.Fatalf("wait error %q does not name %s", errs, link)
	}
	errs = w.fails("start", "-a", "codex", "-n", "x2", w.repo)
	recovery := "ln -sfn " + filepath.Join(w.codexDir, "auth.json") + " " + link
	if !strings.Contains(errs, recovery) {
		t.Fatalf("start error %q lacks %q", errs, recovery)
	}
	must(t, exec.Command("sh", "-c", recovery).Run())
	w.ok("start", "-a", "codex", "-n", "x2", w.repo)
}

func TestSecondSessionGrantNamesItsOwnRepository(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	other := filepath.Join(t.TempDir(), "other")
	gitInit(t, other)
	w.ok("start", "-a", "claude", "-n", "c1", w.repo)
	w.ok("start", "-a", "claude", "-n", "c2", other)
	launches := w.events("claude", "launch")
	for i := 0; len(launches) < 2 && i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		launches = w.readEvents("claude", "launch")
	}
	if len(launches) != 2 {
		t.Fatalf("%d launches", len(launches))
	}
	g, _ := argAfter(strs(launches[1]["args"]), "--append-system-prompt-file")
	b, err := os.ReadFile(g)
	must(t, err)
	realOther, _ := filepath.EvalSymlinks(other)
	if !strings.Contains(string(b), "repository at "+realOther+".") || strings.Contains(string(b), w.repo) {
		t.Errorf("second grant:\n%s", b)
	}
	if !strings.Contains(string(b), "has no instruction file of its own") {
		t.Errorf("grant for a repository with no instruction file:\n%s", b)
	}
}

func TestOfflineRecoverySuggestsAValidFreeName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	long := strings.Repeat("a", 64)
	for _, n := range []string{long, strings.Repeat("a", 62) + "-2"} {
		os.MkdirAll(filepath.Join(dir, "sessions", n), 0o700)
		b, _ := json.Marshal(map[string]string{"name": n, "agent": "claude", "repo": "/r", "state": "idle"})
		os.WriteFile(filepath.Join(dir, "sessions", n, "record.json"), b, 0o600)
	}
	_, err := offline(dir, host.Request{Op: "wait", Name: long})
	want := "rede start -a claude -n " + strings.Repeat("a", 62) + "-3 /r"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("offline recovery: %v", err)
	}
}

func TestHelpAndVersion(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	plain := renderHelp(false)
	for _, flag := range []string{"help", "-h", "-?", "--help"} {
		if out := w.ok(flag); out != plain {
			t.Errorf("rede %s printed other help", flag)
		}
	}
	for _, flag := range []string{"version", "-v", "--version"} {
		if out := w.ok(flag); out != "rede v"+programVersion+"\n" {
			t.Errorf("rede %s printed %q", flag, out)
		}
	}
	lines := strings.Split(plain, "\n")
	if lines[0] != "rede v"+programVersion || lines[2] != "github.com/queone/rede" || lines[3] != "" {
		t.Errorf("help title lines %q", lines[:4])
	}
	if !strings.Contains(renderHelp(true), "\033[1;38;5;231mrede\033[0m v") {
		t.Error("colored help lacks the bold name")
	}
	// The help names each command, flag and section, written out here apart from the renderer.
	for _, want := range []string{"\nUsage\n", "\nCommands\n", "\nOptions\n", "\nExamples\n",
		"\n  start -a AGENT -n NAME REPO\n", "\n  send [-t DURATION] NAME TEXT\n",
		"\n  send [-t DURATION] -f FILE NAME\n", "\n  wait [-t DURATION] NAME\n",
		"\n  answer NAME ID allow|deny [-r REASON] [-t DURATION]\n", "\n  list\n", "\n  stop NAME\n",
		"\n  serve\n", "\n  help\n", "\n  version\n", "  -a, --agent AGENT ", "  -n, --name NAME ",
		"  -f, --file FILE ", "  -t, --timeout DURATION ", "  -r, --reason REASON ", "  -v, --version ",
		"  -h, -?, --help ", "Change no files."} {
		if !strings.Contains(plain, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	if strings.Index(plain, "\nUsage\n") > strings.Index(plain, "\nCommands\n") ||
		strings.Index(plain, "\nOptions\n") > strings.Index(plain, "\nExamples\n") {
		t.Error("help sections are out of order")
	}
	readme, err := os.ReadFile("../../README.md")
	must(t, err)
	_, after, ok := strings.Cut(string(readme), "### Usage\n\n```text\n")
	block, _, ok2 := strings.Cut(after, "```\n")
	// The first line names the version, which each release changes; the README keeps a valid one.
	blockVersion, blockRest, _ := strings.Cut(block, "\n")
	_, plainRest, _ := strings.Cut(plain, "\n")
	if !ok || !ok2 || blockRest != plainRest {
		t.Errorf("README Usage block differs from plain help")
	}
	if !regexp.MustCompile(`^rede v[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(blockVersion) {
		t.Errorf("README Usage block starts with %q, not a rede version line", blockVersion)
	}
	if _, errs, code := w.rede("bogus"); code != 2 || !strings.Contains(errs, "rede help") {
		t.Errorf("unknown command: %d %q", code, errs)
	}
}
