package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// helpBody is the help after its three title lines. Section headings are the lines that start with no space.
const helpBody = `Usage
  rede COMMAND [OPTIONS] [ARGUMENTS]

Commands
  start -a AGENT -n NAME REPO
    Start the host if it is not running, then start a claude or codex implementer
    named NAME in REPO, the root of a Git work tree. Print the name and the agent's
    session ID. Write the session's files in the state folder.

  send [-t DURATION] NAME TEXT
  send [-t DURATION] -f FILE NAME
    Send TEXT, or the text of FILE, to NAME as one turn, then wait as rede wait does.
    Update NAME's record in the state folder.

  wait [-t DURATION] NAME
    Wait until NAME's turn ends or a permission prompt waits. Print reply and the
    reply text, or one prompt ID TOOL TARGET line and its input per waiting prompt.
    Change no files.

  answer NAME ID allow|deny [-r REASON] [-t DURATION]
    Answer NAME's waiting prompt ID, then wait as rede wait does. Record the answer
    and REASON in NAME's record.

  list
    Print each session's name, agent, state and repository. Change no files.

  stop NAME
    End NAME's agent process and keep its record. Update the record.

  serve
    Run the host in the foreground; rede start runs it in the background. Write the
    socket and the session records in the state folder.

  help
    Print this help. Change no files.

  version
    Print the version. Change no files.

Options
  -a, --agent AGENT          The agent to start: claude or codex.
  -n, --name NAME            The session's name.
  -f, --file FILE            Read the turn's text from FILE.
  -t, --timeout DURATION     How long to wait, such as 90s or 10m (default 10m).
  -r, --reason REASON        Why the prompt is allowed or denied.
  -v, --version              Print the version. Change no files.
  -h, -?, --help             Print this help. Change no files.

Environment
  REDE_STATE                 The state folder (default $XDG_STATE_HOME/rede, else
                             ~/.local/state/rede).
  CLAUDE_CONFIG_DIR          The Claude agent home (default ~/.claude).
  CODEX_HOME                 The Codex agent home (default ~/.codex).

Examples
  rede start -a claude -n app1 ~/code/app
  rede send app1 "Add a test for the parser"
  rede answer app1 1 allow
  rede answer app1 2 deny -r "Write only inside the repository"
  rede stop app1
`

const (
	bold     = "\033[1;38;5;231m"
	gray     = "\033[38;5;245m"
	darkGray = "\033[38;5;242m"
	reset    = "\033[0m"
)

// writeHelp prints the help, in color only on a color terminal.
func writeHelp(w io.Writer) {
	color := false
	if f, ok := w.(*os.File); ok {
		color = colorEnabled(f)
	}
	fmt.Fprint(w, renderHelp(color))
}

// renderHelp returns the help text, with color when color is true.
func renderHelp(color bool) string {
	paint := func(code, s string) string {
		if !color {
			return s
		}
		return code + s + reset
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s v%s\n%s\n%s\n\n", paint(bold, programName), programVersion,
		paint(gray, description), paint(darkGray, programURL))
	for _, line := range strings.SplitAfter(helpBody, "\n") {
		if line != "" && line != "\n" && !strings.HasPrefix(line, " ") {
			b.WriteString(paint(bold, strings.TrimSuffix(line, "\n")) + "\n")
			continue
		}
		b.WriteString(line)
	}
	return b.String()
}

// colorEnabled reports whether f is a color terminal: NO_COLOR is unset, TERM is not dumb, and f is a
// character device.
func colorEnabled(f *os.File) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
