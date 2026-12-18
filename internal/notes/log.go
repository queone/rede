package notes

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The kinds of log entries.
const (
	KindCallStart = "call start"
	KindCallEnd   = "call end"
	KindEvent     = "event"
	KindDrop      = "drop"
	KindLeftOut   = "left out"
	KindClose     = "close"
	KindRefusal   = "refusal"
)

// Entry is one line of the log.
type Entry struct {
	Time       time.Time `json:"time"`
	Kind       string    `json:"kind"`
	Call       string    `json:"call,omitempty"`
	Root       string    `json:"root,omitempty"` // the root key
	Event      string    `json:"event,omitempty"`
	Model      string    `json:"model,omitempty"`
	Session    string    `json:"session,omitempty"`
	InputBytes int       `json:"input_bytes,omitempty"`
	Seconds    float64   `json:"seconds,omitempty"`
	Cost       *float64  `json:"cost_usd,omitempty"`
	Notes      *[]string `json:"notes,omitempty"`
	Note       string    `json:"note,omitempty"`
	As         string    `json:"as,omitempty"`
	Target     string    `json:"target,omitempty"`
	Cause      string    `json:"cause,omitempty"`
	Error      string    `json:"error,omitempty"`
	Facts      []string  `json:"facts,omitempty"`
	Repaired   bool      `json:"repaired,omitempty"`
}

func (s Store) logPath() string { return filepath.Join(s.Dir, "log.jsonl") }

// Append adds e to the log in one write, under log.lock, which every writer takes. When a crash left the
// log's last line without its newline, the write starts a new line, so no entry joins a torn one; the lock
// keeps another writer from changing the tail between the check and the write.
func (s Store) Append(e Entry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	unlock, err := s.flock("log.lock", true)
	if err != nil {
		return fmt.Errorf("cannot lock the log in %s: %w", s.Dir, err)
	}
	defer unlock()
	f, err := os.OpenFile(s.logPath(), os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("cannot write the log in %s: %w", s.Dir, err)
	}
	defer f.Close()
	line := append(b, '\n')
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("cannot read the log in %s: %w", s.Dir, err)
	}
	if info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, info.Size()-1); err != nil {
			return fmt.Errorf("cannot read the log in %s: %w", s.Dir, err)
		}
		if last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("cannot write the log in %s: %w", s.Dir, err)
	}
	return nil
}

// Entries returns the log's entries, or none when there is no log yet. A log that cannot be read is an error.
// A line that does not parse is one a crash cut short, since Append starts each entry on a line of its own;
// it is skipped. A cut call start hides no call: rede starts a call only after that line is written.
func (s Store) Entries() ([]Entry, error) {
	f, err := os.Open(s.logPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("cannot read the log in %s: %w", s.Dir, err)
	}
	defer f.Close()
	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("cannot read the log in %s: %w", s.Dir, err)
	}
	return out, nil
}

// CallsOn counts the calls started on now's local day.
func (s Store) CallsOn(now time.Time) (int, error) {
	entries, err := s.Entries()
	if err != nil {
		return 0, err
	}
	y, m, d := now.Local().Date()
	n := 0
	for _, e := range entries {
		if ey, em, ed := e.Time.Local().Date(); e.Kind == KindCallStart && ey == y && em == m && ed == d {
			n++
		}
	}
	return n, nil
}

// Summary is what rede log prints.
type Summary struct {
	Events, Calls, UnknownCost, Refused, Written, Dropped, Open, Useful, Wrong int
	Spend                                                                      float64
}

// Sum counts events and notes from the event folders, and calls, drops, refusals and spend from the log.
func (s Store) Sum() (Summary, error) {
	var sum Summary
	entries, err := s.Entries()
	if err != nil {
		return sum, err
	}
	sum.Events = len(s.eventDirs())
	for _, n := range s.All() {
		sum.Written++
		switch {
		case n.State != "closed":
			sum.Open++
		case n.Closed != nil && n.Closed.As == "useful":
			sum.Useful++
		default:
			sum.Wrong++
		}
	}
	ended := map[string]bool{}
	for _, e := range entries {
		if e.Kind == KindCallEnd {
			ended[e.Call] = true
		}
	}
	for _, e := range entries {
		switch e.Kind {
		case KindCallStart:
			sum.Calls++
			if !ended[e.Call] {
				sum.UnknownCost++
			}
		case KindCallEnd:
			if e.Cost != nil {
				sum.Spend += *e.Cost
			} else {
				sum.UnknownCost++
			}
		case KindRefusal:
			sum.Refused++
		case KindDrop:
			sum.Dropped++
		}
	}
	return sum, nil
}
