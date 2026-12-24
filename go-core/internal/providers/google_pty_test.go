//go:build darwin || linux

package providers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestAgyEnvForcesDumbTermAndStripsSSH(t *testing.T) {
	got := agyEnv([]string{
		"HOME=/Users/x",
		"TERM=xterm-256color",
		"PATH=/usr/bin:/bin",
		"SSH_CLIENT=1.2.3.4 1 2",
		"SSH_CONNECTION=1 2 3 4",
		"SSH_TTY=/dev/ttys001",
		"SSH_AUTH_SOCK=/tmp/agent.sock",
		"TERM=",
		"TERMINFO=/usr/share/terminfo",
		"LANG=en_US.UTF-8",
	})
	want := []string{
		"HOME=/Users/x",
		"PATH=/usr/bin:/bin",
		"SSH_AUTH_SOCK=/tmp/agent.sock",
		"TERMINFO=/usr/share/terminfo",
		"LANG=en_US.UTF-8",
		"TERM=dumb",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("agyEnv = %q, want %q", got, want)
	}
	if got := agyEnv([]string{"HOME=/h"}); !slices.Equal(got, []string{"HOME=/h", "TERM=dumb"}) {
		t.Fatalf("agyEnv without TERM = %q", got)
	}
	if got := agyEnv(nil); !slices.Equal(got, []string{"TERM=dumb"}) {
		t.Fatalf("agyEnv(nil) = %q", got)
	}
}

func TestGoogleAntigravityPTY(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("SSH_CLIENT", "1.2.3.4 1 2")
	t.Setenv("SSH_CONNECTION", "1 2 3 4")
	t.Setenv("SSH_TTY", "/dev/ttys001")
	executable := filepath.Join(t.TempDir(), "fixture")
	// The fixture exits before the prompt unless agy would see TERM=dumb, no
	// SSH markers, and (when stty can read it) a 60x100 window.
	script := "#!/bin/sh\n" +
		"[ \"$TERM\" = dumb ] && [ -z \"${SSH_CLIENT:-}\" ] && [ -z \"${SSH_CONNECTION:-}\" ] && [ -z \"${SSH_TTY:-}\" ] || exit 3\n" +
		"if sz=$(stty size 2>/dev/null); then [ \"$sz\" = '60 100' ] || exit 4; fi\n" +
		"printf 'Antigravity CLI\\n> '\nread -r line\n[ \"$line\" = /usage ] || exit 1\ncat <<'SCREEN'\n" + agyTestScreen + agyTestDisabled + "\nSCREEN\n"
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	d, err := runAgyCLI(ctx, executable, time.Now)
	if err != nil && err.Error() == "agy_pty_unavailable" {
		t.Skip("host sandbox denies /dev/ptmx")
	}
	if err != nil || !agyComplete(d) {
		t.Fatalf("PTY usage drive %v %v", d, err)
	}
}
