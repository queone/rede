package agent

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// xOK asks access(2) whether this user may run a file.
const xOK = 1

// writeTimeout bounds each write to an agent's input, so an agent that stops reading cannot block rede.
var writeTimeout = 30 * time.Second

// proc is one agent process in its own process group, with its input and output pipes.
type proc struct {
	cmd       *exec.Cmd
	mu        sync.Mutex // serializes writes
	in        *os.File   // the write end of the agent's input
	out       *os.File   // the read end of the agent's output
	exited    chan struct{}
	timeout   time.Duration // bounds each write
	closeOnce sync.Once
}

// lookPath finds name on the PATH in env, not on the host's own PATH, so each caller's agent binary runs.
// Like exec.LookPath, it skips relative PATH entries.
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
	return "", fmt.Errorf("%s is not on the PATH of the rede start call; install it or fix PATH, then rerun", name)
}

// startProc starts name, found on env's PATH, in dir with env. Its stderr goes to stderr.
func startProc(name string, args []string, dir string, env []string, stderr io.Writer) (*proc, error) {
	path, err := lookPath(name, env)
	if err != nil {
		return nil, err
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A child that keeps stderr open cannot hold up Wait for long.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}
	inR.Close()
	outW.Close()
	p := &proc{cmd: cmd, in: inW, out: outR, exited: make(chan struct{}), timeout: writeTimeout}
	go func() {
		cmd.Wait()
		// End any child the agent left behind, so none holds the output pipe open, and free the input.
		p.kill()
		p.closeIn()
		close(p.exited)
	}()
	return p, nil
}

// closeIn closes the agent's input once. A write in progress then fails at once.
func (p *proc) closeIn() { p.closeOnce.Do(func() { p.in.Close() }) }

// kill ends the agent's process group.
func (p *proc) kill() { syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL) }

// write writes one line to the agent within the write timeout. A write that fails ends the agent, since its
// input may now hold part of a line or the agent has stopped reading; the session then shows as stopped.
func (p *proc) write(b []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.in.SetWriteDeadline(time.Now().Add(p.timeout))
	if err == nil {
		_, err = p.in.Write(append(b, '\n'))
	}
	if err != nil {
		p.kill()
		p.closeIn()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			err = fmt.Errorf("the agent read no input for %s", p.timeout)
		}
		return fmt.Errorf("%w; rede stopped the agent", err)
	}
	return nil
}

// stop closes the agent's input, gives it five seconds from now to exit, then kills its process group. It
// does not wait for a write in progress: closing the input ends that write.
func (p *proc) stop() {
	p.closeIn()
	select {
	case <-p.exited:
		return
	case <-time.After(5 * time.Second):
	}
	p.kill()
	select {
	case <-p.exited:
	case <-time.After(10 * time.Second):
	}
}
