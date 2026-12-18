// Package gather reads the facts about one gavel release and about each repository under the root that
// adopts gavel. It only reads: plain files, and Git commands that change nothing.
package gather

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Source is the only repository whose releases rede handles in this version.
const Source = "gavel"

// Kind says what a fact is. The kinds up to Files claim the input first.
type Kind int

// The fact kinds, in the order they claim the input.
const (
	Release Kind = iota // a fact about the release
	Version             // an adopter's gavel version line
	Pin                 // an adopter's build.sh pin line
	Tag                 // an adopter's latest tag
	Stack               // an adopter's stack
	Files               // the names of an adopter's files under gavel/
	AC                  // an adopter's AC in progress
	Plan                // an adopter's open plan idea
	Closed              // a closed note about an adopter
)

// FirstClaim reports whether facts of kind k must all fit the input.
func (k Kind) FirstClaim() bool { return k <= Files }

// Fact is one piece of gathered text with its ID and source.
type Fact struct {
	ID     string // F1, F2, ...
	Owner  string // "" for the release, else the adopter's name
	Kind   Kind
	Source string
	Text   string
}

// ClosedNote is a closed note about an adopter, given back to the model as context.
type ClosedNote struct {
	Target, ID, Event, As, Reason, NoteReason string
}

// Event is one release and the facts about it and its adopters.
type Event struct {
	Root     string // the root's real path
	Repo     string
	Tag      string
	Prev     string // the previous release, or ""
	Adopters []string
	Facts    []Fact
}

var (
	versionTag = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)$`)
	ownerLine  = regexp.MustCompile("^`gavel` v[0-9]+\\.[0-9]+\\.[0-9]+ owns")
	pinLine    = regexp.MustCompile(`^_build_pin=`)
	acFile     = regexp.MustCompile(`^ac[0-9]+-.+\.md$`)
)

// Check confirms that repo is gavel under root and that tag is one of its version tags, and returns the
// tag's previous release: the highest lower version tag reachable from it, or "".
func Check(root, repo, tag string) (string, error) {
	if repo != Source {
		return "", fmt.Errorf("rede handles only gavel releases in this version, not %s; run: rede event gavel TAG", repo)
	}
	dir := filepath.Join(root, repo)
	if !worktreeRoot(dir) {
		return "", fmt.Errorf("%s is not the top folder of a Git repository (a link is not); set REDE_ROOT to the "+
			"folder that holds gavel, then rerun", dir)
	}
	if !versionTag.MatchString(tag) {
		return "", fmt.Errorf("%s is not a release tag such as v0.67.0; list gavel's tags with: git -C %s tag", tag, dir)
	}
	if _, err := git(dir, "rev-parse", "-q", "--verify", "refs/tags/"+tag); err != nil {
		return "", fmt.Errorf("gavel has no tag %s; list its tags with: git -C %s tag", tag, dir)
	}
	out, err := git(dir, "tag", "--merged", tag)
	if err != nil {
		return "", fmt.Errorf("cannot list the tags before %s in %s: %w", tag, dir, err)
	}
	prev := ""
	for t := range strings.FieldsSeq(string(out)) {
		if versionTag.MatchString(t) && less(t, tag) && (prev == "" || less(prev, t)) {
			prev = t
		}
	}
	return prev, nil
}

// less reports whether version tag a is below b.
func less(a, b string) bool {
	ma, mb := versionTag.FindStringSubmatch(a), versionTag.FindStringSubmatch(b)
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return x < y
		}
	}
	return false
}

// Gather reads the facts for repo's release tag under root, whose real path it is given. closed holds the
// closed notes about the root's repositories.
func Gather(root, repo, tag string, closed []ClosedNote) (*Event, error) {
	prev, err := Check(root, repo, tag)
	if err != nil {
		return nil, err
	}
	e := &Event{Root: root, Repo: repo, Tag: tag, Prev: prev}
	if err := e.release(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("cannot read the root %s: %w", root, err)
	}
	for _, d := range entries {
		// A link is not a repository directly under the root.
		if !d.IsDir() || d.Name() == repo {
			continue
		}
		e.adopter(d.Name(), closed)
	}
	return e, nil
}

func (e *Event) add(owner string, kind Kind, source, text string) {
	e.Facts = append(e.Facts, Fact{ID: "F" + strconv.Itoa(len(e.Facts)+1), Owner: owner, Kind: kind,
		Source: source, Text: strings.TrimRight(text, "\n")})
}

// release adds the facts about the release, each read at its tag.
func (e *Event) release() error {
	dir := filepath.Join(e.Root, e.Repo)
	at := " at " + e.Tag
	// A file the tag lacks gives no fact; a release read that fails stops the event, which stays undone.
	fail := func(what string, err error) error {
		return fmt.Errorf("cannot read %s of gavel %s in %s: %v; the event is not done, so it can run again "+
			"once Git can read it", what, e.Tag, dir, err)
	}
	// Both files sit in the tag's root folder, so a readable root tree settles whether each is there.
	tree, err := git(dir, "show", e.Tag+":")
	if err != nil {
		return fail("the root folder", err)
	}
	changelog, err := showAt(dir, e.Tag, tree, "CHANGELOG.md")
	if err != nil {
		return fail("CHANGELOG.md", err)
	}
	history, err := showAt(dir, e.Tag, tree, "history.md")
	if err != nil {
		return fail("history.md", err)
	}
	if data := changelog; data != nil {
		row := "| " + strings.TrimPrefix(e.Tag, "v") + " |"
		for i, line := range lines(data) {
			if strings.HasPrefix(line, row) {
				e.add("", Release, fmt.Sprintf("%s/CHANGELOG.md:%d%s", e.Repo, i+1, at), line)
				break
			}
		}
	}
	if data := history; data != nil {
		for _, b := range historyBullets(lines(data), e.Tag) {
			e.add("", Release, fmt.Sprintf("%s/history.md:%d%s", e.Repo, b.line, at), b.text)
		}
	}
	if e.Prev == "" {
		return nil
	}
	span := e.Prev + ".." + e.Tag
	out, err := git(dir, "log", "--format=%h %s", span)
	if err != nil {
		return fail("the commits "+span, err)
	}
	if len(bytes.TrimSpace(out)) > 0 {
		e.add("", Release, fmt.Sprintf("git -C %s log --format='%%h %%s' %s", e.Repo, span), string(out))
	}
	if out, err = git(dir, "diff", "--name-only", e.Prev, e.Tag); err != nil {
		return fail("the files changed in "+span, err)
	}
	if len(bytes.TrimSpace(out)) > 0 {
		e.add("", Release, fmt.Sprintf("git -C %s diff --name-only %s %s", e.Repo, e.Prev, e.Tag), string(out))
	}
	return nil
}

// showAt returns the content of name, a file in tag's root folder, or nil when tree, that folder's listing
// as git show TAG: prints it, has no such name. A file the tag has that Git cannot read, such as a blob a
// partial clone lacks, is an error.
func showAt(dir, tag string, tree []byte, name string) ([]byte, error) {
	if !slices.Contains(lines(tree), name) {
		return nil, nil
	}
	path := name
	data, err := git(dir, "show", tag+":"+path)
	if err != nil {
		return nil, err
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

type bullet struct {
	line int
	text string
}

// historyBullets returns each bullet of the tag's history.md section, with its label, such as Risks:.
func historyBullets(ls []string, tag string) []bullet {
	var out []bullet
	in, label := false, ""
	for i, line := range ls {
		if strings.HasPrefix(line, "## ") {
			if in {
				break
			}
			in = strings.TrimSpace(line) == "## "+tag
			continue
		}
		switch {
		case !in || strings.TrimSpace(line) == "":
		case strings.HasPrefix(line, "- "):
			out = append(out, bullet{i + 1, label + line})
		case strings.HasPrefix(line, " ") && len(out) > 0:
			out[len(out)-1].text += "\n" + line
		case strings.HasSuffix(line, ":"):
			label = line + " "
		}
	}
	return out
}

// adopter adds the facts about name when its AGENTS.md has the gavel version line.
func (e *Event) adopter(name string, closed []ClosedNote) {
	dir := filepath.Join(e.Root, name)
	if !worktreeRoot(dir) {
		return
	}
	r := repoReader{dir: dir, name: name}
	agents, ok := r.read("AGENTS.md")
	if !ok {
		return
	}
	n := slices.IndexFunc(agents.lines, ownerLine.MatchString)
	if n < 0 {
		return
	}
	e.Adopters = append(e.Adopters, name)
	e.add(name, Version, agents.source(n), agents.lines[n])
	if b, ok := r.read("build.sh"); ok {
		if n := slices.IndexFunc(b.lines, pinLine.MatchString); n >= 0 {
			e.add(name, Pin, b.source(n), b.lines[n])
		}
	}
	if t := latestTag(dir); t != "" {
		e.add(name, Tag, fmt.Sprintf("git -C %s tag --merged HEAD (its highest vX.Y.Z tag)", name), "latest tag: "+t)
	}
	e.add(name, Stack, name+"/ (the files in its root folder)", stack(dir))
	if files := gavelFiles(dir); len(files) > 0 {
		e.add(name, Files, name+"/gavel/ (its file names)", strings.Join(files, "\n"))
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "gavel")); err == nil {
		for _, d := range entries {
			if !acFile.MatchString(d.Name()) {
				continue
			}
			if f, ok := r.read("gavel/" + d.Name()); ok {
				if n, text := acSummary(f.lines); n >= 0 {
					e.add(name, AC, f.source(n), "AC file gavel/"+d.Name()+": "+text)
				}
			}
		}
	}
	if p, ok := r.read("plan.md"); ok {
		for _, b := range openIdeas(p.lines) {
			e.add(name, Plan, p.source(b.line-1), b.text)
		}
	}
	for _, c := range closed {
		if c.Target == name {
			e.add(name, Closed, "rede note "+c.ID, fmt.Sprintf("A note from %s was closed as %s: %s\nThe note said: %s",
				c.Event, c.As, c.Reason, c.NoteReason))
		}
	}
}

// stack names the adopter's stack from the files in its root folder.
func stack(dir string) string {
	var found []string
	for _, f := range []struct{ file, stack string }{{"go.mod", "Go"}, {"Cargo.toml", "Rust"}, {"Package.swift", "Swift"}} {
		if info, err := os.Lstat(filepath.Join(dir, f.file)); err == nil && info.Mode().IsRegular() {
			found = append(found, f.file+": a "+f.stack+" project")
		}
	}
	if len(found) == 0 {
		return "no go.mod, Cargo.toml or Package.swift: not a Go, Rust or Swift project"
	}
	return strings.Join(found, "\n")
}

// gavelFiles returns the paths of the regular files under dir/gavel, without following a link.
func gavelFiles(dir string) []string {
	var out []string
	base := filepath.Join(dir, "gavel")
	filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// acSummary returns the index of an AC's title line and its title and Status line, or -1.
func acSummary(ls []string) (int, string) {
	title := slices.IndexFunc(ls, func(s string) bool { return strings.HasPrefix(s, "# ") })
	if title < 0 {
		return -1, ""
	}
	status := ""
	if s := slices.Index(ls, "## Status"); s >= 0 {
		for _, line := range ls[s+1:] {
			if strings.TrimSpace(line) != "" {
				status = strings.TrimSpace(line)
				break
			}
		}
	}
	return title, ls[title] + "\nStatus: " + status
}

// openIdeas returns each idea under plan.md's ### Open heading.
func openIdeas(ls []string) []bullet {
	var out []bullet
	in := false
	for i, line := range ls {
		if strings.HasPrefix(line, "#") {
			in = strings.TrimSpace(line) == "### Open"
			continue
		}
		switch {
		case !in || strings.TrimSpace(line) == "":
		case strings.HasPrefix(line, "- "):
			out = append(out, bullet{i + 1, line})
		case strings.HasPrefix(line, " ") && len(out) > 0:
			out[len(out)-1].text += "\n" + line
		}
	}
	return out
}

// repoReader reads files of one adopter's working tree.
type repoReader struct {
	dir, name string
	head      string // the short HEAD commit, once read
}

// file is one read file's lines and how to name a line of it.
type file struct {
	lines  []string
	source func(i int) string // the source of line index i
}

// read returns rel's lines when it is a regular file whose real path stays inside the repository. Its
// source names HEAD when the file matches its HEAD version, else the working tree and the content's hash.
func (r *repoReader) read(rel string) (file, bool) {
	root, err := filepath.EvalSymlinks(r.dir)
	if err != nil {
		return file{}, false
	}
	real, err := filepath.EvalSymlinks(filepath.Join(r.dir, rel))
	if err != nil || !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return file{}, false
	}
	if info, err := os.Lstat(real); err != nil || !info.Mode().IsRegular() {
		return file{}, false
	}
	data, err := os.ReadFile(real)
	if err != nil {
		return file{}, false
	}
	where := ""
	if head, err := git(r.dir, "show", "HEAD:"+filepath.ToSlash(rel)); err == nil && bytes.Equal(head, data) {
		if r.head == "" {
			out, _ := git(r.dir, "rev-parse", "--short", "HEAD")
			r.head = strings.TrimSpace(string(out))
		}
		where = " at HEAD " + r.head
	} else {
		sum := sha256.Sum256(data)
		where = " in the working tree, sha256 " + hex.EncodeToString(sum[:6])
	}
	return file{lines: lines(data), source: func(i int) string {
		return fmt.Sprintf("%s/%s:%d%s", r.name, rel, i+1, where)
	}}, true
}

func lines(data []byte) []string { return strings.Split(strings.TrimRight(string(data), "\n"), "\n") }

// worktreeRoot reports whether dir is a folder, not a link, that is the top folder of its own Git work tree.
// A folder inside another repository, or one with a broken .git entry, is not.
func worktreeRoot(dir string) bool {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return false
	}
	out, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	top, err1 := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	real, err2 := filepath.EvalSymlinks(dir)
	return err1 == nil && err2 == nil && top == real
}

// latestTag returns the highest vX.Y.Z tag reachable from dir's HEAD, or "".
func latestTag(dir string) string {
	out, err := git(dir, "tag", "--merged", "HEAD")
	if err != nil {
		return ""
	}
	best := ""
	for t := range strings.FieldsSeq(string(out)) {
		if versionTag.MatchString(t) && (best == "" || less(best, t)) {
			best = t
		}
	}
	return best
}

// Git returns a git command as rede runs every one: without the caller's GIT_* variables, so none points it
// at another repository, with no optional locks or prompts, and with no lazy fetch, so a partial clone never
// fetches a missing object.
func Git(args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	return cmd
}

// git runs a Git command that changes nothing in dir and returns its standard output.
func git(dir string, args ...string) ([]byte, error) {
	cmd := Git(append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New(strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
