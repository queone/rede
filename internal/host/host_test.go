package host

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/queone/rede/internal/agent"
)

func gitInit(t *testing.T, dir string) {
	t.Helper()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
}

func TestRepoRootNeedsAGitWorkTreeRoot(t *testing.T) {
	t.Parallel()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(base, "repo")
	gitInit(t, repo)
	if got, err := repoRoot(repo); err != nil || got != repo {
		t.Errorf("repo: %q %v", got, err)
	}
	sub := filepath.Join(repo, "sub")
	os.Mkdir(sub, 0o755)
	if _, err := repoRoot(sub); err == nil || !strings.Contains(err.Error(), "rev-parse --show-toplevel") {
		t.Errorf("a subfolder: %v", err)
	}
	// An empty .git folder is not a work tree.
	bogus := filepath.Join(base, "bogus")
	os.MkdirAll(filepath.Join(bogus, ".git"), 0o755)
	if _, err := repoRoot(bogus); err == nil {
		t.Error("a bogus .git passed")
	}
	if _, err := repoRoot(filepath.Join(base, "missing")); err == nil {
		t.Error("a missing folder passed")
	}
	if _, err := repoRoot(""); err == nil {
		t.Error("an empty path passed")
	}
}

func TestRepoRootAcceptsALinkedWorktree(t *testing.T) {
	t.Parallel()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(base, "repo")
	gitInit(t, repo)
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"},
			args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("commit", "-q", "--allow-empty", "-m", "x")
	wt := filepath.Join(base, "wt")
	run("worktree", "add", "-q", wt)
	if got, err := repoRoot(wt); err != nil || got != wt {
		t.Errorf("worktree: %q %v", got, err)
	}
}

func TestRecordsRoundTripAndLoadSorted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := &Host{dir: dir}
	for _, n := range []string{"b", "a"} {
		if err := os.MkdirAll(filepath.Join(dir, "sessions", n), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := h.save(Record{Name: n, Agent: "claude", Repo: "/r", State: Idle,
			Answers: []Answer{{ID: "1", Decision: "deny", Reason: "R"}}}); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "sessions", "bad.json"), []byte("x"), 0o600)
	recs, err := LoadRecords(dir)
	if err != nil || len(recs) != 2 || recs[0].Name != "a" || recs[1].Answers[0].Reason != "R" {
		t.Errorf("records = %+v, %v", recs, err)
	}
	info, _ := os.Stat(filepath.Join(dir, "sessions", "a", "record.json"))
	if info.Mode().Perm() != 0o600 {
		t.Errorf("record mode %v", info.Mode().Perm())
	}
	if err := h.save(Record{Name: "missing"}); err == nil || !strings.Contains(err.Error(), "cannot save") {
		t.Errorf("save to a missing folder: %v", err)
	}
}

func newHost(t *testing.T) *Host {
	return &Host{dir: t.TempDir(), sessions: map[string]*session{}}
}

func TestHandleRefusesUnknownRequestsAndNames(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	if r := h.handle(Request{Op: "bogus"}); !strings.Contains(r.Error, "unknown request") {
		t.Errorf("bogus: %+v", r)
	}
	for _, op := range []string{"send", "wait", "answer", "stop"} {
		if r := h.handle(Request{Op: op, Name: "nobody"}); !strings.Contains(r.Error, "rede list") {
			t.Errorf("%s: %+v", op, r)
		}
	}
	if r := h.handle(Request{Op: "start", Agent: "claude", Name: "../x", Repo: "/"}); !strings.Contains(r.Error, "not valid") {
		t.Errorf("bad name: %+v", r)
	}
	if r := h.handle(Request{Op: "start", Agent: "gemini", Name: "x", Repo: "/"}); !strings.Contains(r.Error, "claude or codex") {
		t.Errorf("bad agent: %+v", r)
	}
	if r := h.handle(Request{Op: "list"}); r.Error != "" || len(r.Sessions) != 0 {
		t.Errorf("list: %+v", r)
	}
}

func TestStartRefusesANameThatDiffersOnlyInCaseOrHasAFolder(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	repo, _ := filepath.EvalSymlinks(t.TempDir())
	gitInit(t, repo)
	appDir := filepath.Join(h.dir, "sessions", "app")
	os.MkdirAll(appDir, 0o700)
	os.WriteFile(filepath.Join(appDir, "keep.txt"), []byte("x"), 0o600)
	h.sessions["app"] = newSession(Record{Name: "app", State: Stopped})
	r := h.start(Request{Op: "start", Agent: "claude", Name: "App", Repo: repo})
	if !strings.Contains(r.Error, "name App is in use") {
		t.Errorf("case variant: %+v", r)
	}
	// A folder with no readable record still reserves its name.
	ghost := filepath.Join(h.dir, "sessions", "ghost")
	os.MkdirAll(ghost, 0o700)
	os.WriteFile(filepath.Join(ghost, "record.json"), []byte("damaged"), 0o600)
	r = h.start(Request{Op: "start", Agent: "claude", Name: "ghost", Repo: repo})
	if !strings.Contains(r.Error, "name ghost is in use") || !strings.Contains(r.Error, "-n ghost-2 ") {
		t.Errorf("existing folder: %+v", r)
	}
	for _, p := range []string{filepath.Join(appDir, "keep.txt"), filepath.Join(ghost, "record.json")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("start removed %s", p)
		}
	}
}

// fakeSession is an agent.Session that the test drives.
type fakeSession struct {
	events   chan agent.Event
	mu       sync.Mutex
	sent     []string
	answers  []string
	sendErr  error
	answerFn func()
}

func (f *fakeSession) ID() string { return "fake" }
func (f *fakeSession) Send(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, text)
	return f.sendErr
}
func (f *fakeSession) Answer(id string, allow bool, reason string) error {
	if f.answerFn != nil {
		f.answerFn()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, id)
	return nil
}
func (f *fakeSession) Events() <-chan agent.Event { return f.events }
func (f *fakeSession) Stop() error {
	// As the real adapters do: report the exit, then close.
	f.events <- agent.Event{Exited: true}
	close(f.events)
	return nil
}

func liveSession(t *testing.T, h *Host, name string) (*session, *fakeSession) {
	t.Helper()
	os.MkdirAll(filepath.Join(h.dir, "sessions", name), 0o700)
	f := &fakeSession{events: make(chan agent.Event, 8)}
	s := newSession(Record{Name: name, Agent: "claude", Repo: "/r", State: Idle})
	s.agent = f
	h.sessions[name] = s
	go h.pump(s)
	return s, f
}

// printed does what serveConn does after it writes r to a caller.
func printed(r Response) Response {
	if r.delivered != nil {
		r.delivered()
	}
	return r
}

// waitP is h.wait whose response reaches its caller.
func waitP(h *Host, name string, turn int, timeoutMS int64) Response {
	return printed(h.wait(name, turn, timeoutMS))
}

func TestAReplyStaysUnreadWhenItsCallerHasGone(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	s, _ := liveSession(t, h, "s")
	h.mu.Lock()
	s.turn = 1
	s.results[1] = &result{reply: "r1"}
	h.mu.Unlock()
	call := func(read bool) {
		client, server := net.Pipe()
		done := make(chan struct{})
		go func() { h.serveConn(server); close(done) }()
		client.Write([]byte(`{"op":"wait","name":"s","timeout_ms":1000}` + "\n"))
		if read {
			line, _ := bufio.NewReader(client).ReadBytes('\n')
			if !strings.Contains(string(line), `"reply":"r1"`) {
				t.Errorf("response %s", line)
			}
		}
		client.Close()
		<-done
	}
	// The caller sends its wait, then goes before the reply is written.
	call(false)
	h.mu.Lock()
	if s.results[1].read {
		t.Error("a reply no caller got counts as printed")
	}
	h.mu.Unlock()
	call(true)
	h.mu.Lock()
	if !s.results[1].read {
		t.Error("a reply the caller got still counts as unread")
	}
	h.mu.Unlock()
}

// turn sends text to the fake as one turn, has the fake reply with reply, and returns what send printed.
// With a short timeout, send gives up before the reply comes.
func turn(t *testing.T, h *Host, f *fakeSession, text, reply string, timeoutMS int64) Response {
	t.Helper()
	f.mu.Lock()
	before := len(f.sent)
	f.mu.Unlock()
	done := make(chan Response, 1)
	go func() { done <- printed(h.send(Request{Name: "s", Text: text, TimeoutMS: timeoutMS})) }()
	limit := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.sent)
		f.mu.Unlock()
		if n > before {
			break
		}
		if time.Now().After(limit) {
			t.Fatalf("the fake never got %q", text)
		}
		time.Sleep(5 * time.Millisecond)
	}
	var r Response
	if timeoutMS < 1000 {
		r = <-done
	}
	f.events <- agent.Event{Reply: &reply}
	if timeoutMS >= 1000 {
		r = <-done
	}
	// Let the pump record the reply before the next turn.
	for {
		h.mu.Lock()
		st := h.sessions["s"].rec.State
		h.mu.Unlock()
		if st == Idle {
			return r
		}
		if time.Now().After(limit) {
			t.Fatalf("the session never went idle after %q", text)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestALateReaderGetsItsOwnTurnsReply(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	_, f := liveSession(t, h, "s")
	// The first send gives up before its reply comes.
	if r := turn(t, h, f, "one", "reply one", 50); !strings.Contains(r.Error, "still working") {
		t.Fatalf("first send got %+v", r)
	}
	if r := turn(t, h, f, "two", "reply two", 5000); r.Reply == nil || *r.Reply != "reply two" {
		t.Errorf("second send got %+v", r)
	}
	// A plain wait prints the first turn's reply, which no call has printed yet.
	if r := waitP(h, "s", 0, 1000); r.Reply == nil || *r.Reply != "reply one" {
		t.Errorf("late reader got %+v", r)
	}
	// The first sender, resuming late, still gets its own turn's reply.
	if r := waitP(h, "s", 1, 1000); r.Reply == nil || *r.Reply != "reply one" {
		t.Errorf("late first sender got %+v", r)
	}
	if r := waitP(h, "s", 0, 1000); r.Reply == nil || *r.Reply != "reply two" {
		t.Errorf("idle wait got %+v", r)
	}
}

func TestAnUnreadResultOutlivesManyLaterTurns(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	_, f := liveSession(t, h, "s")
	if r := turn(t, h, f, "t1", "reply 1", 50); !strings.Contains(r.Error, "still working") {
		t.Fatalf("first send got %+v", r)
	}
	for i := 2; i <= keptResults+4; i++ {
		if r := turn(t, h, f, "t", fmt.Sprintf("reply %d", i), 5000); r.Reply == nil {
			t.Fatalf("turn %d got %+v", i, r)
		}
	}
	if r := waitP(h, "s", 0, 1000); r.Reply == nil || *r.Reply != "reply 1" {
		t.Errorf("the unread first result: %+v", r)
	}
	// A result stays for 16 turns from when a call printed it, not from its own turn.
	if r := turn(t, h, f, "t", "one more", 5000); r.Reply == nil {
		t.Fatalf("one more turn: %+v", r)
	}
	if r := waitP(h, "s", 1, 1000); r.Reply == nil || *r.Reply != "reply 1" {
		t.Errorf("the first result one turn after it was printed: %+v", r)
	}
	// A printed result older than the kept turns is gone, and asking for it says so.
	if r := waitP(h, "s", 2, 1000); !strings.Contains(r.Error, "no longer kept") {
		t.Errorf("an old printed result: %+v", r)
	}
	if r := waitP(h, "s", keptResults+4, 1000); r.Reply == nil || *r.Reply != fmt.Sprintf("reply %d", keptResults+4) {
		t.Errorf("the last result: %+v", r)
	}
	if r := waitP(h, "s", keptResults+5, 1000); r.Reply == nil || *r.Reply != "one more" {
		t.Errorf("the last result: %+v", r)
	}
}

func TestCodexLinkCheckCoversAMissingHomeAndAnOldRecord(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	user := t.TempDir()
	os.WriteFile(filepath.Join(user, "auth.json"), []byte("{}"), 0o600)
	// A session still starting is skipped: its home is being made.
	h.sessions["a"] = newSession(Record{Name: "a", Agent: "codex", State: Starting,
		CodexAuth: filepath.Join(user, "auth.json")})
	if err := h.checkCodexLinks(); err != nil {
		t.Errorf("a starting session: %v", err)
	}
	h.sessions["a"].rec.State = Stopped
	err := h.checkCodexLinks()
	if err == nil || !strings.Contains(err.Error(), "cannot be read") || !strings.Contains(err.Error(), "mkdir -p") {
		t.Errorf("a missing home: %v", err)
	}
	home := agent.SessionCodexHome(filepath.Join(h.dir, "sessions", "a"))
	if err := agent.MakeCodexHome(home, user); err != nil {
		t.Fatal(err)
	}
	if err := h.checkCodexLinks(); err != nil {
		t.Errorf("a good link: %v", err)
	}
	h.sessions["b"] = newSession(Record{Name: "b", Agent: "codex", State: Stopped})
	if err := h.checkCodexLinks(); err == nil || !strings.Contains(err.Error(), "does not name the sign-in") {
		t.Errorf("a record without the sign-in path: %v", err)
	}
}

func TestSuggestedNamesStayValid(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	long := strings.Repeat("a", maxName)
	h.sessions[long] = newSession(Record{Name: long, State: Stopped})
	if n := h.freeName(long); len(n) > maxName || !validName.MatchString(n) || n == long {
		t.Errorf("free name %q", n)
	}
	// A folder rede cannot check does not hold up the suggestion.
	if os.Getuid() != 0 {
		sessions := filepath.Join(h.dir, "sessions")
		os.MkdirAll(sessions, 0o700)
		os.Chmod(sessions, 0)
		defer os.Chmod(sessions, 0o700)
		done := make(chan string)
		go func() { done <- h.freeName("x") }()
		select {
		case n := <-done:
			if n != "x-2" {
				t.Errorf("free name %q", n)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("freeName did not return")
		}
	}
}

func TestAnswerIsSavedBeforeDeliveryAndNotDeliveredWhenSavingFails(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	s, f := liveSession(t, h, "s")
	h.mu.Lock()
	s.prompts = []agent.Prompt{{ID: "1", Tool: "Write", Target: "/x"}, {ID: "2", Tool: "Bash", Target: "ls"}}
	s.rec.State = Waiting
	s.turn = 1
	h.mu.Unlock()
	f.answerFn = func() {
		b, _ := os.ReadFile(filepath.Join(h.dir, "sessions", "s", "record.json"))
		var r Record
		json.Unmarshal(b, &r)
		if len(r.Answers) == 0 || r.Answers[len(r.Answers)-1].Reason != "why" {
			t.Errorf("the answer was not saved before delivery: %s", b)
		}
	}
	if r := h.answer(Request{Name: "s", ID: "1", Allow: false, Reason: "why", TimeoutMS: 1000}); len(r.Prompts) != 1 {
		t.Fatalf("after answering 1: %+v", r)
	}
	f.answerFn = nil
	b, _ := os.ReadFile(filepath.Join(h.dir, "sessions", "s", "record.json"))
	if !strings.Contains(string(b), `"delivered": true`) {
		t.Errorf("record after delivery: %s", b)
	}
	// With the session folder gone, the answer cannot be saved, so it is not delivered.
	os.RemoveAll(filepath.Join(h.dir, "sessions", "s"))
	r := h.answer(Request{Name: "s", ID: "2", Allow: true, TimeoutMS: 1000})
	if !strings.Contains(r.Error, "was not delivered") {
		t.Errorf("unsaved answer: %+v", r)
	}
	f.mu.Lock()
	if len(f.answers) != 1 {
		t.Errorf("delivered %v", f.answers)
	}
	f.mu.Unlock()
	h.mu.Lock()
	if len(s.prompts) != 1 || len(s.rec.Answers) != 1 {
		t.Errorf("prompts %v answers %v", s.prompts, s.rec.Answers)
	}
	h.mu.Unlock()
}

func TestSendErrorEndsTheTurnWithThatError(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	_, f := liveSession(t, h, "s")
	f.sendErr = errors.New("pipe closed")
	r := h.send(Request{Name: "s", Text: "x", TimeoutMS: 1000})
	if !strings.Contains(r.Error, "cannot send the turn: pipe closed") {
		t.Errorf("send: %+v", r)
	}
	if r := h.send(Request{Name: "s", Text: "y", TimeoutMS: 1000}); !strings.Contains(r.Error, "pipe closed") {
		t.Errorf("a second send: %+v", r)
	}
}

func TestStopWaitsForALaunchInProgress(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	os.MkdirAll(filepath.Join(h.dir, "sessions", "s"), 0o700)
	s := newSession(Record{Name: "s", Agent: "claude", Repo: "/r", State: Starting})
	h.sessions["s"] = s
	got := make(chan Response)
	go func() { got <- h.stop("s") }()
	select {
	case r := <-got:
		t.Fatalf("stop returned during the launch: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
	f := &fakeSession{events: make(chan agent.Event, 8)}
	h.mu.Lock()
	s.agent = f
	s.rec.State = Idle
	changedLocked(s)
	h.mu.Unlock()
	go h.pump(s)
	if r := <-got; r.Error != "" {
		t.Errorf("stop: %+v", r)
	}
	h.mu.Lock()
	if s.rec.State != Stopped {
		t.Errorf("state %s", s.rec.State)
	}
	h.mu.Unlock()
}

func TestWaitOnAStoppedSessionNamesAFreeName(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.sessions["s"] = newSession(Record{Name: "s", Agent: "codex", Repo: "/r", State: Stopped})
	h.sessions["s-2"] = newSession(Record{Name: "s-2", State: Stopped})
	r := waitP(h, "s", 0, 1000)
	if !strings.Contains(r.Error, "rede start -a codex -n s-3 /r") {
		t.Errorf("wait: %+v", r)
	}
	if r := h.stop("s"); r.Error != "" {
		t.Errorf("stop of a stopped session: %+v", r)
	}
}
