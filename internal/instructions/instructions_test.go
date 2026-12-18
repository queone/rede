package instructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRootFilePrefersClaudeMD(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if got := RootFile(repo); got != "" {
		t.Errorf("empty repo: %q", got)
	}
	write(t, filepath.Join(repo, "AGENTS.md"), "a")
	if got := RootFile(repo); got != "AGENTS.md" {
		t.Errorf("AGENTS.md only: %q", got)
	}
	write(t, filepath.Join(repo, "CLAUDE.md"), "c")
	if got := RootFile(repo); got != "CLAUDE.md" {
		t.Errorf("both: %q", got)
	}
}

func TestBuildResolvesRelativeNestedAndCyclicImports(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	repo := filepath.Join(base, "parent", "repo")
	write(t, filepath.Join(base, "parent", "AGENTS.md"), "PARENT-A @repo/CLAUDE.md\n")
	write(t, filepath.Join(base, "parent", "CLAUDE.md"), "PARENT-C\n")
	write(t, filepath.Join(repo, "CLAUDE.md"), "ROOT @docs/one.md and @../AGENTS.md.\n")
	// one.md imports two.md relative to its own folder; two.md imports one.md back.
	write(t, filepath.Join(repo, "docs", "one.md"), "ONE\n@sub/two.md\n")
	write(t, filepath.Join(repo, "docs", "sub", "two.md"), "TWO @../one.md\n")
	text, sources, err := Build(repo, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range sources {
		rel, _ := filepath.Rel(base, s.Path)
		names = append(names, rel)
	}
	want := "parent/repo/CLAUDE.md parent/repo/docs/one.md parent/repo/docs/sub/two.md parent/AGENTS.md"
	if strings.Join(names, " ") != want {
		t.Errorf("sources = %s\nwant %s", strings.Join(names, " "), want)
	}
	for _, mark := range []string{"ROOT", "ONE", "TWO", "PARENT-A"} {
		if strings.Count(text, mark) != 1 {
			t.Errorf("%s appears %d times", mark, strings.Count(text, mark))
		}
	}
	if strings.Contains(text, "PARENT-C") {
		t.Error("an unimported parent file is in the instructions")
	}
}

func TestBuildDropsARemovedImportOnTheNextBuild(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	write(t, filepath.Join(base, "AGENTS.md"), "PARENT-A\n")
	write(t, filepath.Join(repo, "CLAUDE.md"), "@../AGENTS.md\n")
	text, _, err := Build(repo, "")
	if err != nil || !strings.Contains(text, "PARENT-A") {
		t.Fatalf("with the import: %v\n%s", err, text)
	}
	write(t, filepath.Join(repo, "CLAUDE.md"), "no import\n")
	text, _, err = Build(repo, "")
	if err != nil || strings.Contains(text, "PARENT-A") {
		t.Errorf("after removing the import: %v\n%s", err, text)
	}
}

func TestBuildAddsTheUserGlobalInstructionsFirst(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	home := filepath.Join(base, "claude-home")
	write(t, filepath.Join(repo, "AGENTS.md"), "REPO\n")
	write(t, filepath.Join(home, "CLAUDE.md"), "USER-CLAUDE\n")
	write(t, filepath.Join(home, "rules", "b.md"), "RULE-B\n")
	write(t, filepath.Join(home, "rules", "a", "a.md"), "RULE-A\n")
	write(t, filepath.Join(home, "rules", "notes.txt"), "NOT-A-RULE\n")
	text, sources, err := Build(repo, home)
	if err != nil {
		t.Fatal(err)
	}
	order := []string{"USER-CLAUDE", "RULE-A", "RULE-B", "REPO"}
	last := -1
	for _, mark := range order {
		i := strings.Index(text, mark)
		if i <= last {
			t.Errorf("%s out of order in:\n%s", mark, text)
		}
		last = i
	}
	if strings.Contains(text, "NOT-A-RULE") {
		t.Error("a non-Markdown rules file is in the instructions")
	}
	if sources[0].Role != "the user's global instructions" || sources[3].Role != "the repository's instructions" {
		t.Errorf("roles = %v", sources)
	}
}

func TestImportsSkipCodeAndNonFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.md"), "A")
	text := "mail me@a.md\n`@a.md` in code\n```\n@a.md\n```\n@missing.md @someone\n(@a.md)\n"
	got := Imports(text, dir, "")
	if len(got) != 0 {
		t.Errorf("imports = %v, want none", got)
	}
	got = Imports("see @a.md, then", dir, "")
	if len(got) != 1 || got[0] != filepath.Join(dir, "a.md") {
		t.Errorf("trailing comma: %v", got)
	}
	home := t.TempDir()
	write(t, filepath.Join(home, "h.md"), "H")
	if got := Imports("@~/h.md", dir, home); len(got) != 1 || got[0] != filepath.Join(home, "h.md") {
		t.Errorf("home import: %v", got)
	}
	if got := Imports("@"+filepath.Join(dir, "a.md"), "/", ""); len(got) != 1 {
		t.Errorf("absolute import: %v", got)
	}
}

func TestImportsMatchTheOpeningFence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.md"), "A")
	// A three-backtick line inside a four-backtick block does not close it.
	text := "````md\n```\n@a.md\n```\n````\n~~~\n```\n@a.md\n~~~\n"
	if got := Imports(text, dir, ""); len(got) != 0 {
		t.Errorf("imports inside code = %v", got)
	}
	if got := Imports(text+"@a.md\n", dir, ""); len(got) != 1 {
		t.Errorf("an import after the blocks = %v", got)
	}
}

func TestImportsSkipATopLevelIndentedCodeBlock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.md"), "A")
	cases := []struct {
		text string
		want int
	}{
		{"    @a.md\n", 0},                        // code at the start
		{"Intro\n\n    @a.md\n", 0},               // code after a blank line
		{"Intro\n\n    x\n\n\t@a.md\n", 0},        // code runs across a blank line; a tab is four columns
		{"Intro\n\n    x\nText @a.md\n", 1},       // a less indented line ends the code
		{"Intro\n    @a.md\n", 1},                 // no blank line: it continues the paragraph
		{"- item\n\n    @a.md\n", 1},              // it continues a list item
		{"1. item\n\n    more\n\n    @a.md\n", 1}, // still the list item
		{"- item\n\nText\n\n    @a.md\n", 0},      // the list ended, so this is code
		{"  @a.md\n", 1},                          // three columns or fewer is text
		{"    x\n```\n@a.md\n```\n@a.md\n", 1},    // a fence after the code still hides its lines
	}
	for _, c := range cases {
		if got := Imports(c.text, dir, ""); len(got) != c.want {
			t.Errorf("%q: imports %v, want %d", c.text, got, c.want)
		}
	}
}

func TestBuildReportsAnUnreadableFile(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	p := filepath.Join(repo, "CLAUDE.md")
	write(t, p, "x")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 {
		t.Skip("root reads any file")
	}
	if _, _, err := Build(repo, ""); err == nil || !strings.Contains(err.Error(), p) {
		t.Errorf("err = %v", err)
	}
}
