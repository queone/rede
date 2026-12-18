// Package instructions builds the instruction text that rede gives a Claude implementer.
//
// rede launches Claude with no setting sources, so Claude discovers no instruction file by itself.
// rede supplies the repository's root instruction file, the files it imports, and the user's global
// instructions instead. It never reads an instruction file from a folder above the repository unless a
// supplied file imports it.
package instructions

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// RootFile returns the name of repo's root instruction file by Claude's precedence, CLAUDE.md over
// AGENTS.md, or "" when it has neither.
func RootFile(repo string) string {
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		if isFile(filepath.Join(repo, name)) {
			return name
		}
	}
	return ""
}

// Source is one file in the built instructions, with why it is there.
type Source struct {
	Path string
	Role string
}

// Build returns the instruction text for repo and the files it holds, in order. configDir is the
// Claude agent home, whose CLAUDE.md and rules/**/*.md are the user's global instructions.
func Build(repo, configDir string) (string, []Source, error) {
	b := &builder{seen: map[string]bool{}, home: homeDir()}
	if configDir != "" {
		var globals []string
		if p := filepath.Join(configDir, "CLAUDE.md"); isFile(p) {
			globals = append(globals, p)
		}
		// WalkDir visits files in lexical order, so the rules come in a stable order.
		rules := filepath.Join(configDir, "rules")
		_ = filepath.WalkDir(rules, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") && isFile(p) {
				globals = append(globals, p)
			}
			return nil
		})
		for _, p := range globals {
			if err := b.add(p, "the user's global instructions"); err != nil {
				return "", nil, err
			}
		}
	}
	if name := RootFile(repo); name != "" {
		if err := b.add(filepath.Join(repo, name), "the repository's instructions"); err != nil {
			return "", nil, err
		}
	}
	var out strings.Builder
	out.WriteString("# Instructions\n\nrede supplies these instruction files. Follow them; " +
		"a later file takes precedence over an earlier one.\n")
	for i, s := range b.sources {
		fmt.Fprintf(&out, "\nContents of %s (%s):\n\n%s", s.Path, s.Role, b.texts[i])
		if !strings.HasSuffix(b.texts[i], "\n") {
			out.WriteString("\n")
		}
	}
	return out.String(), b.sources, nil
}

type builder struct {
	seen    map[string]bool
	sources []Source
	texts   []string
	home    string
}

// add appends the file at p, then each file it imports, depth first. A file already added is skipped,
// so an import cycle ends.
func (b *builder) add(p, role string) error {
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	key := abs
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		key = real
	}
	if b.seen[key] {
		return nil
	}
	b.seen[key] = true
	data, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Errorf("cannot read instruction file %s: %w", abs, err)
	}
	text := string(data)
	b.sources = append(b.sources, Source{Path: abs, Role: role})
	b.texts = append(b.texts, text)
	for _, imp := range Imports(text, filepath.Dir(abs), b.home) {
		if err := b.add(imp, "imported by "+abs); err != nil {
			return err
		}
	}
	return nil
}

// Imports returns the files that text imports with @path, outside code, resolved from dir. A token that
// names no regular file is not an import.
func Imports(text, dir, home string) []string {
	var out []string
	fence := "" // the opening fence while inside a fenced code block
	// An indented code block at the top level starts after a blank line, or at the start, with a line
	// indented four columns or more, and runs while lines stay that indented or blank. Inside a list such a
	// line continues the list item instead; code in list items and block quotes is not detected.
	prevBlank, inCode, inList := true, false, false
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if fence != "" {
			if closesFence(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			prevBlank = true
			continue
		}
		indent := indentOf(line)
		wasBlank := prevBlank
		prevBlank = false
		if indent >= 4 && (inCode || (wasBlank && !inList)) {
			inCode = true
			continue
		}
		inCode = false
		if indent < 4 {
			if listItem(line) {
				inList = true
			} else if wasBlank {
				inList = false
			}
		}
		if f := openingFence(line); f != "" {
			fence = f
			continue
		}
		for _, tok := range tokens(stripInlineCode(line)) {
			if p := resolve(tok, dir, home); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// indentOf returns the columns of space before line's text, a tab reaching the next multiple of four.
func indentOf(line string) int {
	n := 0
	for _, c := range line {
		switch c {
		case ' ':
			n++
		case '\t':
			n += 4 - n%4
		default:
			return n
		}
	}
	return n
}

// listMarker matches the start of a list item: a bullet, or a number with . or ), then space or the end.
var listMarker = regexp.MustCompile(`^ {0,3}([-*+]|[0-9]{1,9}[.)])([ \t]|$)`)

// listItem reports whether line starts a list item.
func listItem(line string) bool { return listMarker.MatchString(line) }

// openingFence returns the run of three or more backticks or tildes that opens a fenced code block on line,
// indented at most three spaces, or "".
func openingFence(line string) string {
	trim := strings.TrimLeft(line, " ")
	if len(line)-len(trim) > 3 || len(trim) < 3 || (trim[0] != '`' && trim[0] != '~') {
		return ""
	}
	n := 0
	for n < len(trim) && trim[n] == trim[0] {
		n++
	}
	if n < 3 || (trim[0] == '`' && strings.Contains(trim[n:], "`")) {
		return ""
	}
	return trim[:n]
}

// closesFence reports whether line closes the block that fence opened: the same character, at least as
// many, and nothing after but spaces.
func closesFence(line, fence string) bool {
	trim := strings.TrimLeft(line, " ")
	if len(line)-len(trim) > 3 {
		return false
	}
	n := 0
	for n < len(trim) && trim[n] == fence[0] {
		n++
	}
	return n >= len(fence) && strings.TrimSpace(trim[n:]) == ""
}

// tokens returns each word of line that starts with @ and follows the line start or a space.
func tokens(line string) []string {
	var out []string
	for i := 0; i < len(line); i++ {
		if line[i] != '@' || (i > 0 && line[i-1] != ' ' && line[i-1] != '\t') {
			continue
		}
		j := i + 1
		for j < len(line) && line[j] != ' ' && line[j] != '\t' {
			j++
		}
		if j > i+1 {
			out = append(out, line[i+1:j])
		}
		i = j
	}
	return out
}

func stripInlineCode(line string) string {
	var b strings.Builder
	in := false
	for _, r := range line {
		if r == '`' {
			in = !in
			b.WriteRune(' ')
			continue
		}
		if in {
			b.WriteRune(' ')
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// resolve returns the regular file that tok names from dir, trying it bare and then without trailing
// punctuation, or "".
func resolve(tok, dir, home string) string {
	for _, cand := range []string{tok, strings.TrimRight(tok, ".,;:!?)]}'\"")} {
		if cand == "" {
			continue
		}
		var p string
		switch {
		case strings.HasPrefix(cand, "~/"):
			if home == "" {
				continue
			}
			p = filepath.Join(home, cand[2:])
		case filepath.IsAbs(cand):
			p = cand
		default:
			p = filepath.Join(dir, cand)
		}
		if isFile(p) {
			return filepath.Clean(p)
		}
	}
	return ""
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}
