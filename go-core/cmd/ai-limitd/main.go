package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/daemon"
	"github.com/wonderstone/ai-limit/go-core/internal/engine"
	"github.com/wonderstone/ai-limit/go-core/internal/server"
)

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// notify is the desktop notifier handed to the refresh worker; tests replace it.
var notify = daemon.Notify

func main() {
	ctx, stop := signalContext()
	code := exitCode(ctx, os.Args[1:], os.Stderr)
	stop()
	os.Exit(code)
}

// exitCode runs the daemon and maps its result to a process exit code. A
// second instance and --help both exit 0; any other failure exits 1.
func exitCode(ctx context.Context, args []string, stderr io.Writer) int {
	err := run(ctx, args)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, daemon.ErrRunning):
		fmt.Fprintln(stderr, daemon.ErrRunning)
		return 0
	}
	fmt.Fprintln(stderr, "ai-limitd:", err)
	return 1
}

func run(parent context.Context, args []string) error {
	return serve(parent, args, net.Listen)
}

func serve(parent context.Context, args []string, listen func(string, string) (net.Listener, error)) error {
	flags := flag.NewFlagSet("ai-limitd", flag.ContinueOnError)
	addr := os.Getenv("AI_LIMIT_API_HOST")
	if addr == "" {
		addr = server.DefaultHost
	}
	port := server.DefaultPort
	if raw := os.Getenv("AI_LIMIT_API_PORT"); raw != "" {
		var err error
		port, err = strconv.Atoi(raw)
		if err != nil {
			return errors.New("invalid port")
		}
	}
	flags.StringVar(&addr, "host", addr, "loopback address")
	flags.IntVar(&port, "port", port, "listening port")
	interval := flags.Duration("interval", daemon.Interval, "refresh interval")
	shadow := flags.Bool("shadow", false, "serve on demand without notifications, daemon state or disk cache writes")
	localOnly := flags.Bool("local-only", false, "use local observations without live collectors")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *interval <= 0 {
		return errors.New("invalid arguments")
	}
	address, err := server.Address(addr, port)
	if err != nil {
		return err
	}
	cfg := engine.DefaultConfig()
	cfg.ReadOnly = *shadow
	if cfg.Home == "" {
		return errors.New("home directory unavailable")
	}
	registry := engine.NewLiveRegistry
	if *localOnly {
		registry = engine.LocalRegistry
	}
	e := engine.New(cfg, registry(cfg))
	defer e.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	l, err := listen("tcp", address)
	if err != nil {
		return err
	}
	srv := server.New(e)
	srv.BaseContext = func(net.Listener) context.Context { return ctx }
	worker := daemon.Runner{Home: cfg.Home, Source: e, Notify: notify, Interval: *interval}
	apiDone, workerDone := make(chan error, 1), make(chan error, 1)
	go func() { apiDone <- srv.Serve(l) }()
	if *shadow {
		workerDone = nil
	} else {
		go func() { workerDone <- worker.Run(ctx) }()
	}
	fmt.Printf("ai-limit local API listening on http://%s\n", l.Addr())
	select {
	case <-ctx.Done():
	case err = <-apiDone:
	case err = <-workerDone:
		workerDone = nil
	}
	cancel()
	e.Close()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if s := srv.Shutdown(shutdown); s != nil {
		_ = srv.Close()
		if err == nil {
			err = s
		}
	}
	if workerDone != nil {
		select {
		case d := <-workerDone:
			if err == nil {
				err = d
			}
		case <-shutdown.Done():
			return shutdown.Err()
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
