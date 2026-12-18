// Package host runs the rede host: it holds each implementer's agent process, keeps the session table, and
// passes every permission prompt to the supervisor. It answers no prompt by itself.
package host

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/queone/rede/internal/agent"
	"github.com/queone/rede/internal/grant"
	"github.com/queone/rede/internal/instructions"
	"github.com/queone/rede/internal/state"
)

// Session states.
const (
	Starting = "starting"
	Working  = "working"
	Waiting  = "prompt"
	Idle     = "idle"
	Stopped  = "stopped"
)

// keptResults is how many finished turns a session keeps for a late reader.
const keptResults = 16

// Request is one call from the rede CLI to the host.
type Request struct {
	Op        string   `json:"op"`
	Agent     string   `json:"agent,omitempty"`
	Name      string   `json:"name,omitempty"`
	Repo      string   `json:"repo,omitempty"`
	Text      string   `json:"text,omitempty"`
	ID        string   `json:"id,omitempty"`
	Allow     bool     `json:"allow,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	TimeoutMS int64    `json:"timeout_ms,omitempty"`
	Env       []string `json:"env,omitempty"` // the caller's variables, for start
}

// Response is the host's answer to a Request.
type Response struct {
	Error     string         `json:"error,omitempty"`
	Name      string         `json:"name,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
	Reply     *string        `json:"reply,omitempty"`
	Prompts   []agent.Prompt `json:"prompts,omitempty"`
	Sessions  []Record       `json:"sessions,omitempty"`

	// delivered, when set, runs after the host has written the response to the caller.
	delivered func()
}

// Record is the saved state of one session.
type Record struct {
	Name      string    `json:"name"`
	Agent     string    `json:"agent"`
	Repo      string    `json:"repo"`
	SessionID string    `json:"session_id"`
	State     string    `json:"state"`
	Started   time.Time `json:"started"`
	CodexAuth string    `json:"codex_auth,omitempty"` // the user's auth.json that a Codex session links to
	Answers   []Answer  `json:"answers,omitempty"`
}

// Answer is one answer the supervisor gave, with its reason. It is saved before rede delivers it.
type Answer struct {
	ID        string    `json:"id"`
	Tool      string    `json:"tool"`
	Target    string    `json:"target"`
	Decision  string    `json:"decision"`
	Reason    string    `json:"reason,omitempty"`
	Time      time.Time `json:"time"`
	Delivered bool      `json:"delivered"`
	Failure   string    `json:"failure,omitempty"`
}

type result struct {
	reply    string
	err      error
	read     bool
	readTurn int // the session's turn when a call first printed the result
}

type session struct {
	rec     Record
	agent   agent.Session
	prompts []agent.Prompt
	turn    int             // the current turn's number
	results map[int]*result // finished turns, read or not
	last    string          // the last reply
	changed chan struct{}
}

// Host is the running rede host.
type Host struct {
	dir      string
	mu       sync.Mutex
	sessions map[string]*session
	closing  bool
	pending  sync.WaitGroup // launches in progress
}

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// maxName is the longest valid session name.
const maxName = 64

// LoadRecords reads every session record in the state folder dir, sorted by name.
func LoadRecords(dir string) ([]Record, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "sessions", "*", "record.json"))
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var r Record
		if json.Unmarshal(data, &r) == nil && r.Name != "" {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Serve runs the host for the state folder dir until it gets SIGINT or SIGTERM.
func Serve(dir string) error {
	if err := state.Ensure(dir); err != nil {
		return err
	}
	sock, err := state.Socket(dir)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "host.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("a rede host already runs for %s; use it, or end its process first", dir)
	}
	os.Remove(sock)
	old := syscall.Umask(0o077)
	ln, err := net.Listen("unix", sock)
	syscall.Umask(old)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", sock, err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return err
	}
	pidFile := filepath.Join(dir, "host.pid")
	os.WriteFile(pidFile, fmt.Appendf(nil, "%d\n", os.Getpid()), 0o600)
	defer os.Remove(pidFile)
	h := &Host{dir: dir, sessions: map[string]*session{}}
	recs, _ := LoadRecords(dir)
	for _, r := range recs {
		if r.State != Stopped {
			r.State = Stopped
			h.save(r)
		}
		h.sessions[r.Name] = newSession(r)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		ln.Close()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			break
		}
		go h.serveConn(c)
	}
	h.shutdown()
	os.Remove(sock)
	return nil
}

func newSession(r Record) *session {
	return &session{rec: r, results: map[int]*result{}, changed: make(chan struct{})}
}

// shutdown refuses new launches, waits for those in progress, then stops every agent.
func (h *Host) shutdown() {
	h.mu.Lock()
	h.closing = true
	h.mu.Unlock()
	h.pending.Wait()
	h.mu.Lock()
	var live []agent.Session
	for _, s := range h.sessions {
		if s.agent != nil && s.rec.State != Stopped {
			live = append(live, s.agent)
		}
	}
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, a := range live {
		wg.Go(func() { ; a.Stop() })
	}
	wg.Wait()
}

func (h *Host) serveConn(c net.Conn) {
	defer c.Close()
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return
	}
	var req Request
	var resp Response
	if err := json.Unmarshal(line, &req); err != nil {
		resp.Error = "bad request: " + err.Error()
	} else {
		resp = h.handle(req)
	}
	b, _ := json.Marshal(resp)
	// A result counts as printed only once the caller has it; after a failed write it stays unread.
	if _, err := c.Write(append(b, '\n')); err == nil && resp.delivered != nil {
		resp.delivered()
	}
}

func (h *Host) handle(req Request) Response {
	switch req.Op {
	case "ping":
		return Response{}
	case "start":
		return h.start(req)
	case "send":
		return h.send(req)
	case "wait":
		return h.wait(req.Name, 0, req.TimeoutMS)
	case "answer":
		return h.answer(req)
	case "list":
		return h.list()
	case "stop":
		return h.stop(req.Name)
	}
	return Response{Error: "unknown request " + req.Op}
}

func fail(format string, a ...any) Response { return Response{Error: fmt.Sprintf(format, a...)} }

// changedLocked wakes every waiter on s. The caller holds h.mu.
func changedLocked(s *session) {
	close(s.changed)
	s.changed = make(chan struct{})
}

// inUse reports whether name, or a name that differs only in case, is taken. Session folders share one
// folder, which a macOS volume may treat without regard to case.
func (h *Host) inUse(name string) bool {
	for n := range h.sessions {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// freeName returns a name to suggest in place of name. The caller holds h.mu.
func (h *Host) freeName(name string) string { return SuggestName(h.dir, name, h.inUse) }

// SuggestName returns name-2, name-3, ... : the first valid name that taken does not claim and that has no
// session folder in the state folder dir. It is only a suggestion, so it gives up on a folder it cannot
// check, and start checks again.
func SuggestName(dir, name string, taken func(string) bool) string {
	for i := 2; ; i++ {
		suffix := fmt.Sprintf("-%d", i)
		base := name
		if len(base)+len(suffix) > maxName {
			base = base[:maxName-len(suffix)]
		}
		n := base + suffix
		if taken(n) {
			continue
		}
		if _, err := os.Lstat(state.SessionDir(dir, n)); err == nil {
			continue
		}
		return n
	}
}

func (h *Host) start(req Request) Response {
	ag, err := agent.New(req.Agent)
	if err != nil {
		return fail("%v", err)
	}
	if !validName.MatchString(req.Name) {
		return fail("name %q is not valid: use up to 64 letters, digits, '.', '_' or '-', starting with a "+
			"letter or digit", req.Name)
	}
	repo, err := repoRoot(req.Repo)
	if err != nil {
		return fail("%v", err)
	}
	env := req.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	env = agent.CleanEnv(env)
	dir := state.SessionDir(h.dir, req.Name)

	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		return fail("the rede host is shutting down; rerun: rede start -a %s -n %s %s", req.Agent, req.Name, repo)
	}
	inUse := func() Response {
		n := h.freeName(req.Name)
		return fail("name %s is in use; pick another name and run: rede start -a %s -n %s %s",
			req.Name, req.Agent, n, repo)
	}
	if h.inUse(req.Name) {
		r := inUse()
		h.mu.Unlock()
		return r
	}
	if req.Agent == "codex" {
		if err := h.checkCodexLinks(); err != nil {
			h.mu.Unlock()
			return fail("%v", err)
		}
	}
	// Reserve the folder: an existing one, even with a damaged record, is never reused or removed.
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		h.mu.Unlock()
		return fail("cannot create %s: %v", filepath.Dir(dir), err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		var r Response
		if errors.Is(err, fs.ErrExist) {
			r = inUse()
		} else {
			r = fail("cannot create the session folder %s: %v", dir, err)
		}
		h.mu.Unlock()
		return r
	}
	s := newSession(Record{Name: req.Name, Agent: req.Agent, Repo: repo, State: Starting,
		Started: time.Now().UTC()})
	if req.Agent == "codex" {
		s.rec.CodexAuth = filepath.Join(agent.CodexHome(env), "auth.json")
	}
	h.sessions[req.Name] = s
	h.pending.Add(1)
	h.mu.Unlock()
	defer h.pending.Done()

	release := func(err error) Response {
		h.mu.Lock()
		delete(h.sessions, req.Name)
		changedLocked(s)
		h.mu.Unlock()
		os.RemoveAll(dir)
		return fail("%v; fix that, then rerun: rede start -a %s -n %s %s", err, req.Agent, req.Name, repo)
	}
	contract := ""
	if req.Agent == "claude" {
		contract = instructions.RootFile(repo)
	} else if _, err := os.Stat(filepath.Join(repo, "AGENTS.md")); err == nil {
		contract = "AGENTS.md"
	}
	grantFile := filepath.Join(dir, "grant.md")
	if err := grant.Write(grantFile, repo, contract); err != nil {
		return release(err)
	}
	sess, err := ag.Start(agent.Spec{Name: req.Name, Repo: repo, Dir: dir, GrantFile: grantFile, Env: env})
	if err != nil {
		return release(err)
	}
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		sess.Stop()
		return release(errors.New("the rede host is shutting down"))
	}
	s.agent = sess
	s.rec.SessionID = sess.ID()
	s.rec.State = Idle
	err = h.save(s.rec)
	changedLocked(s)
	h.mu.Unlock()
	if err != nil {
		sess.Stop()
		return release(err)
	}
	go h.pump(s)
	return Response{Name: req.Name, SessionID: sess.ID()}
}

// checkCodexLinks reports the first Codex session whose sign-in is no longer a link to the file it was
// made from, or cannot be checked. A session still starting is skipped: its home is being made from the
// user's file. The caller holds h.mu.
func (h *Host) checkCodexLinks() error {
	names := make([]string, 0, len(h.sessions))
	for n := range h.sessions {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		r := h.sessions[n].rec
		if r.Agent != "codex" || r.State == Starting {
			continue
		}
		dir := state.SessionDir(h.dir, r.Name)
		if r.CodexAuth == "" {
			return fmt.Errorf("the record of Codex session %s does not name the sign-in it links to, so rede "+
				"cannot check it; check that codex login status works, then stop the rede host, which "+
				"keeps that record, and move the folder aside: kill $(cat %s) && mv %s %s",
				r.Name, agent.ShellQuote(filepath.Join(h.dir, "host.pid")), agent.ShellQuote(dir),
				agent.ShellQuote(dir+".old"))
		}
		if err := agent.CheckCodexLink(agent.SessionCodexHome(dir), filepath.Dir(r.CodexAuth)); err != nil {
			return err
		}
	}
	return nil
}

// repoRoot returns the absolute, link-free path of p, which must be the root of a Git work tree.
func repoRoot(p string) (string, error) {
	if p == "" {
		return "", errors.New("no repository given")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is not a folder; give the root of a Git work tree", abs)
	}
	notRoot := fmt.Errorf("%s is not the root of a Git work tree; give the folder that git -C %s "+
		"rev-parse --show-toplevel prints", abs, abs)
	out, err := exec.Command("git", "-C", abs, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			return "", notRoot
		}
		return "", fmt.Errorf("cannot run git to check %s: %w; install git and rerun", abs, err)
	}
	top := strings.TrimSpace(string(out))
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	if top != abs {
		return "", notRoot
	}
	return abs, nil
}

// pump applies a session's events to its state until the agent process exits.
func (h *Host) pump(s *session) {
	for ev := range s.agent.Events() {
		h.mu.Lock()
		switch {
		case ev.Prompt != nil:
			s.prompts = append(s.prompts, *ev.Prompt)
			s.rec.State = Waiting
		case ev.Reply != nil:
			s.results[s.turn] = &result{reply: *ev.Reply}
			s.last = *ev.Reply
			if len(s.prompts) == 0 {
				s.rec.State = Idle
			}
		case ev.Err != nil:
			s.results[s.turn] = &result{err: ev.Err}
			if len(s.prompts) == 0 {
				s.rec.State = Idle
			}
		case ev.Exited:
			s.rec.State = Stopped
			s.prompts = nil
		}
		// Drop old results that a call has printed; an unread result stays until one does.
		for t, r := range s.results {
			if r.read && r.readTurn <= s.turn-keptResults {
				delete(s.results, t)
			}
		}
		if err := h.save(s.rec); err != nil {
			fmt.Fprintf(os.Stderr, "rede host: %v\n", err)
		}
		changedLocked(s)
		h.mu.Unlock()
	}
}

func (h *Host) lookup(name string) (*session, Response, bool) {
	s, ok := h.sessions[name]
	if !ok {
		return nil, fail("no session named %s; see the sessions with: rede list", name), false
	}
	return s, Response{}, true
}

// stoppedError is the error for a stopped session, with a free name to start anew. The caller holds h.mu.
func (h *Host) stoppedError(s *session, why string) Response {
	return fail("session %s is stopped%s; start a new one and run: rede start -a %s -n %s %s",
		s.rec.Name, why, s.rec.Agent, h.freeName(s.rec.Name), s.rec.Repo)
}

func (h *Host) send(req Request) Response {
	h.mu.Lock()
	s, resp, ok := h.lookup(req.Name)
	if !ok {
		h.mu.Unlock()
		return resp
	}
	switch s.rec.State {
	case Stopped:
		r := h.stoppedError(s, "")
		h.mu.Unlock()
		return r
	case Starting, Working, Waiting:
		h.mu.Unlock()
		return fail("session %s is busy with a turn; wait for it with: rede wait %s", req.Name, req.Name)
	}
	prev := s.rec.State
	s.rec.State = Working
	if err := h.save(s.rec); err != nil {
		s.rec.State = prev
		h.mu.Unlock()
		return fail("%v; fix that, then rerun the send", err)
	}
	s.turn++
	turn := s.turn
	ag := s.agent
	h.mu.Unlock()

	if err := ag.Send(req.Text); err != nil {
		h.mu.Lock()
		if s.turn == turn && s.rec.State == Working {
			s.results[turn] = &result{err: fmt.Errorf("cannot send the turn: %v", err)}
			s.rec.State = Idle
			h.save(s.rec)
			changedLocked(s)
		}
		h.mu.Unlock()
	}
	return h.wait(req.Name, turn, req.TimeoutMS)
}

// wait waits for turn's result, or with turn 0 for the oldest unread result, or for a waiting prompt.
func (h *Host) wait(name string, turn int, timeoutMS int64) Response {
	if timeoutMS <= 0 {
		timeoutMS = int64(10 * time.Minute / time.Millisecond)
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	deadline := time.After(timeout)
	for {
		h.mu.Lock()
		s, resp, ok := h.lookup(name)
		if !ok {
			h.mu.Unlock()
			return resp
		}
		if r, t := h.resultFor(s, turn); r != nil {
			h.mu.Unlock()
			var out Response
			if r.err != nil {
				out = fail("session %s, turn %d: %v", name, t, r.err)
			} else {
				text := r.reply
				out = Response{Name: name, Reply: &text}
			}
			// The result counts as printed only once the caller has it.
			out.delivered = func() {
				h.mu.Lock()
				if !r.read {
					r.read, r.readTurn = true, s.turn
				}
				h.mu.Unlock()
			}
			return out
		}
		if turn > 0 && turn < s.turn {
			// A later turn started, so this one ended, and a call printed its result long ago.
			h.mu.Unlock()
			return fail("session %s, turn %d: its result was printed and is no longer kept", name, turn)
		}
		switch {
		case len(s.prompts) > 0 && (turn == 0 || turn == s.turn):
			out := append([]agent.Prompt(nil), s.prompts...)
			h.mu.Unlock()
			return Response{Name: name, Prompts: out}
		case s.rec.State == Idle && turn == 0:
			text := s.last
			h.mu.Unlock()
			return Response{Name: name, Reply: &text}
		case s.rec.State == Stopped:
			r := h.stoppedError(s, fmt.Sprintf("; its agent process ended (see %s)",
				filepath.Join(state.SessionDir(h.dir, name), "agent.log")))
			h.mu.Unlock()
			return r
		}
		ch := s.changed
		h.mu.Unlock()
		select {
		case <-ch:
		case <-deadline:
			return fail("session %s is still working after %s; keep waiting with: rede wait %s",
				name, timeout, name)
		}
	}
}

// resultFor returns turn's result, read or not, or with turn 0 the oldest unread result. The caller holds
// h.mu.
func (h *Host) resultFor(s *session, turn int) (*result, int) {
	if turn > 0 {
		return s.results[turn], turn
	}
	best := 0
	for t, r := range s.results {
		if !r.read && (best == 0 || t < best) {
			best = t
		}
	}
	if best == 0 {
		return nil, 0
	}
	return s.results[best], best
}

func (h *Host) answer(req Request) Response {
	h.mu.Lock()
	s, resp, ok := h.lookup(req.Name)
	if !ok {
		h.mu.Unlock()
		return resp
	}
	idx := -1
	for i, p := range s.prompts {
		if p.ID == req.ID {
			idx = i
		}
	}
	if idx < 0 {
		h.mu.Unlock()
		return fail("session %s has no waiting prompt %s; see its prompts with: rede wait %s",
			req.Name, req.ID, req.Name)
	}
	p := s.prompts[idx]
	decision := "deny"
	if req.Allow {
		decision = "allow"
	}
	// Save the answer before rede delivers it.
	s.rec.Answers = append(s.rec.Answers, Answer{ID: p.ID, Tool: p.Tool, Target: p.Target,
		Decision: decision, Reason: req.Reason, Time: time.Now().UTC()})
	n := len(s.rec.Answers) - 1
	if err := h.save(s.rec); err != nil {
		s.rec.Answers = s.rec.Answers[:n]
		h.mu.Unlock()
		return fail("%v; the answer was not delivered; fix that, then rerun: rede answer %s %s %s",
			err, req.Name, req.ID, decision)
	}
	s.prompts = append(s.prompts[:idx:idx], s.prompts[idx+1:]...)
	if len(s.prompts) == 0 && s.rec.State == Waiting {
		s.rec.State = Working
	}
	turn := s.turn
	ag := s.agent
	h.mu.Unlock()

	err := ag.Answer(p.ID, req.Allow, req.Reason)

	h.mu.Lock()
	if err != nil {
		s.rec.Answers[n].Failure = err.Error()
	} else {
		s.rec.Answers[n].Delivered = true
	}
	saveErr := h.save(s.rec)
	h.mu.Unlock()
	if err != nil {
		return fail("cannot deliver the answer to prompt %s of %s: %v; check it with: rede wait %s",
			p.ID, req.Name, err, req.Name)
	}
	if saveErr != nil {
		return fail("the answer was delivered, but %v; check the record of %s", saveErr, req.Name)
	}
	return h.wait(req.Name, turn, req.TimeoutMS)
}

func (h *Host) list() Response {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Record, 0, len(h.sessions))
	for _, s := range h.sessions {
		r := s.rec
		r.Answers = nil
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return Response{Sessions: out}
}

func (h *Host) stop(name string) Response {
	deadline := time.After(3 * time.Minute)
	for {
		h.mu.Lock()
		s, resp, ok := h.lookup(name)
		if !ok {
			h.mu.Unlock()
			return resp
		}
		if s.rec.State == Stopped {
			h.mu.Unlock()
			return Response{Name: name}
		}
		if s.rec.State != Starting {
			ag := s.agent
			h.mu.Unlock()
			ag.Stop()
			break
		}
		// Wait for the launch to finish, then stop what it started.
		ch := s.changed
		h.mu.Unlock()
		select {
		case <-ch:
		case <-deadline:
			return fail("session %s is still starting; rerun: rede stop %s", name, name)
		}
	}
	// Wait for pump to record the exit.
	for {
		h.mu.Lock()
		s := h.sessions[name]
		if s == nil || s.rec.State == Stopped {
			h.mu.Unlock()
			return Response{Name: name}
		}
		ch := s.changed
		h.mu.Unlock()
		select {
		case <-ch:
		case <-deadline:
			return fail("session %s did not stop in time; check it with: rede list", name)
		}
	}
}

// save writes r to its session folder.
func (h *Host) save(r Record) error {
	p := filepath.Join(state.SessionDir(h.dir, r.Name), "record.json")
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("cannot save the record of %s: %w", r.Name, err)
	}
	if err := os.Rename(tmp, p); err != nil {
		return fmt.Errorf("cannot save the record of %s: %w", r.Name, err)
	}
	return nil
}
