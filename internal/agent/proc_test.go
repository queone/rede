package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// withPath returns the environment with PATH set to path.
func withPath(path string) []string {
	out := []string{"PATH=" + path}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") {
			out = append(out, kv)
		}
	}
	return out
}

// script writes an executable shell script named name in a new folder and returns that folder.
func script(t *testing.T, name, body string) string {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestRunProcPassesInputAndReturnsOutput(t *testing.T) {
	t.Parallel()
	bin := script(t, "rede-test-agent", "cat; echo err >&2\n")
	out, stderr, err := runProc(runSpec{name: "rede-test-agent", dir: t.TempDir(),
		env: withPath("relative:" + bin + ":/usr/bin:/bin"), stdin: []byte("facts"), timeout: 5 * time.Second})
	if err != nil || string(out) != "facts" || stderr != "err\n" {
		t.Errorf("out %q stderr %q err %v", out, stderr, err)
	}
}

func TestRunProcKillsTheGroupAtTheTimeLimit(t *testing.T) {
	t.Parallel()
	pids := filepath.Join(t.TempDir(), "pids")
	bin := script(t, "rede-test-agent", "sleep 60 & echo $! > "+pids+"; sleep 60\n")
	var leader int
	start := time.Now()
	_, _, err := runProc(runSpec{name: "rede-test-agent", dir: t.TempDir(), env: withPath(bin + ":/usr/bin:/bin"),
		timeout: 300 * time.Millisecond, started: func(pgid int, _ string) error { leader = pgid; return nil }})
	if !errors.Is(err, errTimeout) || time.Since(start) > 10*time.Second {
		t.Fatalf("err %v after %s", err, time.Since(start))
	}
	b, _ := os.ReadFile(pids)
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	time.Sleep(100 * time.Millisecond)
	if alive(leader) || child == 0 || alive(child) {
		t.Errorf("leader %d or child %d still runs", leader, child)
	}
}

func TestRunProcReportsAFailedExitAndAStartRefusal(t *testing.T) {
	t.Parallel()
	bin := script(t, "rede-test-agent", "echo bad >&2; exit 3\n")
	env := withPath(bin + ":/usr/bin:/bin")
	_, stderr, err := runProc(runSpec{name: "rede-test-agent", dir: t.TempDir(), env: env, timeout: 5 * time.Second})
	if err == nil || !strings.Contains(err.Error(), "status 3") || stderr != "bad\n" {
		t.Errorf("exit: %v %q", err, stderr)
	}
	refused := errors.New("no")
	_, _, err = runProc(runSpec{name: "rede-test-agent", dir: t.TempDir(), env: env, timeout: 5 * time.Second,
		started: func(int, string) error { return refused }})
	if !errors.Is(err, refused) {
		t.Errorf("started refusal: %v", err)
	}
}

// TestTheProgramWaitsForItsRecord shows that the program runs only after the started hook returns, and never
// when rede closes the gate unreleased, as when it dies before it records the call.
func TestTheProgramWaitsForItsRecord(t *testing.T) {
	t.Parallel()
	mark := filepath.Join(t.TempDir(), "ran")
	bin := script(t, "rede-test-agent", "echo $$ > "+mark+"\n")
	env := withPath(bin + ":/usr/bin:/bin")
	var leader int
	_, _, err := runProc(runSpec{name: "rede-test-agent", dir: t.TempDir(), env: env, timeout: 5 * time.Second,
		started: func(pgid int, _ string) error {
			leader = pgid
			time.Sleep(200 * time.Millisecond)
			if _, err := os.Stat(mark); err == nil {
				t.Error("the program ran before its record")
			}
			return nil
		}})
	b, _ := os.ReadFile(mark)
	if err != nil || strings.TrimSpace(string(b)) != strconv.Itoa(leader) {
		t.Errorf("the program did not run as the group leader %d: %q %v", leader, b, err)
	}
	os.Remove(mark)
	g, err := startGated(runSpec{name: "rede-test-agent", dir: t.TempDir(), env: env})
	if err != nil {
		t.Fatal(err)
	}
	g.gate.Close()
	if err := g.cmd.Wait(); err == nil || g.cmd.ProcessState.ExitCode() != gateExit {
		t.Errorf("unreleased start: %v", err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the program ran with its gate closed")
	}
}

func TestTheProgramComesFromTheCallersPath(t *testing.T) {
	t.Parallel()
	bin := script(t, "rede-test-agent", "echo mine\n")
	// A file this user may not run does not hide a later one that it may.
	locked := t.TempDir()
	os.WriteFile(filepath.Join(locked, "rede-test-agent"), []byte("#!/bin/sh\n"), 0o611)
	var ran string
	out, _, err := runProc(runSpec{name: "rede-test-agent", dir: t.TempDir(), env: withPath(locked + ":" + bin),
		timeout: 5 * time.Second, started: func(_ int, p string) error { ran = p; return nil }})
	if err != nil || string(out) != "mine\n" || (os.Getuid() != 0 && ran != filepath.Join(bin, "rede-test-agent")) {
		t.Errorf("ran %s: %q %v", ran, out, err)
	}
	if _, _, err := runProc(runSpec{name: "rede-test-agent", env: withPath("/nonexistent")}); err == nil ||
		!strings.Contains(err.Error(), "not on PATH") {
		t.Errorf("missing program: %v", err)
	}
}

func TestBuffersKeepTheirBounds(t *testing.T) {
	t.Parallel()
	var b tailBuffer
	b.Write([]byte(strings.Repeat("a", 3000)))
	b.Write([]byte("end"))
	if s := b.String(); len(s) != 2048 || !strings.HasSuffix(s, "end") {
		t.Errorf("tail len %d", len(s))
	}
	var l limitedBuffer
	l.Write(make([]byte, maxOutput-1))
	if n, _ := l.Write([]byte("xyz")); n != 3 || l.Len() != maxOutput {
		t.Errorf("limited len %d", l.Len())
	}
}
