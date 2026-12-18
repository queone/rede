package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/queone/rede/internal/notes"
)

// TestMain runs this test binary as a fake claude when started as claude, and as rede when REDE_TEST_ROLE
// is rede.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "claude" {
		os.Exit(fakeClaude())
	}
	if os.Getenv("REDE_TEST_ROLE") == "rede" {
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// fakeRecord is what the fake claude saw.
type fakeRecord struct {
	Args  []string `json:"args"`
	Dir   string   `json:"dir"`
	Files []string `json:"files"`
	Env   []string `json:"env"`
	Input string   `json:"input"`
}

// idRef is a fact reference in a fake answer: {{id:TEXT}} becomes the ID of the first fact whose source
// line holds TEXT.
var idRef = regexp.MustCompile(`\{\{id:([^}]*)\}\}`)

// fakeClaude records its call in $REDE_FAKE_LOG and answers as $REDE_FAKE_MODE says.
func fakeClaude() int {
	dir, _ := os.Getwd()
	entries, _ := os.ReadDir(dir)
	var files []string
	for _, e := range entries {
		files = append(files, e.Name())
	}
	input := readAll(os.Stdin)
	rec, _ := json.Marshal(fakeRecord{Args: os.Args[1:], Dir: dir, Files: files, Env: os.Environ(), Input: input})
	log := os.Getenv("REDE_FAKE_LOG")
	os.WriteFile(filepath.Join(log, fmt.Sprintf("call-%d.json", time.Now().UnixNano())), rec, 0o600)
	cost := os.Getenv("REDE_FAKE_COST")
	if cost == "" {
		cost = "0.25"
	}
	switch os.Getenv("REDE_FAKE_MODE") {
	case "exit":
		fmt.Fprintln(os.Stderr, "broke")
		return 4
	case "text":
		fmt.Println("hello")
		return 0
	case "error":
		fmt.Printf(`{"type":"result","subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":%s}`+"\n", cost)
		return 1
	case "stall":
		child := exec.Command("sleep", "300")
		child.Start()
		os.WriteFile(filepath.Join(log, "stall.pids"), fmt.Appendf(nil, "%d %d", os.Getpid(), child.Process.Pid), 0o600)
		time.Sleep(300 * time.Second)
		return 0
	}
	answer := os.Getenv("REDE_FAKE_ANSWER")
	if answer == "" {
		answer = `{"notes":[]}`
	}
	answer = idRef.ReplaceAllStringFunc(answer, func(m string) string {
		want := idRef.FindStringSubmatch(m)[1]
		for line := range strings.SplitSeq(input, "\n") {
			if strings.HasPrefix(line, "[F") && strings.Contains(line, want) {
				return line[1:strings.Index(line, "]")]
			}
		}
		return "F-missing"
	})
	out := `{"type":"result","subtype":"success","is_error":false,"session_id":"fake-session",` +
		`"total_cost_usd":` + cost + `,"modelUsage":{"claude-opus-5-5":{}},"result":"",`
	if os.Getenv("REDE_FAKE_MODE") == "prose" {
		fmt.Println(out + `"structured_output":null}`)
		return 0
	}
	fmt.Println(out + `"structured_output":` + answer + `}`)
	return 0
}

func readAll(f *os.File) string {
	var b strings.Builder
	buf := make([]byte, 32<<10)
	for {
		n, err := f.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}

// world is one isolated setup: a root of test repositories, a state folder, and the fake claude on PATH.
type world struct {
	t       *testing.T
	base    string
	root    string
	state   string
	fakeLog string
	env     []string
}

// supervisorVars is the documented set of session variables (arch.md Behavior), written out here apart from
// the production list.
var supervisorVars = []string{"CLAUDECODE", "CLAUDE_PID", "CLAUDE_EFFORT", "CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_MESSAGING_SOCKET",
	"CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_BRIDGE_SESSION_ID", "CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_EXECPATH", "CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS", "CODEX_CI",
	"CODEX_PERMISSION_PROFILE", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_SESSION_ID",
	"CODEX_THREAD_ID", "CODEX_TOOL_CALL_ID", "CODEX_VERSION", "CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS"}

func newWorld(t *testing.T) *world {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	w := &world{t: t, base: base, root: filepath.Join(base, "root"), state: filepath.Join(base, "state"),
		fakeLog: filepath.Join(base, "fakelog")}
	// A space in claude's path must not hide a stalled call from the stale-lock check.
	bin := filepath.Join(base, "fake bin")
	for _, d := range []string{w.root, w.fakeLog, bin} {
		must(t, os.MkdirAll(d, 0o755))
	}
	exe, err := os.Executable()
	must(t, err)
	must(t, os.Symlink(exe, filepath.Join(bin, "claude")))
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(supervisorVars, k) && !strings.HasPrefix(k, "REDE_") && !strings.HasPrefix(k, "GIT_") &&
			k != "PATH" {
			w.env = append(w.env, kv)
		}
	}
	w.env = append(w.env, "PATH="+bin+":"+os.Getenv("PATH"), "REDE_ROOT="+w.root, "REDE_STATE="+w.state,
		"REDE_FAKE_LOG="+w.fakeLog, "NO_COLOR=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.invalid")
	buildRoot(t, w, w.root)
	t.Cleanup(func() {
		// Leave no stalled fake behind, and make the state folder removable again.
		if b, err := os.ReadFile(filepath.Join(w.fakeLog, "stall.pids")); err == nil {
			for f := range strings.FieldsSeq(string(b)) {
				if pid, err := strconv.Atoi(f); err == nil {
					syscall.Kill(pid, syscall.SIGKILL)
				}
			}
		}
		filepath.WalkDir(w.state, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
	})
	return w
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, p, s string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, []byte(s), 0o644))
}

// git runs git in dir with w's environment.
func (w *world) git(dir string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = w.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

func (w *world) commit(dir, msg string) {
	w.git(dir, "add", "-A")
	w.git(dir, "commit", "-q", "-m", msg)
}

// buildRoot makes the test repositories under root: gavel with three releases and a tag on a side branch,
// the adopters alpha and beta, the non-adopter gamma, the child delta, and loose, which is no repository.
func buildRoot(t *testing.T, w *world, root string) {
	g := filepath.Join(root, "gavel")
	w.git(root, "init", "-q", "-b", "main", g)
	write(t, filepath.Join(g, "CHANGELOG.md"), "| Version | Summary |\n|---|---|\n| 1.3.0 | first |\n")
	write(t, filepath.Join(g, "history.md"), "# gavel History\n\n## v1.3.0\n\nDecisions:\n- OLD-DECISION\n")
	w.commit(g, "first release")
	w.git(g, "tag", "v1.3.0")
	w.git(g, "checkout", "-q", "-b", "side")
	write(t, filepath.Join(g, "side.txt"), "side\n")
	w.commit(g, "SIDE-COMMIT")
	w.git(g, "tag", "v1.3.5")
	w.git(g, "checkout", "-q", "main")
	write(t, filepath.Join(g, "CHANGELOG.md"), "| Version | Summary |\n|---|---|\n| 1.4.0 | Check size limit |\n"+
		"| 1.3.0 | first |\n")
	write(t, filepath.Join(g, "history.md"), "# gavel History\n\n## v1.4.0\n\nDecisions:\n"+
		"- The build refuses a check.sh over 40 code lines.\n  It counts no comment.\n\nRisks:\n"+
		"- A long script fails its first build.\n\n## v1.3.0\n\nDecisions:\n- OLD-DECISION\n")
	write(t, filepath.Join(g, "check.go"), "package gavel\n")
	w.commit(g, "Limit check.sh size")
	w.git(g, "tag", "v1.4.0")
	write(t, filepath.Join(g, "CHANGELOG.md"), "| Version | Summary |\n|---|---|\n| 1.5.0 | Later |\n"+
		"| 1.4.0 | Check size limit |\n| 1.3.0 | first |\n")
	w.commit(g, "Later release")
	w.git(g, "tag", "v1.5.0")

	a := filepath.Join(root, "alpha")
	w.git(root, "init", "-q", a)
	write(t, filepath.Join(a, "AGENTS.md"), "# AGENTS.md\n\n`gavel` v1.3.0 owns the text above\n")
	write(t, filepath.Join(a, "build.sh"), "#!/bin/sh\n_build_pin=v1.3.0\n")
	write(t, filepath.Join(a, "go.mod"), "module alpha\n")
	write(t, filepath.Join(a, "gavel", "check.sh"), "#!/bin/sh\n")
	write(t, filepath.Join(a, "gavel", "ac3-grow-check.md"), "# AC3 Grow check.sh to 60 code lines\n\n"+
		"## Status\n\n`PENDING` - waiting\n")
	write(t, filepath.Join(a, "plan.md"), "# Plan\n\n### Deferred\n\n- IE1: DEFERRED-MARK\n\n### Open\n\n"+
		"- IE2: ALPHA-IDEA\n  more text\n")
	write(t, filepath.Join(a, "secret.txt"), "OTHER-MARK\n")
	w.commit(a, "alpha")
	// The latest tag is the highest version reachable from HEAD: not the nearer v0.1.0, nor v2.0.0 on a side
	// branch.
	w.git(a, "tag", "v0.9.0")
	w.git(a, "checkout", "-q", "-b", "side")
	w.git(a, "commit", "-q", "--allow-empty", "-m", "side")
	w.git(a, "tag", "v2.0.0")
	w.git(a, "checkout", "-q", "-")
	w.git(a, "commit", "-q", "--allow-empty", "-m", "next")
	w.git(a, "tag", "v0.1.0")

	b := filepath.Join(root, "beta")
	w.git(root, "init", "-q", b)
	write(t, filepath.Join(b, "AGENTS.md"), "`gavel` v1.2.0 owns the text above\n")
	outside := filepath.Join(filepath.Dir(root), "outside-plan.md")
	write(t, outside, "### Open\n\n- IE1: OUTSIDE-MARK\n")
	must(t, os.Symlink(outside, filepath.Join(b, "plan.md")))
	w.commit(b, "beta")

	c := filepath.Join(root, "gamma")
	w.git(root, "init", "-q", c)
	write(t, filepath.Join(c, "AGENTS.md"), "No gavel line here.\n")
	write(t, filepath.Join(c, "plan.md"), "### Open\n\n- GAMMA-MARK\n")
	w.commit(c, "gamma")

	d := filepath.Join(root, "delta")
	w.git(root, "init", "-q", d)
	write(t, filepath.Join(d, "AGENTS.md"), "This repository is a gavel child repository. DELTA-MARK\n")
	write(t, filepath.Join(d, "build.sh"), "_build_pin=v1.3.0\n")
	w.commit(d, "delta")

	write(t, filepath.Join(root, "loose", "AGENTS.md"), "`gavel` v1.3.0 owns LOOSE-MARK\n")
	// broken has a .git entry but is no work tree.
	write(t, filepath.Join(root, "broken", ".git"), "")
	write(t, filepath.Join(root, "broken", "AGENTS.md"), "`gavel` v1.3.0 owns BROKEN-MARK\n")
}

// redeIn runs this binary as rede in dir, with extra variables, and returns stdout, stderr and the exit code.
func (w *world) redeIn(dir string, extra []string, args ...string) (string, string, int) {
	w.t.Helper()
	exe, err := os.Executable()
	must(w.t, err)
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Env = append(append(append([]string{}, w.env...), extra...), "REDE_TEST_ROLE=rede")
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

// ok runs rede in the root and fails the test unless it exits 0.
func (w *world) ok(extra []string, args ...string) string {
	w.t.Helper()
	out, errs, code := w.redeIn(w.root, extra, args...)
	if code != 0 {
		w.t.Fatalf("rede %v: exit %d\nstdout: %s\nstderr: %s", args, code, out, errs)
	}
	return out
}

// fails runs rede in the root and returns its stderr, failing the test unless it exits 1.
func (w *world) fails(extra []string, args ...string) string {
	w.t.Helper()
	out, errs, code := w.redeIn(w.root, extra, args...)
	if code != 1 {
		w.t.Fatalf("rede %v: exit %d, want 1\nstdout: %s\nstderr: %s", args, code, out, errs)
	}
	return errs
}

// calls returns the fake's records, oldest first.
func (w *world) calls() []fakeRecord {
	files, _ := filepath.Glob(filepath.Join(w.fakeLog, "call-*.json"))
	sort.Strings(files)
	var out []fakeRecord
	for _, f := range files {
		var r fakeRecord
		b, _ := os.ReadFile(f)
		must(w.t, json.Unmarshal(b, &r))
		out = append(out, r)
	}
	return out
}

// lastInput returns the last call's input.
func (w *world) lastInput() string {
	c := w.calls()
	if len(c) == 0 {
		w.t.Fatal("no call was made")
	}
	return c[len(c)-1].Input
}

func (w *world) eventDir(root, tag string) string {
	return filepath.Join(w.state, "events", notes.RootKey(root), "gavel@"+tag)
}

// notesOf returns the notes of root's event at tag.
func (w *world) notesOf(root, tag string) []notes.Note {
	files, _ := filepath.Glob(filepath.Join(w.eventDir(root, tag), "*.json"))
	var out []notes.Note
	for _, f := range files {
		var n notes.Note
		b, _ := os.ReadFile(f)
		must(w.t, json.Unmarshal(b, &n))
		out = append(out, n)
	}
	return out
}

// logEntries returns the log's entries.
func (w *world) logEntries() []notes.Entry {
	w.t.Helper()
	out, err := notes.Store{Dir: w.state}.Entries()
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// checkCallLines checks that the log has n call starts, each with one matching end, and that each logs the
// last call's input bytes.
func (w *world) checkCallLines(n int) {
	w.t.Helper()
	starts, ends := map[string]int{}, map[string]int{}
	for _, e := range w.logEntries() {
		switch e.Kind {
		case notes.KindCallStart:
			starts[e.Call]++
		case notes.KindCallEnd:
			ends[e.Call]++
		default:
			continue
		}
		if e.InputBytes != len(w.lastInput()) {
			w.t.Errorf("%s logs %d input bytes, want %d", e.Kind, e.InputBytes, len(w.lastInput()))
		}
	}
	ok := len(starts) == n && len(ends) == n
	for id := range starts {
		ok = ok && starts[id] == 1 && ends[id] == 1
	}
	if !ok {
		w.t.Errorf("call starts %v, ends %v, want %d calls with one of each", starts, ends, n)
	}
}

func (w *world) countLog(kind string) int {
	n := 0
	for _, e := range w.logEntries() {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// answer returns the variable that makes the fake answer with notes.
func answer(notes ...string) []string {
	return []string{`REDE_FAKE_ANSWER={"notes":[` + strings.Join(notes, ",") + `]}`}
}

// note is one proposed note in a fake answer.
func note(target, reason string, evidence ...string) string {
	ids := make([]string, len(evidence))
	for i, e := range evidence {
		ids[i] = `"{{id:` + e + `}}"`
	}
	return fmt.Sprintf(`{"target":%q,"reason":%q,"step":"Update alpha","evidence":[%s]}`, target, reason,
		strings.Join(ids, ","))
}

// valid is a note for alpha that passes the check.
var valid = note("alpha", "alpha plans to grow check.sh past the new limit", "gavel/history.md:6",
	"alpha/gavel/ac3-grow-check.md")

func TestEventSendsTheFactsInScopeAndNothingElse(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// Git variables from the caller point no read at another repository.
	gammaGit := filepath.Join(w.root, "gamma", ".git")
	w.ok([]string{"GIT_DIR=" + gammaGit, "GIT_WORK_TREE=" + filepath.Join(w.root, "gamma")},
		"event", "gavel", "v1.4.0")
	in := w.lastInput()
	for _, want := range []string{
		"Release: gavel v1.4.0 (previous release: v1.3.0)", "Adopters: alpha, beta\n",
		"] gavel/CHANGELOG.md:3 at v1.4.0\n| 1.4.0 | Check size limit |",
		"] gavel/history.md:6 at v1.4.0\nDecisions: - The build refuses a check.sh over 40 code lines.\n  It counts no comment.",
		"Risks: - A long script fails its first build.",
		"] git -C gavel log --format='%h %s' v1.3.0..v1.4.0\n", "Limit check.sh size",
		"] git -C gavel diff --name-only v1.3.0 v1.4.0\nCHANGELOG.md\ncheck.go\nhistory.md",
		"] alpha/AGENTS.md:3 at HEAD ", "`gavel` v1.3.0 owns the text above",
		"] alpha/build.sh:2 at HEAD ", "_build_pin=v1.3.0", "latest tag: v0.9.0\n", "go.mod: a Go project",
		"] alpha/gavel/ (its file names)\ngavel/ac3-grow-check.md\ngavel/check.sh",
		"AC file gavel/ac3-grow-check.md: # AC3 Grow check.sh to 60 code lines\nStatus: `PENDING` - waiting",
		"] alpha/plan.md:9 at HEAD ", "- IE2: ALPHA-IDEA\n  more text",
		"] beta/AGENTS.md:1 at HEAD ", "not a Go, Rust or Swift project",
	} {
		if !strings.Contains(in, want) {
			t.Errorf("the input lacks %q", want)
		}
	}
	for _, not := range []string{"OLD-DECISION", "SIDE-COMMIT", "side.txt", "DEFERRED-MARK", "OTHER-MARK",
		"GAMMA-MARK", "DELTA-MARK", "OUTSIDE-MARK", "LOOSE-MARK", "BROKEN-MARK", "# Adopter gamma",
		"# Adopter delta"} {
		if strings.Contains(in, not) {
			t.Errorf("the input holds %q", not)
		}
	}
}

func TestEventWritesTheNoteTheModelNames(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	out := w.ok(answer(valid), "event", "gavel", "v1.4.0")
	ns := w.notesOf(w.root, "v1.4.0")
	if len(ns) != 1 {
		t.Fatalf("notes %v", ns)
	}
	n := ns[0]
	if !notes.ValidID(n.ID) || n.Target != "alpha" || n.Source != "gavel" || n.Tag != "v1.4.0" ||
		n.Event != "gavel v1.4.0 release" || n.State != "open" || n.Step != "Update alpha" || n.Root != w.root ||
		time.Since(n.Time) > time.Minute || n.Reason != "alpha plans to grow check.sh past the new limit" {
		t.Errorf("note %+v", n)
	}
	if len(n.Evidence) != 2 || !strings.HasPrefix(n.Evidence[0].Source, "gavel/history.md:6 at v1.4.0") ||
		!strings.Contains(n.Evidence[0].Text, "40 code lines") || !strings.Contains(n.Evidence[1].Text, "AC3 Grow") {
		t.Errorf("evidence %+v", n.Evidence)
	}
	if !strings.Contains(out, "gavel v1.4.0: 1 notes, 0 dropped, cost $0.25") || !strings.Contains(out, n.ID+" for alpha") {
		t.Errorf("stdout %q", out)
	}
}

func TestEventDropsEachNoteThatFailsTheCheck(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		notes []string
		cause string
	}{
		{"non-adopter", []string{note("gamma", "r", "gavel/history.md:6")}, `"gamma" is not an adopter`},
		{"child", []string{note("delta", "r", "gavel/history.md:6")}, `"delta" is not an adopter`},
		{"source", []string{note("gavel", "r", "gavel/history.md:6")}, `"gavel" is not an adopter`},
		{"twice", []string{valid, valid}, "alpha is named 2 times"},
		{"blank", []string{note("alpha", "  ", "gavel/history.md:6", "alpha/gavel/ac3")}, "the reason is blank"},
		{"no release side", []string{note("alpha", "r", "alpha/gavel/ac3")}, "cites no fact of the release"},
		{"no target side", []string{note("alpha", "r", "gavel/history.md:6")}, "cites no fact of alpha other"},
		{"version and pin only", []string{note("alpha", "r", "gavel/history.md:6", "alpha/AGENTS.md",
			"alpha/build.sh")}, "cites no fact of alpha other"},
		{"unknown", []string{note("alpha", "r", "gavel/history.md:6", "alpha/gavel/ac3", "NO-SUCH-SOURCE")},
			"cites F-missing, a fact rede did not send"},
		{"other adopter", []string{note("alpha", "r", "gavel/history.md:6", "alpha/gavel/ac3", "beta/AGENTS.md")},
			"a fact of beta"},
		{"none", []string{note("alpha", "r")}, "cites no fact of the release"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.ok(answer(c.notes...), "event", "gavel", "v1.4.0")
			if n := w.notesOf(w.root, "v1.4.0"); len(n) != 0 {
				t.Errorf("wrote %d notes", len(n))
			}
			var causes []string
			for _, e := range w.logEntries() {
				if e.Kind == notes.KindDrop {
					causes = append(causes, e.Cause)
				}
			}
			if len(causes) != len(c.notes) || !strings.Contains(causes[0], c.cause) {
				t.Errorf("drops %q, want %q", causes, c.cause)
			}
		})
	}
}

func TestTheCallIsReadOnlyToolFreeAndAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var extra []string
	for _, k := range append(slices.Clone(supervisorVars), "REDE_SESSION") {
		extra = append(extra, k+"=supervisor-value")
	}
	w.ok(extra, "event", "gavel", "v1.4.0")
	c := w.calls()[0]
	w.checkCallLines(1)
	want := []string{"-p", "--output-format", "json", "--tools", "", "--safe-mode", "--permission-mode", "plan",
		"--setting-sources", "", "--strict-mcp-config", "--no-session-persistence", "--disable-slash-commands",
		"--model", "opus", "--max-budget-usd", "2", "--json-schema", notes.Schema, "--system-prompt", systemPrompt}
	if !slices.Equal(c.Args, want) {
		t.Errorf("args %q", c.Args)
	}
	// The call's folder sits under the state folder, so rede writes nowhere else.
	if len(c.Files) != 0 || filepath.Dir(c.Dir) != filepath.Join(w.state, "calls") ||
		!strings.HasPrefix(filepath.Base(c.Dir), "call-") {
		t.Errorf("call folder %s holds %v", c.Dir, c.Files)
	}
	if _, err := os.Stat(c.Dir); err == nil {
		t.Errorf("call folder %s remains", c.Dir)
	}
	for _, kv := range c.Env {
		if k, _, _ := strings.Cut(kv, "="); slices.Contains(supervisorVars, k) || k == "REDE_SESSION" {
			t.Errorf("%s reached the call", k)
		}
	}
}

// writeLog replaces w's log with n finished calls dated at.
func (w *world) writeLog(n int, at time.Time) {
	s := notes.Store{Dir: w.state}
	must(w.t, os.MkdirAll(w.state, 0o700))
	os.Remove(filepath.Join(w.state, "log.jsonl"))
	for i := range n {
		must(w.t, s.Append(notes.Entry{Time: at, Kind: notes.KindCallStart, Call: fmt.Sprint("c", i)}))
		must(w.t, s.Append(notes.Entry{Time: at, Kind: notes.KindCallEnd, Call: fmt.Sprint("c", i)}))
	}
}

func TestTheDailyCapRefusesTheCallAndALaterDayRunsIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.writeLog(20, time.Now())
	errs := w.fails(nil, "event", "gavel", "v1.4.0")
	if !strings.Contains(errs, "daily cap of 20 calls is reached") || len(w.calls()) != 0 ||
		w.countLog(notes.KindRefusal) != 1 {
		t.Errorf("cap: %q, %d calls, %d refusals", errs, len(w.calls()), w.countLog(notes.KindRefusal))
	}
	w.writeLog(20, time.Now().AddDate(0, 0, -1))
	w.ok(nil, "event", "gavel", "v1.4.0")
	if len(w.calls()) != 1 {
		t.Error("the event did not run a day later")
	}
}

func TestFactsPastTheCapRefuseTheEvent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for i := range 700 {
		write(t, filepath.Join(w.root, "alpha", "gavel", fmt.Sprintf("%03d-%s", i, strings.Repeat("n", 100))), "")
	}
	errs := w.fails(nil, "event", "gavel", "v1.4.0")
	if !strings.Contains(errs, "do not fit the input") || len(w.calls()) != 0 || w.countLog(notes.KindRefusal) != 1 {
		t.Errorf("%q, %d calls", errs, len(w.calls()))
	}
}

// waitFile waits up to ten seconds for p to exist.
func waitFile(t *testing.T, p string) {
	t.Helper()
	for range 200 {
		if _, err := os.Stat(p); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s did not appear", p)
}

// gone waits up to five seconds for pid to end.
func gone(pid int) bool {
	for range 100 {
		if syscall.Kill(pid, 0) != nil {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func stallPids(t *testing.T, w *world) []int {
	b, err := os.ReadFile(filepath.Join(w.fakeLog, "stall.pids"))
	must(t, err)
	var pids []int
	for f := range strings.FieldsSeq(string(b)) {
		p, _ := strconv.Atoi(f)
		pids = append(pids, p)
	}
	return pids
}

func TestAnEventRunsOnceAndOneAtATime(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// A done event with no notes is refused, with no second call.
	w.ok(nil, "event", "gavel", "v1.3.0")
	// The first release has no previous one, so its facts leave out commits and files.
	if in := w.lastInput(); !strings.Contains(in, "(previous release: none)") || strings.Contains(in, "git -C gavel") {
		t.Errorf("first release input:\n%s", in)
	}
	if errs := w.fails(nil, "event", "gavel", "v1.3.0"); !strings.Contains(errs, "is done for") ||
		w.countLog(notes.KindCallStart) != 1 {
		t.Errorf("done: %q", errs)
	}
	// A call that outlives its killed rede keeps others out until its deadline, then the next run ends it.
	exe, err := os.Executable()
	must(t, err)
	first := exec.Command(exe, "event", "gavel", "v1.4.0")
	first.Dir = w.root
	first.Env = append(append([]string{}, w.env...), "REDE_TEST_ROLE=rede", "REDE_FAKE_MODE=stall",
		"REDE_TEST_CALL_TIMEOUT=3s")
	must(t, first.Start())
	start := time.Now()
	waitFile(t, filepath.Join(w.fakeLog, "stall.pids"))
	errs := w.fails(nil, "event", "gavel", "v1.4.0")
	if !strings.Contains(errs, "another rede event is running") || !strings.Contains(errs, "rerun after that") {
		t.Errorf("busy: %q", errs)
	}
	first.Process.Kill()
	first.Wait()
	if errs := w.fails(nil, "event", "gavel", "v1.4.0"); !strings.Contains(errs, "another rede event is running") {
		t.Errorf("busy after the kill: %q", errs)
	}
	if _, err := os.Stat(w.eventDir(w.root, "v1.4.0")); err == nil {
		t.Error("a killed run left its event folder")
	}
	time.Sleep(time.Until(start.Add(3500 * time.Millisecond)))
	w.ok(nil, "event", "gavel", "v1.4.0")
	for _, pid := range stallPids(t, w) {
		if !gone(pid) {
			t.Errorf("stalled process %d still runs", pid)
		}
	}
	if _, err := os.Stat(w.eventDir(w.root, "v1.4.0")); err != nil {
		t.Errorf("the retry did not publish: %v", err)
	}
	if tmps, _ := filepath.Glob(filepath.Join(w.state, "events", "*", ".tmp-*")); len(tmps) != 0 {
		t.Errorf("leftover %v", tmps)
	}
	// The killed run's call folder is gone too.
	if calls, err := os.ReadDir(filepath.Join(w.state, "calls")); err == nil && len(calls) != 0 {
		t.Errorf("leftover call folders %v", calls)
	}
}

func TestAReleaseFileGitCannotReadStopsTheEvent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	g := filepath.Join(w.root, "gavel")
	blob := strings.TrimSpace(w.git(g, "rev-parse", "v1.4.0:CHANGELOG.md"))
	// gavel becomes a partial clone of a local remote that would serve the v1.4.0 CHANGELOG.md blob it lacks.
	remote := filepath.Join(w.base, "gavel.git")
	w.git(w.base, "clone", "-q", "--bare", g, remote)
	w.git(remote, "config", "uploadpack.allowFilter", "true")
	w.git(remote, "config", "uploadpack.allowAnySHA1InWant", "true")
	must(t, os.RemoveAll(g))
	w.git(w.base, "clone", "-q", "--filter=blob:none", "file://"+remote, g)
	has := func(obj string) bool {
		cmd := exec.Command("git", "-C", g, "cat-file", "-e", obj)
		cmd.Env = append(append([]string{}, w.env...), "GIT_NO_LAZY_FETCH=1")
		return cmd.Run() == nil
	}
	if has(blob) {
		t.Fatal("the partial clone already has the blob")
	}
	errs := w.fails(nil, "event", "gavel", "v1.4.0")
	if !strings.Contains(errs, "cannot read CHANGELOG.md of gavel v1.4.0") || !strings.Contains(errs, "can run again") {
		t.Errorf("stderr %q", errs)
	}
	if has(blob) {
		t.Error("rede fetched the missing blob")
	}
	if _, err := os.Stat(w.eventDir(w.root, "v1.4.0")); err == nil {
		t.Error("the event is done")
	}
	// A first release whose root tree is gone stops too, rather than reading as a release with no files.
	w2 := newWorld(t)
	g2 := filepath.Join(w2.root, "gavel")
	tree := strings.TrimSpace(w2.git(g2, "rev-parse", "v1.3.0^{tree}"))
	must(t, os.Remove(filepath.Join(g2, ".git", "objects", tree[:2], tree[2:])))
	if errs := w2.fails(nil, "event", "gavel", "v1.3.0"); !strings.Contains(errs, "cannot read the root folder of gavel v1.3.0") {
		t.Errorf("stderr %q", errs)
	}
	if _, err := os.Stat(w2.eventDir(w2.root, "v1.3.0")); err == nil {
		t.Error("the first release's event is done")
	}
	for _, x := range []*world{w, w2} {
		if len(x.calls()) != 0 || x.countLog(notes.KindCallStart) != 0 {
			t.Error("rede made a call")
		}
	}
}

func TestAFailedCallWritesNoNoteAndLogsTheError(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{
		"exit":      "exited with status 4; its stderr ends: broke",
		"text":      "printed no JSON result",
		"error":     "reported an error",
		"prose":     "did not match the notes schema",
		"stall":     "ran past its time limit",
		"wrongcase": "the answer is not a notes list",
		"nullstep":  "has a step that is not a string",
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			extra := []string{"REDE_FAKE_MODE=" + mode, "REDE_TEST_CALL_TIMEOUT=1s"}
			switch mode {
			case "wrongcase":
				extra = []string{`REDE_FAKE_ANSWER={"NOTES":[]}`}
			case "nullstep":
				extra = []string{`REDE_FAKE_ANSWER={"notes":[{"target":"alpha","reason":"r","step":null,` +
					`"evidence":["{{id:gavel/history.md:6}}","{{id:alpha/gavel/ac3}}"]}]}`}
			}
			errs := w.fails(extra, "event", "gavel", "v1.4.0")
			if !strings.Contains(errs, want) || !strings.Contains(errs, "can run again") {
				t.Errorf("stderr %q", errs)
			}
			if _, err := os.Stat(w.eventDir(w.root, "v1.4.0")); err == nil {
				t.Error("a failed call published its event")
			}
			logged := false
			for _, e := range w.logEntries() {
				logged = logged || (e.Kind == notes.KindCallEnd && strings.Contains(e.Error, want))
			}
			if !logged {
				t.Error("the error is not in the log")
			}
			w.checkCallLines(1)
			if mode == "stall" {
				for _, pid := range stallPids(t, w) {
					if !gone(pid) {
						t.Errorf("process %d still runs", pid)
					}
				}
			}
		})
	}
}

func TestEventRefusesAnythingButAGavelRelease(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, c := range []struct {
		args  []string
		extra []string
		want  string
	}{
		{[]string{"nod", "v1.4.0"}, nil, "only gavel releases"},
		{[]string{"gavel", "v9.9.9"}, nil, "gavel has no tag v9.9.9"},
		{[]string{"gavel", "main"}, nil, "not a release tag"},
		{[]string{"gavel", "v1.4.0"}, []string{"REDE_ROOT=" + w.fakeLog}, "is not the top folder of a Git repository"},
	} {
		if errs := w.fails(c.extra, append([]string{"event"}, c.args...)...); !strings.Contains(errs, c.want) {
			t.Errorf("%v: %q", c.args, errs)
		}
	}
	if len(w.calls()) != 0 {
		t.Error("a refused event made a call")
	}
}

func TestNotesPrintsEachSessionItsUnseenNotes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok(answer(valid, note("beta", "beta needs it", "gavel/history.md:6", "beta/ (the files")), "event", "gavel", "v1.4.0")
	sub := filepath.Join(w.root, "alpha", "gavel")
	notesIn := func(dir string, extra ...string) string {
		t.Helper()
		out, errs, code := w.redeIn(dir, extra, "notes")
		if code != 0 || errs != "" {
			t.Fatalf("notes in %s: %d %q", dir, code, errs)
		}
		return out
	}
	first := notesIn(sub, "CLAUDE_CODE_SESSION_ID=s1")
	if !strings.Contains(first, "Why: alpha plans to grow") || !strings.Contains(first, "gavel/history.md:6 at v1.4.0") ||
		!strings.Contains(first, "rede close ") || strings.Contains(first, "beta needs it") {
		t.Errorf("first read %q", first)
	}
	if out := notesIn(sub, "CLAUDE_CODE_SESSION_ID=s1"); out != "" {
		t.Errorf("second read %q", out)
	}
	if out := notesIn(sub, "CLAUDE_CODE_SESSION_ID=s2"); out != first {
		t.Errorf("another session %q", out)
	}
	if out, errs, code := w.redeIn(sub, []string{"CLAUDE_CODE_SESSION_ID=s1"}, "notes", "-a"); out != first ||
		code != 0 || errs != "" {
		t.Errorf("-a: %d %q %q", code, out, errs)
	}
	// A relative root is taken from the working folder.
	if out := notesIn(sub, "REDE_ROOT=../..", "CLAUDE_CODE_SESSION_ID=s4"); out != first {
		t.Errorf("relative root %q", out)
	}
	// Git variables from the caller do not make alpha's folder read as beta.
	beta := filepath.Join(w.root, "beta")
	if out := notesIn(sub, "GIT_DIR="+filepath.Join(beta, ".git"), "GIT_WORK_TREE="+beta,
		"CLAUDE_CODE_SESSION_ID=s5"); out != first {
		t.Errorf("with beta's Git variables %q", out)
	}
	if out := notesIn(sub, "CLAUDE_CODE_SESSION_ID=s1", "REDE_SESSION=r1"); out != first {
		t.Errorf("REDE_SESSION did not win: %q", out)
	}
	if out := notesIn(sub, "CODEX_THREAD_ID=r1", "REDE_SESSION=r1"); out != "" {
		t.Errorf("REDE_SESSION r1 again %q", out)
	}
	for range 2 {
		if notesIn(sub) != first {
			t.Error("with no session, a run did not print the notes")
		}
	}
	if notesIn(sub, "CODEX_THREAD_ID=s3") != first || !strings.Contains(notesIn(filepath.Join(w.root, "beta"),
		"CODEX_THREAD_ID=s3"), "beta needs it") {
		t.Error("one session in two repositories missed a note")
	}
	if out, errs, code := w.redeIn(w.base, nil, "notes"); code != 1 || !strings.Contains(errs, "not in a repository directly under") {
		t.Errorf("outside: %d %q %q", code, out, errs)
	}
	// A second root shares the state folder; the same tag and target there give a note of its own.
	root2 := filepath.Join(w.base, "root2")
	must(t, os.MkdirAll(root2, 0o755))
	buildRoot(t, w, root2)
	r2 := []string{"REDE_ROOT=" + root2}
	w.ok(append(r2, answer(valid)...), "event", "gavel", "v1.4.0")
	in2 := notesIn(filepath.Join(root2, "alpha"), "REDE_ROOT="+root2, "CLAUDE_CODE_SESSION_ID=s1")
	ids := w.notesOf(root2, "v1.4.0")
	if len(ids) != 1 || !strings.Contains(in2, ids[0].ID) || strings.Contains(first, ids[0].ID) {
		t.Errorf("second root: %q", in2)
	}
}

func TestCloseClosesANoteOnceAndTheNextEventSeesIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok(answer(valid), "event", "gavel", "v1.4.0")
	id := w.notesOf(w.root, "v1.4.0")[0].ID
	alpha := filepath.Join(w.root, "alpha")
	if out, errs, code := w.redeIn(alpha, nil, "close", id, "useful", "updated", "check.sh"); code != 0 ||
		out != "closed note "+id+" as useful\n" {
		t.Fatalf("close: %d %q %q", code, out, errs)
	}
	if out, _, _ := w.redeIn(alpha, nil, "notes", "-a"); out != "" {
		t.Errorf("a closed note printed: %q", out)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{id, "wrong", "late"}, "was closed on"},
		{[]string{"000000000000", "useful", "x"}, "no note 000000000000"},
		{[]string{"zz", "useful", "x"}, "is not a note ID"},
		{[]string{id, "maybe", "x"}, "useful or wrong"},
	} {
		if errs := w.fails(nil, append([]string{"close"}, c.args...)...); !strings.Contains(errs, c.want) {
			t.Errorf("close %v: %q", c.args, errs)
		}
	}
	n := w.notesOf(w.root, "v1.4.0")[0]
	if n.State != "closed" || n.Closed.As != "useful" || n.Closed.Reason != "updated check.sh" || n.Closed.Repo != "alpha" {
		t.Errorf("closed note %+v %+v", n, n.Closed)
	}
	w.ok(nil, "event", "gavel", "v1.5.0")
	if in := w.lastInput(); !strings.Contains(in, "] rede note "+id+"\nA note from gavel v1.4.0 release was closed as "+
		"useful: updated check.sh\nThe note said: alpha plans to grow") {
		t.Errorf("the next event lacks the close:\n%s", in)
	}
}

func TestLogSumsEventsCallsNotesAndSpend(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.ok(answer(valid, note("gamma", "r", "gavel/history.md:6")), "event", "gavel", "v1.4.0")
	id := w.notesOf(w.root, "v1.4.0")[0].ID
	w.ok(nil, "close", id, "wrong", "does not apply")
	w.fails([]string{"REDE_FAKE_MODE=error", "REDE_FAKE_COST=0.5"}, "event", "gavel", "v1.5.0")
	s := notes.Store{Dir: w.state}
	must(t, s.Append(notes.Entry{Time: time.Now(), Kind: notes.KindCallStart, Call: "killed"}))
	// A run stopped between its rename and its log line: the next run logs that event once.
	must(t, os.MkdirAll(w.eventDir(w.root, "v1.3.5"), 0o700))
	w.ok(nil, "event", "gavel", "v1.3.0")
	w.fails(nil, "event", "gavel", "v1.3.0")
	got := w.ok(nil, "log")
	want := "events          3\ncalls           4 (1 of unknown cost)\ncalls refused   0\nnotes written   1\n" +
		"notes dropped   1\nnotes open      0\nclosed useful   0\nclosed wrong    1\nspend           $1.00\n"
	if got != want {
		t.Errorf("log\n%s\nwant\n%s", got, want)
	}
	published := map[string]string{}
	for _, e := range w.logEntries() {
		if e.Kind == notes.KindEvent {
			b, _ := json.Marshal(e.Notes)
			published[e.Event] += string(b)
		}
	}
	if published["gavel@v1.4.0"] != `["`+id+`"]` || published["gavel@v1.3.0"] != "[]" || published["gavel@v1.3.5"] != "[]" {
		t.Errorf("published %v", published)
	}
}

// hashTree returns a hash of every file under dir, .git included.
func hashTree(dir string) map[string]string {
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			sum := sha256.Sum256(b)
			out[p] = hex.EncodeToString(sum[:])
		}
		return nil
	})
	return out
}

func TestEventChangesNoRepositoryAndNamesWorkingTreeText(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	alpha := filepath.Join(w.root, "alpha")
	write(t, filepath.Join(alpha, "staged.txt"), "staged\n")
	w.git(alpha, "add", "staged.txt")
	write(t, filepath.Join(alpha, "untracked.txt"), "new\n")
	write(t, filepath.Join(alpha, "plan.md"), "### Open\n\n- IE2: ALPHA-IDEA\n- IE3: DIRTY-IDEA\n")
	before := hashTree(w.root)
	w.ok(nil, "event", "gavel", "v1.4.0")
	if !maps.Equal(before, hashTree(w.root)) {
		t.Error("the event changed a file under the root")
	}
	if !regexp.MustCompile(`\] alpha/plan\.md:4 in the working tree, sha256 [0-9a-f]{12}\n- IE3: DIRTY-IDEA`).
		MatchString(w.lastInput()) {
		t.Errorf("dirty line not named as working tree:\n%s", w.lastInput())
	}
	// A session value with path parts keeps its seen set inside the state folder.
	w.ok(answer(note("alpha", "r", "gavel/CHANGELOG.md", "alpha/gavel/ac3")), "event", "gavel", "v1.5.0")
	_, _, code := w.redeIn(alpha, []string{"REDE_SESSION=../../../escape/x"}, "notes")
	seen, _ := filepath.Glob(filepath.Join(w.state, "seen", "*.json"))
	if code != 0 || len(seen) != 1 {
		t.Errorf("seen sets %v", seen)
	}
	if _, err := os.Stat(filepath.Join(w.base, "escape")); err == nil {
		t.Error("a seen set left the state folder")
	}
}

func TestASessionThatCannotWriteTheStateFolderStillReadsNotes(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root can write any folder")
	}
	w := newWorld(t)
	w.ok(answer(valid), "event", "gavel", "v1.4.0")
	id := w.notesOf(w.root, "v1.4.0")[0].ID
	filepath.WalkDir(w.state, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(p, 0o500)
		}
		return nil
	})
	alpha := filepath.Join(w.root, "alpha")
	for range 2 {
		out, errs, code := w.redeIn(alpha, []string{"CODEX_THREAD_ID=c1"}, "notes")
		if code != 0 || !strings.Contains(out, id) || strings.Count(errs, "\n") != 1 ||
			!strings.Contains(errs, "could not save which notes this session has seen") {
			t.Errorf("notes: %d %q %q", code, out, errs)
		}
	}
	if _, errs, code := w.redeIn(filepath.Join(w.root, "beta"), []string{"CODEX_THREAD_ID=c1"}, "notes"); code != 0 || errs != "" {
		t.Errorf("no notes printed, yet: %d %q", code, errs)
	}
	if _, errs, code := w.redeIn(alpha, nil, "close", id, "useful", "x"); code != 1 || !strings.Contains(errs, w.state) ||
		!strings.Contains(errs, "approval to leave its sandbox") {
		t.Errorf("close: %d %q", code, errs)
	}
}

func TestRemovedCommandsAreUnknownAndOldStateIsKept(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, cmd := range []string{"start", "send", "wait", "answer", "list", "stop", "serve"} {
		if _, errs, code := w.redeIn(w.root, nil, cmd); code != 2 || !strings.Contains(errs, "unknown command") {
			t.Errorf("%s: %d %q", cmd, code, errs)
		}
	}
	legacy := map[string]string{"sessions/app1/record.json": `{"name":"app1"}`, "host.lock": "", "host.pid": "123\n"}
	for p, s := range legacy {
		write(t, filepath.Join(w.state, p), s)
	}
	w.ok(answer(valid), "event", "gavel", "v1.4.0")
	id := w.notesOf(w.root, "v1.4.0")[0].ID
	w.redeIn(filepath.Join(w.root, "alpha"), []string{"REDE_SESSION=x"}, "notes")
	w.ok(nil, "close", id, "useful", "x")
	w.ok(nil, "log")
	for p, s := range legacy {
		if b, err := os.ReadFile(filepath.Join(w.state, p)); err != nil || string(b) != s {
			t.Errorf("%s changed: %q %v", p, b, err)
		}
	}
}

func TestHelpAndVersion(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	plain := renderHelp(false)
	for _, flag := range []string{"help", "-h", "-?", "--help"} {
		if out := w.ok(nil, flag); out != plain {
			t.Errorf("rede %s printed other help", flag)
		}
	}
	for _, flag := range []string{"version", "-v", "--version"} {
		if out := w.ok(nil, flag); out != "rede v"+programVersion+"\n" {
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
		"\n  event REPO TAG\n", "\n  notes [-a]\n", "\n  close ID useful|wrong REASON\n", "\n  log\n",
		"\n  help\n", "\n  version\n", "  -a, --all ", "  -v, --version ", "  -h, -?, --help ",
		"Change no files.", "REDE_ROOT", "REDE_STATE", "REDE_SESSION"} {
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
	for _, args := range [][]string{{"bogus"}, {"event", "gavel"}, {"notes", "-x"}, {"close", "id"}} {
		if _, errs, code := w.redeIn(w.root, nil, args...); code != 2 || !strings.Contains(errs, "rede help") {
			t.Errorf("%v: %d %q", args, code, errs)
		}
	}
}
