//go:build darwin || linux

package providers

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var agyPrompt = regexp.MustCompile(`(?:^|\n)>\s*(?:\n|$)`)

// agyEnv forces TERM=dumb so agy renders linearly (altScreen=false) instead of
// curses redraws that drop quota rows, and strips SSH session markers so agy
// keeps using the macOS Keychain when ai-limit was started over SSH.
func agyEnv(base []string) []string {
	env := make([]string, 0, len(base)+1)
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "TERM", "SSH_CLIENT", "SSH_CONNECTION", "SSH_TTY":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "TERM=dumb")
}

// runAgyCLI reads only /usage. A trust prompt needs the operator's decision,
// so never approve it silently or persist a raw terminal transcript.
func runAgyCLI(ctx context.Context, path string, now func() time.Time) (Data, error) {
	if path == "" {
		return nil, fail("agy_unavailable", false)
	}
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fail("agy_pty_unavailable", false)
	}
	defer master.Close()
	fd := int(master.Fd())
	slavePath, err := agySlavePath(fd)
	if err != nil || syscall.SetNonblock(fd, true) != nil {
		return nil, fail("agy_pty_setup_failed", false)
	}
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fail("agy_pty_open_failed", false)
	}
	// 60 rows fits the full 33-line Models & Quota panel on one screen; the
	// PageDown loop below stays as a fallback if the panel grows.
	size := [4]uint16{60, 100}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, slave.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&size[0])))
	if errno != 0 {
		slave.Close()
		return nil, fail("agy_pty_size_failed", false)
	}
	cmd := exec.CommandContext(ctx, path)
	cmd.Dir, _ = os.UserHomeDir()
	cmd.Env = agyEnv(os.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	err = cmd.Start()
	slave.Close()
	if err != nil {
		return nil, fail("agy_start_failed", false)
	}
	var graceful bool
	defer func() {
		if graceful {
			// Give /exit a short chance to finish before terminating the CLI.
			timer := time.AfterFunc(300*time.Millisecond, func() { _ = cmd.Process.Kill() })
			defer timer.Stop()
		} else {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()
	var transcript bytes.Buffer
	var chunk [8192]byte
	var sent bool
	var lastPage time.Time
	var text string
	pages := 0
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
		ended := false
		before := transcript.Len()
		for {
			n, err := syscall.Read(fd, chunk[:])
			if errors.Is(err, syscall.EAGAIN) {
				break
			}
			if err != nil || n == 0 {
				ended = true
				break
			}
			if transcript.Len()+n > googleMaxBytes {
				return nil, fail("agy_screen_too_large", false)
			}
			transcript.Write(chunk[:n])
		}
		if transcript.Len() != before {
			text = cleanAgy(transcript.String())
			if strings.Contains(text, "Do you trust the contents of this project?") {
				return nil, fail("agy_trust_required", false)
			}
			if strings.Contains(text, "Models & Quota") {
				if data, err := parseAgyScreen(text, now()); err == nil && agyComplete(data) {
					_, err = syscall.Write(fd, []byte("\x1b/exit\r"))
					graceful = err == nil
					return data, nil
				}
			}
		}
		if ended {
			return nil, fail("agy_partial_screen", false)
		}
		if !sent && strings.Contains(text, "Antigravity CLI") && agyPrompt.MatchString(text) {
			_, err = syscall.Write(fd, []byte("/usage\r"))
			sent = true
		} else if pages < 2 && strings.Contains(text, "Models & Quota") && strings.Contains(text, "Limit Remaining") && time.Since(lastPage) > 600*time.Millisecond {
			_, err = syscall.Write(fd, []byte("\x1b[6~"))
			pages++
			lastPage = time.Now()
		}
		if err != nil {
			return nil, fail("agy_pty_write_failed", false)
		}
	}
}
