package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/queone/rede/internal/agent"
	"github.com/queone/rede/internal/gather"
	"github.com/queone/rede/internal/notes"
	"github.com/queone/rede/internal/state"
)

// The limits the Director set for each call (2026-12-18).
const (
	model       = "opus"
	dailyCalls  = 20
	factLimit   = 64 << 10
	callBudget  = 2.0
	callTimeout = 10 * time.Minute
)

// systemPrompt tells the model what to do with the facts.
const systemPrompt = `You are rede, a read-only advisor for the repositories under one folder. A repository has made a release.
You get facts, each with an ID such as F7 and its source: facts about the release, and facts about each
repository that adopts the released tool. Decide which adopters need to know about this release, and why.

Rules:
- Use only the facts. Anything the facts do not show is unknown; do not guess it.
- Write a note for an adopter only when a fact about the release and a fact about that adopter, other than
  its version and pin lines, together show a specific effect on that adopter's current state or work.
- Never write a note only because an adopter's version is behind the release.
- Name each adopter at most once.
- reason: in plain words, why this repository needs to know.
- step: one step the Director could take, or an empty string.
- evidence: the IDs of the facts that show it, at least one about the release and one about the adopter.
- Answer with an empty notes list when no adopter needs to know.`

// rootDir returns the real path of the root: $REDE_ROOT, else ~/code.
func rootDir() (string, error) {
	root := os.Getenv("REDE_ROOT")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot find the home folder: %w; set REDE_ROOT and rerun", err)
		}
		root = filepath.Join(home, "code")
	}
	real, err := filepath.Abs(root)
	if err == nil {
		real, err = filepath.EvalSymlinks(real)
	}
	if err != nil {
		return "", fmt.Errorf("the root %s cannot be read (%v); set REDE_ROOT to the folder that holds your "+
			"repositories, then rerun", root, err)
	}
	return real, nil
}

// store returns the state folder, created when create is true.
func store(create bool) (notes.Store, error) {
	dir, err := state.Dir()
	if err == nil && create {
		err = state.Ensure(dir)
	}
	return notes.Store{Dir: dir}, err
}

func runEvent(repo, tag string, stdout io.Writer) error {
	root, err := rootDir()
	if err != nil {
		return err
	}
	if _, err := gather.Check(root, repo, tag); err != nil {
		return err
	}
	s, err := store(true)
	if err != nil {
		return err
	}
	lock, err := s.LockEvent(time.Now())
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := s.Tidy(time.Now()); err != nil {
		return err
	}
	key, name := notes.RootKey(root), notes.EventName(repo, tag)
	if s.Done(root, repo, tag) {
		return fmt.Errorf("%s %s is done for %s: its notes are in %s; rede does not run an event twice",
			repo, tag, root, s.EventDir(root, repo, tag))
	}
	refuse := func(cause string) error {
		if err := s.Append(notes.Entry{Time: time.Now(), Kind: notes.KindRefusal, Root: key, Event: name,
			Cause: cause}); err != nil {
			return err
		}
		return errors.New(cause)
	}
	n, err := s.CallsOn(time.Now())
	if err != nil {
		return fmt.Errorf("%v; rede cannot count today's calls, so it makes none", err)
	}
	if n >= dailyCalls {
		return refuse(fmt.Sprintf("the daily cap of %d calls is reached (%d today); rerun rede event %s %s "+
			"tomorrow", dailyCalls, n, repo, tag))
	}
	ev, err := gather.Gather(root, repo, tag, s.ClosedFor(root))
	if err != nil {
		return err
	}
	r, err := ev.Render(factLimit)
	if errors.Is(err, gather.ErrTooBig) {
		return refuse(err.Error() + "; rede makes no call for this event")
	} else if err != nil {
		return err
	}
	if len(r.LeftOut) > 0 {
		if err := s.Append(notes.Entry{Time: time.Now(), Kind: notes.KindLeftOut, Root: key, Event: name,
			Facts: r.LeftOut}); err != nil {
			return err
		}
	}
	call := fmt.Sprintf("%x", time.Now().UnixNano())
	if err := s.Append(notes.Entry{Time: time.Now(), Kind: notes.KindCallStart, Call: call, Root: key,
		Event: name, Model: model, InputBytes: len(r.Input)}); err != nil {
		return err
	}
	timeout := callLimit()
	start := time.Now()
	ans, callErr := agent.ClaudeCall{Model: model, Budget: callBudget, Schema: notes.Schema,
		SystemPrompt: systemPrompt, Timeout: timeout, Env: os.Environ(), Input: r.Input, Lock: lock.File(),
		Dir:     s.CallsDir(),
		Started: func(pgid int, path string) error { return lock.Record(pgid, path, time.Now().Add(timeout)) },
	}.Run()
	lock.Clear()
	end := notes.Entry{Time: time.Now(), Kind: notes.KindCallEnd, Call: call, Root: key, Event: name,
		Model: ans.Model, Session: ans.SessionID, InputBytes: len(r.Input),
		Seconds: time.Since(start).Round(time.Millisecond).Seconds()}
	if ans.CostKnown {
		end.Cost = &ans.Cost
	}
	var found []notes.Note
	var drops []notes.Drop
	if callErr == nil {
		found, drops, callErr = notes.Check(ans.Output, ev, r.Sent, time.Now())
	}
	if callErr != nil {
		end.Error = callErr.Error()
	}
	if err := s.Append(end); err != nil {
		return err
	}
	if callErr != nil {
		return fmt.Errorf("%v; the event is not done, so rede event %s %s can run again", callErr, repo, tag)
	}
	for _, d := range drops {
		if err := s.Append(notes.Entry{Time: time.Now(), Kind: notes.KindDrop, Root: key, Event: name,
			Target: d.Target, Cause: d.Cause}); err != nil {
			return err
		}
	}
	ids, err := s.Publish(root, repo, tag, found)
	if err != nil {
		return err
	}
	if err := s.Append(notes.Entry{Time: time.Now(), Kind: notes.KindEvent, Root: key, Event: name,
		Notes: &ids}); err != nil {
		return err
	}
	cost := "unknown"
	if ans.CostKnown {
		cost = fmt.Sprintf("$%.2f", ans.Cost)
	}
	fmt.Fprintf(stdout, "%s %s: %d notes, %d dropped, cost %s\n", repo, tag, len(ids), len(drops), cost)
	for i, id := range ids {
		fmt.Fprintf(stdout, "  %s for %s\n", id, found[i].Target)
	}
	for _, d := range drops {
		fmt.Fprintf(stdout, "  dropped for %s: %s\n", d.Target, d.Cause)
	}
	return nil
}

// callLimit returns a call's time limit: callTimeout, or a shorter $REDE_TEST_CALL_TIMEOUT. Nothing lengthens it.
func callLimit() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("REDE_TEST_CALL_TIMEOUT")); err == nil && d > 0 && d < callTimeout {
		return d
	}
	return callTimeout
}

// session returns the calling session's ID: $REDE_SESSION, else Claude's, else Codex's, or "".
func session() string {
	for _, k := range []string{"REDE_SESSION", "CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// repoName returns the name of the repository directly under root that holds the working folder.
func repoName(root string) (string, error) {
	out, err := gather.Git("rev-parse", "--show-toplevel").Output()
	top := strings.TrimSpace(string(out))
	if err == nil {
		top, err = filepath.EvalSymlinks(top)
	}
	if err != nil || filepath.Dir(top) != root {
		return "", fmt.Errorf("this folder is not in a repository directly under %s; run rede notes in one, "+
			"or set REDE_ROOT to the folder that holds this repository", root)
	}
	return filepath.Base(top), nil
}

func runNotes(all bool, stdout, stderr io.Writer) error {
	root, err := rootDir()
	if err != nil {
		return err
	}
	name, err := repoName(root)
	if err != nil {
		return err
	}
	s, err := store(false)
	if err != nil {
		return err
	}
	sess := session()
	// A session that cannot take the seen lock, such as one whose sandbox cannot write the state folder,
	// still reads its notes; it cannot save them as seen.
	var saveErr error
	if sess != "" {
		unlock, err := s.LockSeen(sess)
		if err == nil {
			defer unlock()
		}
		saveErr = err
	}
	seen := map[string]bool{}
	if sess != "" && !all {
		seen = s.Seen(sess)
	}
	var ids []string
	var printErr error
	for _, n := range s.All() {
		if n.Root != root || n.Target != name || n.State != "open" || seen[n.ID] {
			continue
		}
		// Only a note written in full counts as seen.
		if _, printErr = io.WriteString(stdout, noteText(n)); printErr != nil {
			break
		}
		ids = append(ids, n.ID)
	}
	if sess != "" && len(ids) > 0 {
		if saveErr == nil {
			saveErr = s.SaveSeen(sess, ids)
		}
		if saveErr != nil {
			fmt.Fprintf(stderr, "rede: could not save which notes this session has seen (%v), so the next rede "+
				"notes shows them again\n", saveErr)
		}
	}
	if printErr != nil {
		return fmt.Errorf("cannot write the notes: %w", printErr)
	}
	return nil
}

// noteText is how rede notes prints note n.
func noteText(n notes.Note) string {
	var b strings.Builder
	fmt.Fprintf(&b, "note %s from %s %s, %s\n", n.ID, n.Source, n.Tag, n.Time.Local().Format("2006-01-02 15:04"))
	fmt.Fprintf(&b, "  Why: %s\n", n.Reason)
	if n.Step != "" {
		fmt.Fprintf(&b, "  Step for the Director: %s\n", n.Step)
	}
	b.WriteString("  Evidence:\n")
	for _, e := range n.Evidence {
		fmt.Fprintf(&b, "    %s %s\n", e.ID, e.Source)
		for line := range strings.SplitSeq(e.Text, "\n") {
			fmt.Fprintf(&b, "      %s\n", line)
		}
	}
	fmt.Fprintf(&b, "  Close it with: rede close %s useful|wrong REASON\n\n", n.ID)
	return b.String()
}

func runClose(id, as, reason string, stdout io.Writer) error {
	if !notes.ValidID(id) {
		return fmt.Errorf("%q is not a note ID; rede notes prints each note's ID", id)
	}
	if as != "useful" && as != "wrong" {
		return fmt.Errorf("close a note as useful or wrong, not %q; run: rede close %s useful|wrong REASON", as, id)
	}
	s, err := store(false)
	if err != nil {
		return err
	}
	repo := ""
	if root, err := rootDir(); err == nil {
		repo, _ = repoName(root)
	}
	n, err := s.Close(id, as, reason, repo, time.Now())
	switch {
	case errors.Is(err, notes.ErrNotFound):
		return fmt.Errorf("no note %s in %s; rede notes -a prints this repository's open notes", id, s.Dir)
	case errors.Is(err, notes.ErrClosed):
		return fmt.Errorf("note %s was closed on %s as %s: %s", id, n.Closed.Time.Local().Format("2006-01-02 15:04"),
			n.Closed.As, n.Closed.Reason)
	case errors.Is(err, notes.ErrNotLogged):
		fmt.Fprintf(stdout, "closed note %s as %s\n", id, as)
		return fmt.Errorf("%v; the next rede event adds the line", err)
	case err != nil:
		return fmt.Errorf("cannot close note %s: %v; rede must write the state folder %s, so a sandboxed session "+
			"runs rede close with approval to leave its sandbox", id, err, s.Dir)
	}
	fmt.Fprintf(stdout, "closed note %s as %s\n", id, as)
	return nil
}

func runLog(stdout io.Writer) error {
	s, err := store(false)
	if err != nil {
		return err
	}
	sum, err := s.Sum()
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "events          %d\n", sum.Events)
	fmt.Fprintf(stdout, "calls           %d (%d of unknown cost)\n", sum.Calls, sum.UnknownCost)
	fmt.Fprintf(stdout, "calls refused   %d\n", sum.Refused)
	fmt.Fprintf(stdout, "notes written   %d\n", sum.Written)
	fmt.Fprintf(stdout, "notes dropped   %d\n", sum.Dropped)
	fmt.Fprintf(stdout, "notes open      %d\n", sum.Open)
	fmt.Fprintf(stdout, "closed useful   %d\n", sum.Useful)
	fmt.Fprintf(stdout, "closed wrong    %d\n", sum.Wrong)
	fmt.Fprintf(stdout, "spend           $%.2f\n", sum.Spend)
	return nil
}
