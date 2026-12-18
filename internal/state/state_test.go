package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

//gavel:serial sets REDE_STATE, XDG_STATE_HOME and HOME
func TestDirFollowsReDeStateThenXDGThenHome(t *testing.T) {
	t.Setenv("REDE_STATE", "/s/rede")
	t.Setenv("XDG_STATE_HOME", "/x")
	t.Setenv("HOME", "/h")
	if d, _ := Dir(); d != "/s/rede" {
		t.Errorf("REDE_STATE: %s", d)
	}
	t.Setenv("REDE_STATE", "")
	if d, _ := Dir(); d != "/x/rede" {
		t.Errorf("XDG_STATE_HOME: %s", d)
	}
	t.Setenv("XDG_STATE_HOME", "")
	if d, _ := Dir(); d != "/h/.local/state/rede" {
		t.Errorf("HOME: %s", d)
	}
}

func TestEnsureMakesAPrivateFolder(t *testing.T) {
	t.Parallel()
	d := filepath.Join(t.TempDir(), "st")
	if err := Ensure(d); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(d); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(d)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", info.Mode().Perm())
	}
	f := filepath.Join(t.TempDir(), "file")
	os.WriteFile(f, nil, 0o600)
	if err := Ensure(f); err == nil {
		t.Error("a file passed as the state folder")
	}
}

func TestSocketRefusesALongPath(t *testing.T) {
	t.Parallel()
	if p, err := Socket("/tmp/rd"); err != nil || p != "/tmp/rd/rede.sock" {
		t.Errorf("short: %s %v", p, err)
	}
	if _, err := Socket("/" + strings.Repeat("d", 120)); err == nil || !strings.Contains(err.Error(), "REDE_STATE") {
		t.Errorf("long: %v", err)
	}
	if SessionDir("/s", "n") != "/s/sessions/n" {
		t.Error("SessionDir")
	}
}
