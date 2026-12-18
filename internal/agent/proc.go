package agent

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// xOK asks access(2) whether this user may run a file.
const xOK = 1

// maxOutput bounds what rede keeps of a call's standard output.
const maxOutput = 16 << 20

// gateExit is the status of a gated start that rede never released.
const gateExit = 125

// lookPath finds name on the PATH in env, the caller's, like exec.LookPath. It skips relative PATH entries.
func lookPath(name string, env []string) (string, error) {
	if filepath.Base(name) != name {
		return name, nil
	}
	for _, dir := range filepath.SplitList(getEnv(env, "PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		// The file must be one this user may run; a later one may be, when this one is not.
		if info, err := os.Stat(p); err == nil && !info.IsDir() && syscall.Access(p, xOK) == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s is not on PATH; install it or fix PATH, then rerun", name)
}

// runSpec says how to run one process to its end.
type runSpec struct {
	name    string // found on env's PATH
	args    []string
	dir     string
	env     []string
	stdin   []byte
	timeout time.Duration
	extra   []*os.File // inherited by the process, such as the event lock
	// started is called once the process group exists, before the program runs, with the group and the
	// program's path. An error stops it before the program runs.
	started func(pgid int, path string) error
}

// errTimeout and errSignal end a run that rede stopped.
var (
	errTimeout = errors.New("ran past its time limit")
	errSignal  = errors.New("was stopped by a signal to rede")
)

// gated is a started process group whose program waits until rede releases it.
type gated struct {
	cmd    *exec.Cmd
	path   string
	pgid   int
	gate   *os.File // the write end of the gate; closing it unreleased ends the start
	stdout *limitedBuffer
	stderr *tailBuffer
}

// startGated starts a shell in a new process group that waits on a gate pipe, then runs s's program in its
// place, so the group keeps the shell's ID. If rede dies before it releases the gate, the pipe closes and the
// shell exits without running the program.
func startGated(s runSpec) (*gated, error) {
	path, err := lookPath(s.name, s.env)
	if err != nil {
		return nil, err
	}
	gateR, gateW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	fd := 3 + len(s.extra)
	script := fmt.Sprintf(`read -r _ <&%d || exit %d; exec %d<&- "$0" "$@"`, fd, gateExit, fd)
	g := &gated{path: path, gate: gateW, stdout: &limitedBuffer{}, stderr: &tailBuffer{}}
	g.cmd = exec.Command("/bin/sh", append([]string{"-c", script, path}, s.args...)...)
	g.cmd.Dir = s.dir
	g.cmd.Env = s.env
	g.cmd.Stdin = bytes.NewReader(s.stdin)
	g.cmd.Stdout = g.stdout
	g.cmd.Stderr = g.stderr
	g.cmd.ExtraFiles = append(append([]*os.File{}, s.extra...), gateR)
	g.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A child that keeps an output pipe open cannot hold up Wait for long.
	g.cmd.WaitDelay = 5 * time.Second
	err = g.cmd.Start()
	gateR.Close()
	if err != nil {
		gateW.Close()
		return nil, fmt.Errorf("cannot start %s: %w", path, err)
	}
	g.pgid = g.cmd.Process.Pid
	return g, nil
}

// release lets the program run.
func (g *gated) release() error {
	_, err := g.gate.Write([]byte("go\n"))
	g.gate.Close()
	return err
}

// kill ends the whole process group.
func (g *gated) kill() { syscall.Kill(-g.pgid, syscall.SIGKILL) }

// runProc runs s in its own process group and returns its standard output and the tail of its standard
// error. The time limit, a SIGINT or SIGTERM to rede, and the end of the run each kill the whole group, so
// no child outlives the call while rede lives.
func runProc(s runSpec) ([]byte, string, error) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)
	g, err := startGated(s)
	if err != nil {
		return nil, "", err
	}
	defer g.kill()
	done := make(chan error, 1)
	go func() { done <- g.cmd.Wait() }()
	if s.started != nil {
		if err := s.started(g.pgid, g.path); err != nil {
			g.gate.Close()
			g.kill()
			<-done
			return nil, g.stderr.String(), err
		}
	}
	if err := g.release(); err != nil {
		g.kill()
		<-done
		return nil, g.stderr.String(), fmt.Errorf("cannot release %s: %w", s.name, err)
	}
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case err = <-done:
	case <-timer.C:
		g.kill()
		<-done
		err = fmt.Errorf("%s %w (%s)", s.name, errTimeout, s.timeout)
	case got := <-sig:
		g.kill()
		<-done
		err = fmt.Errorf("%s %w (%s)", s.name, errSignal, got)
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		err = fmt.Errorf("%s exited with status %d", s.name, ee.ExitCode())
	}
	return g.stdout.Bytes(), g.stderr.String(), err
}

// limitedBuffer keeps the first maxOutput bytes written to it.
type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := maxOutput - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// tailBuffer keeps the last 2 KiB written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 2048 {
		t.b = t.b[len(t.b)-2048:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
