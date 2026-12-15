// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Guix builds in GOPATH mode, where the GODEBUG defaults are those of Go
// 1.20 whatever go.mod says; that disables, among others, the method and
// wildcard patterns of net/http.ServeMux.
//go:debug default=go1.26

// Command santantone fetches rental adverts in the provinces of Bologna and
// Modena and shows them on a map.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"santantone/data"
	"santantone/internal/config"
	"santantone/internal/fetch"
	"santantone/internal/geo"
	"santantone/internal/scheduler"
	"santantone/internal/server"
	"santantone/internal/sources"
	"santantone/internal/store"
	"santantone/web"
)

// Version is set at link time with -ldflags "-X main.Version=…".
var Version = "0.1.0"

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, "santantone:", err)
		os.Exit(1)
	}
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: l}))
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "capture" {
		return capture(args[1:])
	}
	if len(args) > 0 && args[0] == "--version" {
		fmt.Println("santantone", Version)
		return nil
	}
	cfg, err := config.Load(args, os.Stderr)
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)

	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	db, err := store.Open(filepath.Join(cfg.StateDir, "santantone.db"))
	if err != nil {
		return err
	}
	defer db.Close()

	comuni, err := geo.ParseComuni(data.ComuniCSV)
	if err != nil {
		return err
	}
	srcs, err := sources.Lookup(cfg.Sources)
	if err != nil {
		return err
	}
	fetcher := fetch.NewRod(fetch.RodConfig{
		Chromium:    cfg.Chromium,
		ProfileDir:  filepath.Join(cfg.StateDir, "chromium-profile"),
		NoSandbox:   cfg.ChromiumNoSandbox,
		MinInterval: time.Duration(cfg.MinRequestInterval),
		Logger:      log,
	})
	defer fetcher.Close()
	sched := scheduler.New(scheduler.Config{
		Store:   db,
		Fetcher: fetcher,
		Resolver: &geo.Resolver{
			Comuni:   comuni,
			Geocoder: geo.NewNominatim("santantone/"+Version, db),
			Logger:   log,
		},
		Sources:   srcs,
		Searches:  cfg.Searches,
		Interval:  time.Duration(cfg.Interval),
		MaxPages:  cfg.MaxPagesPerRun,
		MaxChecks: *cfg.MaxChecksPerRun,
		Logger:    log,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr: cfg.Listen,
		Handler: (&server.Server{
			Store:     db,
			Scheduler: sched,
			Sources:   cfg.Sources,
			Web:       web.FS,
			Version:   Version,
			Logger:    log,
		}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	log.Info("santantone started", "version", Version, "url", "http://"+ln.Addr().String(),
		"state_dir", cfg.StateDir, "interval", time.Duration(cfg.Interval),
		"min_request_interval", time.Duration(cfg.MinRequestInterval),
		"max_pages_per_run", cfg.MaxPagesPerRun, "max_checks_per_run", *cfg.MaxChecksPerRun,
		"sources", cfg.Sources)

	done := make(chan struct{})
	go func() {
		defer close(done)
		sched.Loop(ctx)
	}()
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case <-ctx.Done():
	case err := <-errc:
		stop()
		<-done
		return err
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	<-done
	return nil
}

// capture renders one URL with the same browser recipe as the daemon and
// writes the HTML to standard output.  scripts/capture-fixture.sh uses it
// to record parser fixtures.
func capture(args []string) error {
	fset := flag.NewFlagSet("santantone capture", flag.ContinueOnError)
	chromium := fset.String("chromium", "", "Chromium/Chrome executable")
	profile := fset.String("profile", "", "browser profile `directory` (default: a temporary one)")
	noSandbox := fset.Bool("chromium-no-sandbox", false, "disable the Chromium sandbox")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if fset.NArg() != 1 {
		return errors.New("usage: santantone capture [flags] URL")
	}
	dir := *profile
	if dir == "" {
		tmp, err := os.MkdirTemp("", "santantone-capture-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		dir = tmp
	}
	f := fetch.NewRod(fetch.RodConfig{
		Chromium:   *chromium,
		ProfileDir: dir,
		NoSandbox:  *noSandbox,
		Logger:     newLogger("info"),
	})
	defer f.Close()
	page, err := f.Get(context.Background(), fset.Arg(0))
	if page.HTML != nil {
		fmt.Fprintf(os.Stderr, "status %d, final URL %s\n", page.Status, page.URL)
		os.Stdout.Write(page.HTML)
	}
	return err
}
