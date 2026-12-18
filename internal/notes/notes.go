// Package notes keeps rede's notes, each session's seen set, the event lock and the log in the state folder.
package notes

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/queone/rede/internal/gather"
)

// Evidence is one cited fact, as the model saw it.
type Evidence struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

// Closing records how a note was closed.
type Closing struct {
	As     string    `json:"as"` // useful or wrong
	Reason string    `json:"reason"`
	Repo   string    `json:"repo,omitempty"` // the repository it was closed from, when known
	Time   time.Time `json:"time"`
}

// Note is advice for one repository.
type Note struct {
	ID       string     `json:"id"`
	Root     string     `json:"root"` // the root's real path
	Target   string     `json:"target"`
	Source   string     `json:"source"`
	Tag      string     `json:"tag"`
	Event    string     `json:"event"`
	Reason   string     `json:"reason"`
	Step     string     `json:"step,omitempty"`
	Evidence []Evidence `json:"evidence"`
	Time     time.Time  `json:"time"`
	State    string     `json:"state"` // open or closed
	Closed   *Closing   `json:"closed,omitempty"`
}

// Store is the state folder.
type Store struct{ Dir string }

var noteID = regexp.MustCompile(`^[0-9a-f]{12}$`)

// ValidID reports whether id has the form of a note ID.
func ValidID(id string) bool { return noteID.MatchString(id) }

func hash(s string, n int) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:n]
}

// RootKey names a root's events folder: a hash of the root's real path.
func RootKey(root string) string { return hash(root, 16) }

func randomHex(n int) string {
	b := make([]byte, n/2)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// EventName names an event's folder.
func EventName(repo, tag string) string { return repo + "@" + tag }

// EventDir returns the folder of root's event, which exists once the event is done.
func (s Store) EventDir(root, repo, tag string) string {
	return filepath.Join(s.Dir, "events", RootKey(root), EventName(repo, tag))
}

// Done reports whether root's event has its folder.
func (s Store) Done(root, repo, tag string) bool {
	_, err := os.Lstat(s.EventDir(root, repo, tag))
	return err == nil
}

// eventRoots returns the entries of the events folder, or none when it is missing or a link, so rede neither
// reads nor removes through a link in its place.
func (s Store) eventRoots() []os.DirEntry {
	dir := filepath.Join(s.Dir, "events")
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil
	}
	roots, _ := os.ReadDir(dir)
	return roots
}

// eventDirs returns each event folder, as root key and event name.
func (s Store) eventDirs() [][2]string {
	var out [][2]string
	roots := s.eventRoots()
	for _, r := range roots {
		// A link is no folder of the store.
		if !r.IsDir() {
			continue
		}
		events, _ := os.ReadDir(filepath.Join(s.Dir, "events", r.Name()))
		for _, e := range events {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				out = append(out, [2]string{r.Name(), e.Name()})
			}
		}
	}
	return out
}

// All returns every note, oldest first.
func (s Store) All() []Note {
	var out []Note
	for _, ev := range s.eventDirs() {
		dir := filepath.Join(s.Dir, "events", ev[0], ev[1])
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			id, ok := strings.CutSuffix(f.Name(), ".json")
			if !ok || !ValidID(id) {
				continue
			}
			var n Note
			if b, err := os.ReadFile(filepath.Join(dir, f.Name())); err == nil && json.Unmarshal(b, &n) == nil &&
				n.ID == id {
				out = append(out, n)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.Before(out[j].Time)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ClosedFor returns the closed notes of root's repositories, as context for the model.
func (s Store) ClosedFor(root string) []gather.ClosedNote {
	var out []gather.ClosedNote
	for _, n := range s.All() {
		if n.Root == root && n.State == "closed" && n.Closed != nil {
			out = append(out, gather.ClosedNote{Target: n.Target, ID: n.ID, Event: n.Event, As: n.Closed.As,
				Reason: n.Closed.Reason, NoteReason: n.Reason})
		}
	}
	return out
}

// proposal is one note the model proposed.
type proposal struct {
	Target   string   `json:"target"`
	Reason   string   `json:"reason"`
	Step     string   `json:"step"`
	Evidence []string `json:"evidence"`
}

// parseAnswer reads the model's answer by Schema's exact property names and types: an object whose notes is
// an array of objects, each with string target and reason, an optional string step, and an array of string
// evidence. Any other answer is an error, so it marks no event done.
func parseAnswer(answer json.RawMessage) ([]proposal, error) {
	kind := func(raw json.RawMessage) byte {
		if raw = bytes.TrimSpace(raw); len(raw) > 0 {
			return raw[0]
		}
		return 0
	}
	object := func(raw json.RawMessage) (map[string]json.RawMessage, bool) {
		var m map[string]json.RawMessage
		ok := kind(raw) == '{' && json.Unmarshal(raw, &m) == nil
		return m, ok
	}
	array := func(raw json.RawMessage) ([]json.RawMessage, bool) {
		var a []json.RawMessage
		ok := kind(raw) == '[' && json.Unmarshal(raw, &a) == nil
		return a, ok
	}
	str := func(raw json.RawMessage) (string, bool) {
		var s string
		ok := kind(raw) == '"' && json.Unmarshal(raw, &s) == nil
		return s, ok
	}
	top, ok := object(answer)
	items, ok2 := array(top["notes"])
	if !ok || !ok2 {
		return nil, fmt.Errorf("the answer is not a notes list: %.200s", answer)
	}
	var out []proposal
	for i, item := range items {
		bad := func(what string) error { return fmt.Errorf("note %d of the answer %s: %.200s", i+1, what, item) }
		m, ok := object(item)
		if !ok {
			return nil, bad("is not an object")
		}
		var p proposal
		if p.Target, ok = str(m["target"]); !ok {
			return nil, bad("has no string target")
		}
		if p.Reason, ok = str(m["reason"]); !ok {
			return nil, bad("has no string reason")
		}
		if raw, has := m["step"]; has {
			if p.Step, ok = str(raw); !ok {
				return nil, bad("has a step that is not a string")
			}
		}
		ev, ok := array(m["evidence"])
		if !ok {
			return nil, bad("has no evidence list")
		}
		for _, raw := range ev {
			id, ok := str(raw)
			if !ok {
				return nil, bad("has evidence that is not a fact ID")
			}
			p.Evidence = append(p.Evidence, id)
		}
		out = append(out, p)
	}
	return out, nil
}

// Drop is a proposed note that failed the check.
type Drop struct {
	Target string
	Cause  string
}

// Schema is the JSON schema of the model's answer.
const Schema = `{"type":"object","properties":{"notes":{"type":"array","items":{"type":"object",` +
	`"properties":{"target":{"type":"string"},"reason":{"type":"string"},"step":{"type":"string"},` +
	`"evidence":{"type":"array","items":{"type":"string"}}},"required":["target","reason","evidence"]}}},` +
	`"required":["notes"]}`

// Check turns the model's answer into notes for ev. It writes a note only when its target is an adopter
// named once in the answer, its reason has text, every cited fact was sent and is the release's or the
// target's, and it cites at least one release fact and one target fact other than its version and pin lines.
// sent holds each fact's text as the model saw it; a note keeps that text as its evidence. An answer with no
// notes list, or with a note that lacks its target, reason or evidence, is an error.
func Check(answer json.RawMessage, ev *gather.Event, sent map[string]string, now time.Time) ([]Note, []Drop, error) {
	props, err := parseAnswer(answer)
	if err != nil {
		return nil, nil, err
	}
	facts := map[string]gather.Fact{}
	for _, f := range ev.Facts {
		facts[f.ID] = f
	}
	named := map[string]int{}
	for _, p := range props {
		named[p.Target]++
	}
	var notes []Note
	var drops []Drop
	for _, p := range props {
		cause := ""
		var evidence []Evidence
		release, target := false, false
		switch {
		case !slices.Contains(ev.Adopters, p.Target):
			cause = fmt.Sprintf("%q is not an adopter of %s under the root", p.Target, ev.Repo)
		case named[p.Target] > 1:
			cause = fmt.Sprintf("%s is named %d times in the answer", p.Target, named[p.Target])
		case strings.TrimSpace(p.Reason) == "":
			cause = "the reason is blank"
		}
		for _, id := range p.Evidence {
			if cause != "" {
				break
			}
			f, ok := facts[id]
			text, wasSent := sent[id]
			switch {
			case !ok || !wasSent:
				cause = fmt.Sprintf("it cites %s, a fact rede did not send", id)
			case f.Owner != "" && f.Owner != p.Target:
				cause = fmt.Sprintf("it cites %s, a fact of %s", id, f.Owner)
			default:
				release = release || f.Owner == ""
				target = target || (f.Owner == p.Target && f.Kind != gather.Version && f.Kind != gather.Pin)
				evidence = append(evidence, Evidence{ID: f.ID, Source: f.Source, Text: text})
			}
		}
		switch {
		case cause != "":
		case !release:
			cause = "it cites no fact of the release"
		case !target:
			cause = "it cites no fact of " + p.Target + " other than its version and pin lines"
		}
		if cause != "" {
			drops = append(drops, Drop{Target: p.Target, Cause: cause})
			continue
		}
		notes = append(notes, Note{Root: ev.Root, Target: p.Target, Source: ev.Repo, Tag: ev.Tag,
			Event: ev.Repo + " " + ev.Tag + " release", Reason: strings.TrimSpace(p.Reason),
			Step: strings.TrimSpace(p.Step), Evidence: evidence, Time: now, State: "open"})
	}
	return notes, drops, nil
}

// find returns the path of note id, or "".
func (s Store) find(id string) string {
	if !ValidID(id) {
		return ""
	}
	for _, ev := range s.eventDirs() {
		p := filepath.Join(s.Dir, "events", ev[0], ev[1], id+".json")
		if _, err := os.Lstat(p); err == nil {
			return p
		}
	}
	return ""
}

// Publish gives each note a new ID and writes root's event folder in one rename, also with no notes. It
// returns the note IDs. The caller holds the event lock.
func (s Store) Publish(root, repo, tag string, notes []Note) ([]string, error) {
	final := s.EventDir(root, repo, tag)
	tmp := filepath.Join(filepath.Dir(final), ".tmp-"+randomHex(12))
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, fmt.Errorf("cannot write the event folder in %s: %w", s.Dir, err)
	}
	ids := []string{}
	for _, n := range notes {
		for n.ID == "" || s.find(n.ID) != "" || slices.Contains(ids, n.ID) {
			n.ID = randomHex(12)
		}
		if err := writeJSON(filepath.Join(tmp, n.ID+".json"), n); err != nil {
			os.RemoveAll(tmp)
			return nil, err
		}
		ids = append(ids, n.ID)
	}
	if err := os.Rename(tmp, final); err != nil {
		os.RemoveAll(tmp)
		return nil, fmt.Errorf("cannot publish the event folder %s: %w", final, err)
	}
	return ids, nil
}

// writeJSON writes v to path through a temporary file and one rename.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+"."+randomHex(8)+".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// ErrNotFound and ErrClosed are close failures.
var (
	ErrNotFound = errors.New("no such note")
	ErrClosed   = errors.New("the note is already closed")
	// ErrNotLogged means the note is closed but its log line is not yet written.
	ErrNotLogged = errors.New("the close is not in the log yet")
)

// Close closes open note id as useful or wrong, under the close lock, and returns the note. The first close
// wins.
func (s Store) Close(id, as, reason, repo string, now time.Time) (Note, error) {
	p := s.find(id)
	if p == "" {
		return Note{}, ErrNotFound
	}
	unlock, err := s.flock("close.lock", true)
	if err != nil {
		return Note{}, err
	}
	defer unlock()
	var n Note
	b, err := os.ReadFile(p)
	if err == nil {
		err = json.Unmarshal(b, &n)
	}
	if err != nil {
		return Note{}, fmt.Errorf("cannot read note %s at %s: %w", id, p, err)
	}
	if n.State == "closed" {
		return n, ErrClosed
	}
	n.State = "closed"
	n.Closed = &Closing{As: as, Reason: reason, Repo: repo, Time: now}
	if err := writeJSON(p, n); err != nil {
		return Note{}, err
	}
	// A close whose log line this fails to write gets it from the next event run (Tidy).
	if err := s.Append(closeEntry(n, false)); err != nil {
		return n, fmt.Errorf("%w: %v", ErrNotLogged, err)
	}
	return n, nil
}

// closeEntry is the log line of closed note n, dated when it was closed.
func closeEntry(n Note, repaired bool) Entry {
	return Entry{Time: n.Closed.Time, Kind: KindClose, Note: n.ID, As: n.Closed.As, Target: n.Target, Cause: n.Closed.Reason,
		Repaired: repaired}
}

// logCloses adds the missing log line of each closed note, under the close lock, so each close has one.
func (s Store) logCloses() error {
	unlock, err := s.flock("close.lock", true)
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := s.Entries()
	if err != nil {
		return err
	}
	logged := map[string]bool{}
	for _, e := range entries {
		if e.Kind == KindClose {
			logged[e.Note] = true
		}
	}
	for _, n := range s.All() {
		if n.State == "closed" && n.Closed != nil && !logged[n.ID] {
			if err := s.Append(closeEntry(n, true)); err != nil {
				return err
			}
		}
	}
	return nil
}

// seenPath names a session's seen set by a hash of the session value, so any value stays inside the folder.
func (s Store) seenPath(session string) string {
	return filepath.Join(s.Dir, "seen", hash(session, 32)+".json")
}

// Seen returns the IDs of the notes that session has seen.
func (s Store) Seen(session string) map[string]bool {
	var ids []string
	if b, err := os.ReadFile(s.seenPath(session)); err == nil {
		json.Unmarshal(b, &ids)
	}
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// LockSeen takes session's seen lock and returns its release. A read holds it from reading the seen set to
// saving it, so two reads in one session do not both print a note; other sessions do not wait on it.
func (s Store) LockSeen(session string) (func(), error) {
	return s.flock("seen-"+hash(session, 32)+".lock", true)
}

// SaveSeen adds ids to session's seen set. The caller holds session's seen lock.
func (s Store) SaveSeen(session string, ids []string) error {
	set := s.Seen(session)
	for _, id := range ids {
		set[id] = true
	}
	all := make([]string, 0, len(set))
	for id := range set {
		all = append(all, id)
	}
	sort.Strings(all)
	if err := os.MkdirAll(filepath.Join(s.Dir, "seen"), 0o700); err != nil {
		return err
	}
	return writeJSON(s.seenPath(session), all)
}

// flock takes an exclusive lock on name in the state folder and returns its release.
func (s Store) flock(name string, wait bool) (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.Dir, name), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}
