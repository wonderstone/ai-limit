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
	cfg := engine.DefaultConfig()
	if cfg.Home == "" {
		os.Exit(1)
	}
	if len(os.Args) == 2 && os.Args[1] == "import-page" {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 4097))
		pages := &store.Pages{Dir: store.ConfigDir(cfg.Home)}
		if err == nil {
			err = pages.Import(data)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 1 {
		os.Exit(2)
	}
	produce(cfg, os.Stdin, os.Stdout)
}

func produce(cfg engine.Config, input io.Reader, output io.Writer) {
	bridge := engine.NewMenuBridge(cfg)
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
