//go:build darwin || linux

package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGoogleAntigravityPTY(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "fixture")
	script := "#!/bin/sh\nprintf 'Antigravity CLI\\n> '\nread -r line\n[ \"$line\" = /usage ] || exit 1\ncat <<'SCREEN'\n" + agyTestScreen + agyTestDisabled + "\nSCREEN\n"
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
