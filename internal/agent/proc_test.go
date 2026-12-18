package agent

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// start starts name with args and stops it when the test ends, even after a failure.
func start(t *testing.T, name string, args []string, env []string) *proc {
	t.Helper()
	p, err := startProc(name, args, t.TempDir(), env, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.stop)
	return p
}

func exitedWithin(p *proc, d time.Duration) bool {
	select {
	case <-p.exited:
		return true
	default:
	}
	select {
	case <-p.exited:
		return true
	case <-time.After(d):
		return false
	}
}

func TestStopEndsTheAgentsChildrenToo(t *testing.T) {
	t.Parallel()
	pidFile := filepath.Join(t.TempDir(), "child pid")
	// The agent starts a child that keeps the output pipe open, then ignores its closed input.
	script := `sleep 300 & echo $! > "$1"; trap '' TERM; while :; do sleep 1; done`
	p := start(t, "sh", []string{"-c", script, "sh", pidFile}, os.Environ())
	var child int
	for range 50 {
		if b, err := os.ReadFile(pidFile); err == nil && len(strings.TrimSpace(string(b))) > 0 {
			child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("the child never started")
	}
	began := time.Now()
	p.stop()
	if took := time.Since(began); took > 12*time.Second {
		t.Errorf("stop took %s", took)
	}
	if !exitedWithin(p, 0) {
		t.Error("the agent is still running")
	}
	// The output pipe reaches EOF, since no child holds it.
	done := make(chan struct{})
	go func() { io.Copy(io.Discard, p.out); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("the output pipe stayed open")
	}
	time.Sleep(100 * time.Millisecond)
	if syscall.Kill(child, 0) == nil {
		syscall.Kill(child, syscall.SIGKILL)
		t.Error("the agent's child outlived stop")
	}
}

func TestAFailedWriteEndsTheAgent(t *testing.T) {
	t.Parallel()
	p := start(t, "sleep", []string{"30"}, os.Environ())
	p.timeout = 200 * time.Millisecond
	big := []byte(strings.Repeat("x", 1<<20))
	began := time.Now()
	err := p.write(big)
	if err == nil || time.Since(began) > 3*time.Second {
		t.Fatalf("write to a reader that never reads: %v after %s", err, time.Since(began))
	}
	if !strings.Contains(err.Error(), "read no input") || !strings.Contains(err.Error(), "rede stopped the agent") {
		t.Errorf("error: %v", err)
	}
	// Part of the line may be in the pipe, so the agent must not stay up to read it.
	if !exitedWithin(p, 5*time.Second) {
		t.Error("the agent outlived a failed write")
	}
}

func TestStopDoesNotWaitForABlockedWrite(t *testing.T) {
	t.Parallel()
	p := start(t, "sleep", []string{"30"}, os.Environ())
	wrote := make(chan error)
	go func() { wrote <- p.write([]byte(strings.Repeat("x", 1<<20))) }()
	time.Sleep(200 * time.Millisecond)
	began := time.Now()
	p.stop()
	if took := time.Since(began); took > 8*time.Second {
		t.Errorf("stop took %s behind a blocked write", took)
	}
	select {
	case err := <-wrote:
		if err == nil {
			t.Error("the blocked write succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Error("the blocked write never ended")
	}
}

func TestAnAgentThatExitsFreesItsInput(t *testing.T) {
	t.Parallel()
	p := start(t, "true", nil, os.Environ())
	if !exitedWithin(p, 5*time.Second) {
		t.Fatal("true did not exit")
	}
	if _, err := p.in.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the input is still open: %v", err)
	}
}

func TestTheAgentComesFromTheCallersPath(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	out := filepath.Join(t.TempDir(), "ran")
	script := "#!/bin/sh\necho mine > \"" + out + "\"\n"
	if err := os.WriteFile(filepath.Join(bin, "rede-test-agent"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// The host's own PATH lacks bin; the caller's has it, after a relative entry that is skipped.
	env := setEnv(os.Environ(), "PATH", "relative:"+bin+":"+os.Getenv("PATH"))
	p := start(t, "rede-test-agent", nil, env)
	if !exitedWithin(p, 5*time.Second) {
		t.Fatal("the agent did not exit")
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "mine\n" {
		t.Errorf("the caller's agent did not run: %q %v", b, err)
	}
	// A file this user may not run does not hide a later one that it may.
	if os.Getuid() != 0 {
		locked := t.TempDir()
		// Others may run it; its owner, this user, may not.
		os.WriteFile(filepath.Join(locked, "rede-test-agent"), []byte("#!/bin/sh\n"), 0o611)
		env = setEnv(os.Environ(), "PATH", locked+":"+bin)
		p := start(t, "rede-test-agent", nil, env)
		if !exitedWithin(p, 5*time.Second) || p.cmd.Path != filepath.Join(bin, "rede-test-agent") {
			t.Errorf("ran %s", p.cmd.Path)
		}
	}
	if _, err := startProc("rede-test-agent", nil, t.TempDir(), os.Environ(), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "not on the PATH of the rede start call") {
		t.Errorf("an agent missing from the caller's PATH: %v", err)
	}
}
