package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

const (
	ExtensionOrigin = "chrome-extension://hmhnhjcnnfnomamchipnpjlljiiekkkl"
	ReceiverAddr    = "127.0.0.1:17656"
)

type challenge struct {
	ticket, profile, account string
	binding                  []string
}
type receiver struct {
	pages   *Pages
	wanted  map[string]challenge
	outcome map[string]bool
	started time.Time
	mu      sync.Mutex
	done    chan struct{}
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	if q.Method != "POST" {
		w.WriteHeader(501)
		return
	}
	media, _, _ := mime.ParseMediaType(q.Header.Get("Content-Type"))
	if q.URL.RequestURI() != "/website-reading" || q.Header.Get("Origin") != ExtensionOrigin || q.Host != ReceiverAddr || media != "application/json" {
		w.WriteHeader(403)
		return
	}
	if q.ContentLength <= 0 || q.ContentLength > 4096 {
		w.WriteHeader(400)
		return
	}
	b, e := io.ReadAll(io.LimitReader(q.Body, 4097))
	var msg struct {
		Ticket  string  `json:"ticket"`
		Reading Reading `json:"reading"`
	}
	if e != nil || int64(len(b)) != q.ContentLength || json.Unmarshal(b, &msg) != nil {
		w.WriteHeader(400)
		return
	}
	row, e := Validate(msg.Reading, time.Now())
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.wanted[row.Provider]
	if e != nil || !ok || subtle.ConstantTimeCompare([]byte(c.ticket), []byte(msg.Ticket)) != 1 || row.Account != c.account || model.Time(row.ObservedAt).Before(r.started) {
		w.WriteHeader(400)
		return
	}
	if _, e = r.pages.save(row, c.binding); e != nil {
		w.WriteHeader(400)
		return
	}
	delete(r.wanted, row.Provider)
	r.outcome[row.Provider] = true
	w.WriteHeader(204)
	if len(r.wanted) == 0 {
		close(r.done)
	}
}

// Refresh is exclusively for an explicit user click. Never launch Chrome
// from a background quota check or an ordinary GET.
func (p *Pages) Refresh(ctx context.Context, enabled []string) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r := &receiver{pages: p, wanted: map[string]challenge{}, outcome: map[string]bool{}, done: make(chan struct{})}
	valid := regexp.MustCompile("^(Default|Profile [0-9]+)$")
	for _, name := range enabled {
		s, e := p.Load(name)
		if e != nil || s == nil || len(s.Binding) == 0 {
			continue
		}
		profile := s.Binding[0]
		if name == "openai" {
			var ok bool
			profile, ok = strings.CutPrefix(profile, "Chrome/")
			if !ok {
				continue
			}
		}
		if !valid.MatchString(profile) {
			continue
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		r.wanted[name] = challenge{hex.EncodeToString(nonce[:]), profile, s.Reading.Account, s.Binding}
		r.outcome[name] = false
	}
	if len(r.wanted) == 0 || ctx.Err() != nil {
		return r.outcome
	}
	l, e := net.Listen("tcp4", ReceiverAddr)
	if e != nil {
		return r.outcome
	}
	srv := http.Server{Handler: r, ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 8192}
	r.started = time.Now().Truncate(time.Microsecond)
	for name, c := range r.wanted {
		cmd := exec.Command("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "--profile-directory="+c.profile, PageSource(name)+"#ai-limit-refresh="+c.ticket)
		if cmd.Start() == nil {
			go cmd.Wait()
		}
	}
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = srv.Serve(l) }()
	select {
	case <-ctx.Done():
	case <-r.done:
	case <-stopped:
	}
	shutdown, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	if srv.Shutdown(shutdown) != nil {
		_ = srv.Close()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wanted = nil
	return r.outcome
}
