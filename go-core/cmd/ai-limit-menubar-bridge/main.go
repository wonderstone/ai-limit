// ai-limit-menubar-bridge runs as a private subprocess of the AppKit app.
// Each input line receives a JSON acknowledgement with no account data.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/engine"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func main() {
	if code := run(engine.DefaultConfig(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

// run returns the process exit code. A zero code returns from main normally.
func run(cfg engine.Config, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if cfg.Home == "" {
		return 1
	}
	if len(args) == 1 && args[0] == "import-page" {
		data, err := io.ReadAll(io.LimitReader(stdin, 4097))
		pages := &store.Pages{Dir: store.ConfigDir(cfg.Home)}
		if err == nil {
			err = pages.Import(data)
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if len(args) != 0 {
		return 2
	}
	produce(cfg, stdin, stdout)
	return 0
}

// refresher is the part of engine.MenuBridge that the line protocol drives.
type refresher interface {
	RefreshPages(context.Context) map[string]bool
	Refresh(context.Context, engine.MenuInput) error
}

// bridgeCreditsTimeout lets the background producer wait for slow billing
// endpoints; the daemon keeps its own shorter foreground budget.
const bridgeCreditsTimeout = 35 * time.Second

// refreshTimeout leaves room for a full credit fetch plus local reads and the
// atomic write, while staying well under the app's own bridge timeout.
const refreshTimeout = 40 * time.Second

// bridgeProviderTimeout fits the three sequential Codex web requests,
// including remaining_balance batch details; ai-limitd keeps 5s.
const bridgeProviderTimeout = 10 * time.Second

func bridgeConfig(cfg engine.Config) engine.Config {
	if cfg.CreditsTimeout < bridgeCreditsTimeout {
		cfg.CreditsTimeout = bridgeCreditsTimeout
	}
	if cfg.ProviderTimeout < bridgeProviderTimeout {
		cfg.ProviderTimeout = bridgeProviderTimeout
	}
	return cfg
}

func produce(cfg engine.Config, input io.Reader, output io.Writer) {
	serve(engine.NewMenuBridge(bridgeConfig(cfg)), input, output)
}

func serve(bridge refresher, input io.Reader, output io.Writer) {
	reader := bufio.NewScanner(input)
	reader.Buffer(make([]byte, 64<<10), 2<<20)
	reply := json.NewEncoder(output)
	for reader.Scan() {
		result := struct {
			OK    bool            `json:"ok"`
			Pages map[string]bool `json:"pages,omitempty"`
		}{}
		request, err := engine.DecodeMenuInput(bytes.NewReader(reader.Bytes()))
		if err == nil {
			if request.Force {
				result.Pages = bridge.RefreshPages(context.Background())
			}
			ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
			err = bridge.Refresh(ctx, request)
			cancel()
		}
		result.OK = err == nil
		if err := reply.Encode(result); err != nil {
			return
		}
	}
}
