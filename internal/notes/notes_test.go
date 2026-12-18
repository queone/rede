package notes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/queone/rede/internal/gather"
)

func event() (*gather.Event, map[string]string) {
	ev := &gather.Event{Root: "/r", Repo: "gavel", Tag: "v1.4.0", Adopters: []string{"alpha"}, Facts: []gather.Fact{
		{ID: "F1", Owner: "", Kind: gather.Release, Source: "gavel/history.md:6", Text: "the whole release text"},
		{ID: "F2", Owner: "alpha", Kind: gather.Plan, Source: "alpha/plan.md:9", Text: "the whole plan idea"},
	}}
	return ev, map[string]string{"F1": "the whole release text", "F2": "the whole\n[cut: 10 bytes]"}
}

func TestCheckKeepsTheTextTheModelSaw(t *testing.T) {
	t.Parallel()
	ev, sent := event()
	ns, drops, err := Check(json.RawMessage(`{"notes":[{"target":"alpha","reason":"r","step":"",`+
		`"evidence":["F1","F2"]}]}`), ev, sent, time.Now())
	if err != nil || len(drops) != 0 || len(ns) != 1 {
		t.Fatal(ns, drops, err)
	}
	if e := ns[0].Evidence; len(e) != 2 || e[1].Text != "the whole\n[cut: 10 bytes]" || e[0].Text != sent["F1"] {
		t.Errorf("evidence %+v", e)
	}
}

func TestCheckRefusesAnAnswerThatIsNotANotesList(t *testing.T) {
	t.Parallel()
	ev, sent := event()
	for _, a := range []string{`{}`, `{"notes":null}`, `{"notes":{}}`, `{"notes":[null]}`, `{"notes":[1]}`,
		`{"notes":[{"target":"alpha","reason":"r"}]}`, `{"notes":[{"target":"alpha","evidence":["F1"]}]}`,
		`{"notes":[{"reason":"r","evidence":["F1"]}]}`, `{"notes":[{"target":"alpha","reason":"r","evidence":null}]}`,
		`{"notes":[{"target":"alpha","reason":"r","evidence":"F1"}]}`, `[]`, `null`, `{"NOTES":[]}`,
		`{"Notes":[]}`, `{"notes":[{"TARGET":"alpha","reason":"r","evidence":["F1","F2"]}]}`,
		`{"notes":[{"target":"alpha","reason":"r","step":null,"evidence":["F1","F2"]}]}`,
		`{"notes":[{"target":"alpha","reason":"r","step":1,"evidence":["F1","F2"]}]}`,
		`{"notes":[{"target":"alpha","reason":"r","evidence":["F1","F2",null]}]}`,
		`{"notes":[{"target":"alpha","reason":"r","evidence":["F1",2]}]}`,
		`{"notes":[{"target":null,"reason":"r","evidence":["F1","F2"]}]}`} {
		if ns, drops, err := Check(json.RawMessage(a), ev, sent, time.Now()); err == nil {
			t.Errorf("%s: passed with %d notes, %d drops", a, len(ns), len(drops))
		}
	}
	if ns, drops, err := Check(json.RawMessage(`{"notes":[]}`), ev, sent, time.Now()); err != nil || len(ns)+len(drops) != 0 {
		t.Errorf("an empty list: %v", err)
	}
	// A note with no step is still a note.
	if ns, _, err := Check(json.RawMessage(`{"notes":[{"target":"alpha","reason":"r","evidence":["F1","F2"]}]}`),
		ev, sent, time.Now()); err != nil || len(ns) != 1 {
		t.Errorf("no step: %v", err)
	}
}

func TestAStateFolderWithPatternCharactersFindsItsNotes(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	s := Store{Dir: filepath.Join(base, "st[a]te")}
	// sibling is a store whose name the pattern st[a]te matches.
	sibling := Store{Dir: filepath.Join(base, "state")}
	n := Note{Root: "/r", Target: "alpha", Reason: "r", State: "open", Time: time.Now()}
	ids, err := s.Publish("/r", "gavel", "v1.4.0", []Note{n})
	if err != nil {
		t.Fatal(err)
	}
	other, err := sibling.Publish("/r", "gavel", "v1.5.0", []Note{n})
	if err != nil {
		t.Fatal(err)
	}
	siblingTmp := filepath.Join(sibling.Dir, "events", RootKey("/r"), ".tmp-keep")
	os.MkdirAll(siblingTmp, 0o700)
	if err := s.Tidy(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(siblingTmp); err != nil {
		t.Errorf("Tidy removed the sibling store's folder: %v", err)
	}
	if all := s.All(); len(all) != 1 || all[0].ID != ids[0] {
		t.Errorf("all %v", all)
	}
	if _, err := s.Close(other[0], "useful", "x", "", time.Now()); err != ErrNotFound {
		t.Errorf("closed the sibling store's note: %v", err)
	}
	if _, err := s.Close(ids[0], "useful", "x", "", time.Now()); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestOneSessionsSeenLockKeepsNoOtherWaiting(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	unlock, err := s.LockSeen("a")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		u, err := s.LockSeen("b")
		if err == nil {
			u()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session b waited on session a's lock")
	}
	// A second read in session a waits for the first.
	again := make(chan struct{})
	go func() {
		if u, err := s.LockSeen("a"); err == nil {
			u()
		}
		close(again)
	}()
	select {
	case <-again:
		t.Fatal("a second read in session a did not wait")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	<-again
}

func TestATornLastLineJoinsNoEntry(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	if err := s.Append(Entry{Time: time.Now(), Kind: KindCallStart, Call: "c1"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.logPath(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"time":"2026-12-18T10:00:00Z","kind":"call st`)
	f.Close()
	if err := s.Append(Entry{Time: time.Now(), Kind: KindCallStart, Call: "c2"}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CallsOn(time.Now()); n != 2 || err != nil {
		t.Errorf("calls %d, want 2: %v", n, err)
	}
}

func TestTidyFollowsNoLinkAndLogsEachMissingClose(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	s := Store{Dir: filepath.Join(base, "state")}
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(outside, ".tmp-keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	n := Note{Root: "/r", Target: "alpha", Reason: "r", State: "open", Time: time.Now()}
	ids, err := s.Publish("/r", "gavel", "v1.4.0", []Note{n})
	if err != nil {
		t.Fatal(err)
	}
	os.Symlink(outside, filepath.Join(s.Dir, "events", "linked"))
	os.MkdirAll(filepath.Join(s.Dir, "events", RootKey("/r"), ".tmp-left"), 0o700)
	os.MkdirAll(filepath.Join(s.Dir, "calls", "call-left"), 0o700)
	closed := time.Now().Add(-26 * time.Hour).Round(time.Second)
	if _, err := s.Close(ids[0], "useful", "x", "", closed); err != nil {
		t.Fatal(err)
	}
	if entries, _ := s.Entries(); len(entries) != 1 || entries[0].Kind != KindClose || entries[0].Repaired ||
		!entries[0].Time.Equal(closed) {
		t.Fatalf("the close's own log line: %+v", entries)
	}
	// The close's log line is lost, as when rede died between the two writes.
	os.Remove(s.logPath())
	for range 2 {
		if err := s.Tidy(time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, ".tmp-keep")); err != nil {
		t.Errorf("Tidy removed through a link: %v", err)
	}
	for _, p := range []string{filepath.Join(s.Dir, "events", RootKey("/r"), ".tmp-left"), filepath.Join(s.Dir, "calls")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s remains", p)
		}
	}
	entries, _ := s.Entries()
	closes := 0
	for _, e := range entries {
		if e.Kind == KindClose && e.Note == ids[0] && e.Repaired && e.Time.Equal(closed) {
			closes++
		}
	}
	if closes != 1 {
		t.Errorf("%d close lines for %s, want 1", closes, ids[0])
	}
	if len(s.All()) != 1 {
		t.Errorf("notes %v", s.All())
	}
	// With the events folder itself a link, Tidy reads and removes nothing through it.
	sentinel := filepath.Join(outside, "r", ".tmp-keep")
	os.MkdirAll(sentinel, 0o700)
	os.Rename(filepath.Join(s.Dir, "events"), filepath.Join(base, "events-real"))
	os.Symlink(outside, filepath.Join(s.Dir, "events"))
	if err := s.Tidy(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Errorf("Tidy removed through a linked events folder: %v", err)
	}
}

func TestEveryLogWriterWaitsForTheLogLock(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	unlock, err := s.flock("log.lock", true)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Append(Entry{Time: time.Now(), Kind: KindRefusal}) }()
	select {
	case <-done:
		t.Fatal("Append wrote without the log lock")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAnUnreadableLogStopsTheCount(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	if n, err := s.CallsOn(time.Now()); n != 0 || err != nil {
		t.Errorf("no log: %d %v", n, err)
	}
	if err := s.Append(Entry{Time: time.Now(), Kind: KindCallStart}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CallsOn(time.Now()); n != 1 || err != nil {
		t.Errorf("one call: %d %v", n, err)
	}
	// A directory in the log's place cannot be read as a log.
	os.Remove(s.logPath())
	os.Mkdir(s.logPath(), 0o700)
	if _, err := s.CallsOn(time.Now()); err == nil || !strings.Contains(err.Error(), "cannot read the log") {
		t.Errorf("unreadable log: %v", err)
	}
	if _, err := s.Sum(); err == nil {
		t.Error("Sum read an unreadable log")
	}
}
