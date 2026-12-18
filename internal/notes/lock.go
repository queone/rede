package notes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// EventLock keeps a second event out while one runs. The call inherits it, so a call that outlives a killed
// rede still holds it.
type EventLock struct{ f *os.File }

// lockRecord names the call that holds the lock and when its time is up.
type lockRecord struct {
	PGID     int       `json:"pgid"`
	Path     string    `json:"path"`
	Deadline time.Time `json:"deadline"`
}

// ErrBusy means another event holds the lock.
var ErrBusy = errors.New("another rede event is running")

// LockEvent takes the event lock. When a call holds it past its deadline, and the call's group leader is
// still the recorded program, it kills that group first.
func (s Store) LockEvent(now time.Time) (*EventLock, error) {
	f, err := os.OpenFile(filepath.Join(s.Dir, "event.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open the event lock in %s: %w", s.Dir, err)
	}
	l := &EventLock{f: f}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		return l, l.Clear()
	}
	var rec lockRecord
	b, _ := io.ReadAll(io.NewSectionReader(f, 0, 1<<16))
	if json.Unmarshal(b, &rec) != nil || rec.PGID <= 1 {
		f.Close()
		return nil, fmt.Errorf("%w; rerun when it ends", ErrBusy)
	}
	if now.Before(rec.Deadline) {
		f.Close()
		return nil, fmt.Errorf("%w; its call may run until %s, so rerun after that",
			ErrBusy, rec.Deadline.Local().Format("15:04:05"))
	}
	if startsWith(leader(rec.PGID), rec.Path) {
		syscall.Kill(-rec.PGID, syscall.SIGKILL)
	}
	for range 100 {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return l, l.Clear()
		}
		time.Sleep(100 * time.Millisecond)
	}
	f.Close()
	return nil, fmt.Errorf("%w: its call, process group %d, passed its deadline and still holds the lock; "+
		"end it with: kill -9 -%d", ErrBusy, rec.PGID, rec.PGID)
}

// leader returns process pid's command line, or "".
func leader(pid int) string {
	out, err := exec.Command("ps", "-o", "command=", "-p", fmt.Sprint(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// startsWith reports whether command line cmd starts with the program path, whole, spaces and all.
func startsWith(cmd, path string) bool {
	return path != "" && (cmd == path || strings.HasPrefix(cmd, path+" "))
}

// File returns the lock's file, for the call to inherit.
func (l *EventLock) File() *os.File { return l.f }

// Record names the call that holds the lock.
func (l *EventLock) Record(pgid int, path string, deadline time.Time) error {
	b, _ := json.Marshal(lockRecord{PGID: pgid, Path: path, Deadline: deadline})
	if err := l.f.Truncate(0); err != nil {
		return err
	}
	_, err := l.f.WriteAt(b, 0)
	return err
}

// Clear removes the call's record.
func (l *EventLock) Clear() error { return l.f.Truncate(0) }

// Release clears the record and frees the lock.
func (l *EventLock) Release() {
	l.Clear()
	syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	l.f.Close()
}

// CallsDir returns the folder that holds each running call's own folder, creating it.
func (s Store) CallsDir() string {
	dir := filepath.Join(s.Dir, "calls")
	os.MkdirAll(dir, 0o700)
	return dir
}

// Tidy removes the folders of runs and calls that stopped before they cleaned up, and logs each event folder
// and each closed note that has no log line. The caller holds the event lock, so no call is running.
func (s Store) Tidy(now time.Time) error {
	os.RemoveAll(filepath.Join(s.Dir, "calls"))
	for _, r := range s.eventRoots() {
		// A link is no root folder of the store; rede neither follows nor removes through it.
		if !r.IsDir() {
			continue
		}
		events, _ := os.ReadDir(filepath.Join(s.Dir, "events", r.Name()))
		for _, t := range events {
			if strings.HasPrefix(t.Name(), ".tmp-") {
				os.RemoveAll(filepath.Join(s.Dir, "events", r.Name(), t.Name()))
			}
		}
	}
	entries, err := s.Entries()
	if err != nil {
		return err
	}
	logged := map[[2]string]bool{}
	for _, e := range entries {
		if e.Kind == KindEvent {
			logged[[2]string{e.Root, e.Event}] = true
		}
	}
	for _, ev := range s.eventDirs() {
		if logged[ev] {
			continue
		}
		ids := []string{}
		files, _ := os.ReadDir(filepath.Join(s.Dir, "events", ev[0], ev[1]))
		for _, f := range files {
			if id, ok := strings.CutSuffix(f.Name(), ".json"); ok && ValidID(id) {
				ids = append(ids, id)
			}
		}
		if err := s.Append(Entry{Time: now, Kind: KindEvent, Root: ev[0], Event: ev[1], Notes: &ids,
			Repaired: true}); err != nil {
			return err
		}
	}
	return s.logCloses()
}
