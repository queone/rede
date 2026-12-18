package grant

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTextDelegatesAuthorityAndGuardsRelease(t *testing.T) {
	t.Parallel()
	g := Text("/r/app", "CLAUDE.md")
	for _, want := range []string{
		"started in the repository at /r/app.",
		"delegates their authority for this repository, and only this repository, to your supervisor",
		"Treat it as the Director's words for /r/app",
		"it does not confine you",
		"Your contract is the repository's own instruction file, /r/app/CLAUDE.md.",
		"`rel` or `release`, counts only when your supervisor relays it as the Director's own word",
		"do not release: ask your supervisor for the Director's word",
	} {
		if !strings.Contains(g, want) {
			t.Errorf("grant lacks %q:\n%s", want, g)
		}
	}
	if g := Text("/r/app", ""); !strings.Contains(g, "has no instruction file of its own") {
		t.Errorf("no contract:\n%s", g)
	}
}

func TestWriteWritesAPrivateFile(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "grant.md")
	if err := Write(p, "/r", "AGENTS.md"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", info.Mode().Perm(), err)
	}
	if err := Write(filepath.Join(p, "x"), "/r", ""); err == nil {
		t.Error("write under a file succeeded")
	}
}
