package providers

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// CodexFallback is opt-in. The zero value never starts a CLI. Starting
// app-server outside an active window can begin a new five-hour period.
type CodexFallback struct {
	CLIPath           string
	WindowFile        string
	ApprovedNewWindow bool
	Snapshot          Data
}

func (f CodexFallback) active(now time.Time) bool {
	if f.WindowFile == "" {
		return false
	}
	file, e := os.Open(f.WindowFile)
	if e != nil {
		return false
	}
	defer file.Close()
	b, e := readBounded(file, 64)
	if e != nil {
		return false
	}
	t, ok := number(string(b))
	return ok && t > float64(now.Unix())
}

func (f CodexFallback) save(d Data) {
	reset, ok := number(obj(d["primary"])["resets_at"])
	if !ok || reset <= 0 || f.WindowFile == "" {
		return
	}
	tmp, e := os.CreateTemp(filepath.Dir(f.WindowFile), ".codex-window-*")
	if e != nil {
		return
	}
	defer os.Remove(tmp.Name())
	_, e = tmp.WriteString(strconv.FormatFloat(reset, 'f', -1, 64))
	if closeErr := tmp.Close(); e == nil && closeErr == nil {
		_ = os.Rename(tmp.Name(), f.WindowFile)
	}
}

// CurrentCodex returns the source separately. For a snapshot, err describes
// the failed live read. Never hide an expired or mismatched login with cache.
func (c *Client) CurrentCodex(ctx context.Context, sessions []Session, f CodexFallback) (Data, string, error) {
	d, e := c.Profiles(ctx, "codex", sessions)
	if e == nil {
		f.save(d)
		return d, "web", nil
	}
	var pe *Error
	if errors.As(e, &pe) {
		if pe.Code == "session_expired" || pe.Code == "account_mismatch" {
			return nil, pe.Code, e
		}
		if pe.Auth && pe.Code != "auth_unavailable" {
			return nil, "no_access", e
		}
	}
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if f.CLIPath != "" && (f.ApprovedNewWindow || f.active(c.now())) {
		d, e = c.codexRemote(ctx, f.CLIPath)
		if e == nil {
			f.save(d)
			return d, "live", nil
		}
	}
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	return f.Snapshot, "snapshot", e
}

func (c *Client) codexRemote(ctx context.Context, path string) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, fail("app_server_unavailable", false)
	}
	addr := listener.Addr().String()
	listener.Close()
	cmd := exec.CommandContext(ctx, path, "app-server", "--listen", "ws://"+addr)
	if cmd.Start() != nil {
		return nil, fail("app_server_start_failed", false)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() { _ = cmd.Process.Kill(); <-done }()
	dial := net.Dialer{Timeout: 100 * time.Millisecond}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		conn, err := dial.DialContext(ctx, "tcp4", addr)
		if err == nil {
			defer conn.Close()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			deadline, _ := ctx.Deadline()
			_ = conn.SetDeadline(deadline)
			return c.codexRPC(conn, addr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
			return nil, fail("app_server_exited", false)
		case <-tick.C:
		}
	}
}

var errRPC = errors.New("app_server_protocol_error")

// The local app-server uses unfragmented WebSocket JSON-RPC messages.
func (c *Client) codexRPC(conn io.ReadWriter, addr string) (Data, error) {
	nonce := make([]byte, 16)
	rand.Read(nonce)
	key := base64.StdEncoding.EncodeToString(nonce)
	req := "GET / HTTP/1.1\r\nHost: " + addr + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
	if _, e := io.WriteString(conn, req); e != nil {
		return nil, errRPC
	}
	lr := &io.LimitedReader{R: conn, N: 16384}
	reader := bufio.NewReader(lr)
	response, e := http.ReadResponse(reader, nil)
	if e != nil {
		return nil, errRPC
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if response.StatusCode != 101 || !strings.EqualFold(response.Header.Get("Upgrade"), "websocket") || response.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		return nil, errRPC
	}
	lr.N = 4 << 20
	params := Data{"clientInfo": Data{"name": "ai-limit", "title": "ai-limit", "version": "0"}, "capabilities": Data{"experimentalApi": true, "requestAttestation": false}}
	for i, method := range []string{"initialize", "account/rateLimits/read"} {
		payload, _ := json.Marshal(Data{"jsonrpc": "2.0", "id": i + 1, "method": method, "params": params})
		if writeFrame(conn, 1, payload) != nil {
			return nil, errRPC
		}
		params = nil
	}
	for {
		op, b, e := readFrame(reader)
		if e != nil || op == 8 {
			return nil, errRPC
		}
		if op == 9 {
			if len(b) > 125 || writeFrame(conn, 10, b) != nil {
				return nil, errRPC
			}
			continue
		}
		if op != 1 {
			continue
		}
		var msg Data
		if json.Unmarshal(b, &msg) != nil {
			return nil, errRPC
		}
		if msg["id"] != float64(2) {
			continue
		}
		result := obj(msg["result"])
		if msg["error"] != nil || len(obj(result["rateLimits"])) == 0 {
			return nil, errRPC
		}
		return NormalizeCodexRemote(result, c.now()), nil
	}
}

func writeFrame(w io.Writer, op byte, p []byte) error {
	h := []byte{128 | op}
	switch {
	case len(p) < 126:
		h = append(h, 128|byte(len(p)))
	case len(p) < 65536:
		h = binary.BigEndian.AppendUint16(append(h, 254), uint16(len(p)))
	default:
		h = binary.BigEndian.AppendUint64(append(h, 255), uint64(len(p)))
	}
	var mask [4]byte
	rand.Read(mask[:])
	h = append(h, mask[:]...)
	for i, b := range p {
		h = append(h, b^mask[i%4])
	}
	_, e := w.Write(h)
	return e
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var h [2]byte
	if _, e := io.ReadFull(r, h[:]); e != nil || h[0]&240 != 128 {
		return 0, nil, errRPC
	}
	size := uint64(h[1] & 127)
	switch size {
	case 126:
		var n uint16
		if binary.Read(r, binary.BigEndian, &n) != nil {
			return 0, nil, errRPC
		}
		size = uint64(n)
	case 127:
		if binary.Read(r, binary.BigEndian, &size) != nil {
			return 0, nil, errRPC
		}
	}
	if size > 1<<20 {
		return 0, nil, errRPC
	}
	var mask [4]byte
	if h[1]&128 != 0 {
		if _, e := io.ReadFull(r, mask[:]); e != nil {
			return 0, nil, errRPC
		}
	}
	b := make([]byte, size)
	if _, e := io.ReadFull(r, b); e != nil {
		return 0, nil, errRPC
	}
	for i := range b {
		b[i] ^= mask[i%4]
	}
	return h[0] & 15, b, nil
}
