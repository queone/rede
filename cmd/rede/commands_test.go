package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/queone/rede/internal/notes"
)

// failWriter takes the first n writes, then fails each one after.
type failWriter struct {
	n   int
	out strings.Builder
}

func (f *failWriter) Write(p []byte) (int, error) {
	if f.n == 0 {
		return 0, errors.New("broken pipe")
	}
	f.n--
	return f.out.Write(p)
}

// TestNotesMarksSeenOnlyTheNotesItWrote runs rede notes in this process.
//
//gavel:serial it changes the working folder and the environment
func TestNotesMarksSeenOnlyTheNotesItWrote(t *testing.T) {
	w := newWorld(t)
	s := notes.Store{Dir: w.state}
	n := notes.Note{Root: w.root, Target: "alpha", Source: "gavel", Tag: "v1.4.0", Reason: "r", State: "open",
		Time: time.Now()}
	ids, err := s.Publish(w.root, "gavel", "v1.4.0", []notes.Note{n, n})
	must(t, err)
	t.Setenv("REDE_ROOT", w.root)
	t.Setenv("REDE_STATE", w.state)
	t.Setenv("REDE_SESSION", "w1")
	t.Chdir(filepath.Join(w.root, "alpha"))
	fw := &failWriter{n: 1}
	var errs strings.Builder
	if err := runNotes(false, fw, &errs); err == nil || !strings.Contains(err.Error(), "broken pipe") {
		t.Fatalf("a failed write: %v", err)
	}
	written, _, _ := strings.Cut(strings.TrimPrefix(fw.out.String(), "note "), " ")
	other := ids[0]
	if other == written {
		other = ids[1]
	}
	if seen := s.Seen("w1"); len(seen) != 1 || !seen[written] {
		t.Fatalf("seen %v after writing only %s", seen, written)
	}
	var out strings.Builder
	must(t, runNotes(false, &out, &errs))
	if !strings.HasPrefix(out.String(), "note "+other+" ") || strings.Contains(out.String(), written) {
		t.Errorf("the retry printed %q, want only %s", out.String(), other)
	}
}

//gavel:serial it sets REDE_TEST_CALL_TIMEOUT in this process
func TestNothingLengthensTheCallLimit(t *testing.T) {
	for v, want := range map[string]time.Duration{"": callTimeout, "1s": time.Second, "1h": callTimeout,
		"-1s": callTimeout, "x": callTimeout} {
		t.Setenv("REDE_TEST_CALL_TIMEOUT", v)
		if got := callLimit(); got != want {
			t.Errorf("%q: %s, want %s", v, got, want)
		}
	}
}
