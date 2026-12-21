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

func produce(cfg engine.Config, input io.Reader, output io.Writer) {
	serve(engine.NewMenuBridge(cfg), input, output)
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
			ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
			err = bridge.Refresh(ctx, request)
			cancel()
		}
		result.OK = err == nil
		if err := reply.Encode(result); err != nil {
			return
		}
	}
}
