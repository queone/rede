package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// SessionCodexHome returns the Codex agent home of the session whose folder is dir.
func SessionCodexHome(dir string) string { return filepath.Join(dir, "codex-home") }

// MakeCodexHome creates a session's own Codex home at home. It holds a link to the user's auth.json, a copy
// of the user's global AGENTS.md when there is one, and nothing else from userHome: no config.toml and no
// rules folder, so no user rule or setting approves an action for the implementer.
func MakeCodexHome(home, userHome string) error {
	auth := filepath.Join(userHome, "auth.json")
	if _, err := os.Stat(auth); err != nil {
		return fmt.Errorf("codex is not signed in: %s is missing; run codex login, then rerun", auth)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("cannot create the session's Codex home %s: %w", home, err)
	}
	if err := os.Symlink(auth, filepath.Join(home, "auth.json")); err != nil {
		return fmt.Errorf("cannot link the Codex sign-in into %s: %w", home, err)
	}
	src := filepath.Join(userHome, "AGENTS.md")
	data, err := os.ReadFile(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot read the global instructions %s: %w; fix its access, then rerun", src, err)
	}
	if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), data, 0o600); err != nil {
		return fmt.Errorf("cannot copy %s into %s: %w", src, home, err)
	}
	return nil
}

// CheckCodexLink reports an error when the session home's auth.json is no longer a link to the user's
// auth.json. Codex can replace the link with a file when it refreshes the sign-in; the user's own file then
// keeps an older token.
func CheckCodexLink(home, userHome string) error {
	link := filepath.Join(home, "auth.json")
	want := filepath.Join(userHome, "auth.json")
	q := ShellQuote
	if _, err := os.Lstat(home); err != nil {
		return fmt.Errorf("the session's Codex home %s cannot be read (%v), so rede cannot check that its "+
			"sign-in is still a link to %s; check that %s holds the newest sign-in, then run: mkdir -p %s && "+
			"ln -sfn %s %s", home, err, want, want, q(home), q(want), q(link))
	}
	info, err := os.Lstat(link)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		if got, err := os.Readlink(link); err == nil && got == want {
			return nil
		}
	}
	return fmt.Errorf("the Codex sign-in %s is no longer a link to %s, so %s may hold an older sign-in; "+
		"keep the newer of the two in %s, then run: ln -sfn %s %s", link, want, want, want, q(want), q(link))
}

// ShellQuote returns s as one shell word: unchanged when it holds only safe characters, else in single
// quotes.
func ShellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+=:@,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// overrideLine matches a top-level model or model_reasoning_effort key, bare or quoted, with a one-line
// TOML string value: a basic string, escapes included, a literal string, or either kind in triple quotes. A
// value that spans lines gives no override.
var overrideLine = regexp.MustCompile(`^\s*(model|model_reasoning_effort|"model"|"model_reasoning_effort"|` +
	`'model'|'model_reasoning_effort')\s*=\s*` +
	`("""(?:[^\\]|\\.)*?"""|'''.*?'''|"(?:[^"\\]|\\.)*"|'[^']*')\s*(#.*)?$`)

// CodexOverrides returns -c arguments for the user's top-level model and model_reasoning_effort in
// userHome's config.toml. It passes nothing else from that file.
func CodexOverrides(userHome string) []string {
	data, err := os.ReadFile(filepath.Join(userHome, "config.toml"))
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range statementLines(string(data)) {
		if strings.HasPrefix(strings.TrimSpace(line), "[") {
			break
		}
		if m := overrideLine.FindStringSubmatch(line); m != nil {
			out = append(out, "-c", strings.Trim(m[1], `"'`)+"="+m[2])
		}
	}
	return out
}

// statementLines returns the lines of TOML text that start a statement: each line that does not begin
// inside a value. A line begins inside a value when an earlier line left a multiline string, an array or an
// inline table open. Comments and one-line strings are skipped, so a bracket or quote in them counts for
// nothing.
func statementLines(text string) []string {
	const (
		normal = iota
		basic
		literal
		mlBasic
		mlLiteral
		comment
	)
	mode, depth := normal, 0
	var out []string
	for line := range strings.Lines(text) {
		if mode == normal && depth == 0 {
			out = append(out, strings.TrimRight(line, "\r\n"))
		}
		for i := 0; i < len(line); i++ {
			c := line[i]
			switch mode {
			case normal:
				switch {
				case c == '#':
					mode = comment
				case strings.HasPrefix(line[i:], `"""`):
					mode, i = mlBasic, i+2
				case c == '"':
					mode = basic
				case strings.HasPrefix(line[i:], "'''"):
					mode, i = mlLiteral, i+2
				case c == '\'':
					mode = literal
				case c == '[' || c == '{':
					depth++
				case (c == ']' || c == '}') && depth > 0:
					depth--
				}
			case basic, mlBasic:
				switch {
				case c == '\\':
					i++
				case mode == basic && c == '"':
					mode = normal
				case mode == mlBasic && strings.HasPrefix(line[i:], `"""`):
					// Up to two more quotes belong to the string.
					i += 2
					for k := 0; k < 2 && i+1 < len(line) && line[i+1] == '"'; k++ {
						i++
					}
					mode = normal
				}
			case literal:
				if c == '\'' {
					mode = normal
				}
			case mlLiteral:
				if strings.HasPrefix(line[i:], "'''") {
					i += 2
					for k := 0; k < 2 && i+1 < len(line) && line[i+1] == '\''; k++ {
						i++
					}
					mode = normal
				}
			}
			if c == '\n' && (mode == comment || mode == basic || mode == literal) {
				mode = normal
			}
		}
		// A line that ends without a newline ends a comment or a one-line string too.
		if mode == comment || mode == basic || mode == literal {
			mode = normal
		}
	}
	return out
}
