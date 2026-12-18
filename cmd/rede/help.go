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
  event REPO TAG
    Read the facts about REPO's release TAG and about each repository under the
    root that adopts it, make one read-only Claude call, and write a note for each
    repository that needs to know. REPO must be gavel. Change no repository; write
    the notes and the log in the state folder.

  notes [-a]
    Print the open notes for the repository that holds this folder, which must sit
    directly under the root, that this session has not seen. Record them as seen in
    the state folder. Print nothing when there is nothing new.

  close ID useful|wrong REASON
    Close note ID as useful or wrong, with REASON. Write the note and the log in
    the state folder.

  log
    Print the counts of events, calls, notes and closes, and the spend. Change no
    files.

  help
    Print this help. Change no files.

  version
    Print the version. Change no files.

Options
  -a, --all                  Print every open note, seen or not.
  -v, --version              Print the version. Change no files.
  -h, -?, --help             Print this help. Change no files.

Environment
  REDE_ROOT                  The folder that holds the repositories (default
                             ~/code).
  REDE_STATE                 The state folder (default $XDG_STATE_HOME/rede, else
                             ~/.local/state/rede).
  REDE_SESSION               The session that reads notes (default
                             $CLAUDE_CODE_SESSION_ID, else $CODEX_THREAD_ID).

Examples
  rede event gavel v0.67.0
  rede notes
  rede close 3f2a9c1b0d4e useful "updated check.sh before the update"
  rede log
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
