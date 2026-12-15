// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package config loads the daemon configuration from a JSON file and
// command-line flags; flags win.
package config

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"santantone/internal/model"
	"santantone/internal/sources"
)

// Duration is a time.Duration written as "6h", "45s" in JSON.
type Duration time.Duration

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration must be a string like \"6h\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Config is the daemon configuration.
type Config struct {
	Listen             string             `json:"listen,omitempty"`
	Interval           Duration           `json:"interval,omitempty"`
	MinRequestInterval Duration           `json:"min_request_interval,omitempty"`
	MaxPagesPerRun     int                `json:"max_pages_per_run,omitempty"`
	MaxChecksPerRun    *int               `json:"max_checks_per_run,omitempty"`
	StateDir           string             `json:"state_dir,omitempty"`
	Chromium           string             `json:"chromium,omitempty"`
	ChromiumNoSandbox  bool               `json:"chromium_no_sandbox,omitempty"`
	Sources            []string           `json:"sources,omitempty"`
	Searches           []model.SearchSpec `json:"searches,omitempty"`
	LogLevel           string             `json:"log_level,omitempty"`
}

// Default returns the default configuration.  The traffic defaults are
// deliberately slow.
func Default() Config {
	return Config{
		Listen:             "127.0.0.1:8080",
		Interval:           Duration(6 * time.Hour),
		MinRequestInterval: Duration(45 * time.Second),
		MaxPagesPerRun:     10,
		MaxChecksPerRun:    model.Ptr(5),
		StateDir:           defaultStateDir(),
		Sources:            sources.Names(),
		Searches:           []model.SearchSpec{{Province: "BO"}},
		LogLevel:           "info",
	}
}

// defaultStateDir is $XDG_STATE_HOME/santantone, ~/.local/state/santantone,
// or, where XDG makes no sense (Windows), the user cache directory.
func defaultStateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "santantone")
	}
	if os.PathSeparator == '/' {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, ".local", "state", "santantone")
		}
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "santantone")
	}
	return "santantone-state"
}

// Load parses args (without the program name).  It returns flag.ErrHelp
// after printing usage for -h.
func Load(args []string, stderr io.Writer) (Config, error) {
	def := Default()
	fs := flag.NewFlagSet("santantone", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configFile := fs.String("config", "", "JSON configuration `file`; flags override it")
	listen := fs.String("listen", def.Listen, "HTTP listen `address`")
	interval := fs.Duration("interval", time.Duration(def.Interval), "time between fetch runs")
	minReq := fs.Duration("min-request-interval", time.Duration(def.MinRequestInterval), "minimum gap between two page loads (plus 0-50% jitter)")
	maxPages := fs.Int("max-pages-per-run", def.MaxPagesPerRun, "maximum pages per source and search in one run")
	maxChecks := fs.Int("max-checks-per-run", *def.MaxChecksPerRun, "adverts per source opened in one run to find closed ones (0 disables)")
	stateDir := fs.String("state-dir", def.StateDir, "`directory` for the database and the browser profile")
	chromium := fs.String("chromium", "", "Chromium/Chrome `executable` (default: $SANTANTONE_CHROMIUM, then a search of usual locations)")
	noSandbox := fs.Bool("chromium-no-sandbox", false, "disable the Chromium sandbox (needed in some containers)")
	srcs := fs.String("sources", strings.Join(def.Sources, ","), "comma-separated `list` of sources ("+strings.Join(sources.Names(), ", ")+")")
	logLevel := fs.String("log-level", def.LogLevel, "debug, info, warn or error")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: santantone [flags]
       santantone capture URL > page.html

santantone fetches rental adverts and shows them on a map at the listen
address.  Searches are set in the configuration file, for example:

  {"searches": [{"province": "BO", "price_max": 1500, "surface_min": 40}]}

Flags:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	cfg := def
	if *configFile != "" {
		b, err := os.ReadFile(*configFile)
		if err != nil {
			return Config{}, err
		}
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return Config{}, fmt.Errorf("%s: %w", *configFile, err)
		}
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "listen":
			cfg.Listen = *listen
		case "interval":
			cfg.Interval = Duration(*interval)
		case "min-request-interval":
			cfg.MinRequestInterval = Duration(*minReq)
		case "max-pages-per-run":
			cfg.MaxPagesPerRun = *maxPages
		case "max-checks-per-run":
			cfg.MaxChecksPerRun = maxChecks
		case "state-dir":
			cfg.StateDir = *stateDir
		case "chromium":
			cfg.Chromium = *chromium
		case "chromium-no-sandbox":
			cfg.ChromiumNoSandbox = *noSandbox
		case "sources":
			cfg.Sources = splitList(*srcs)
		case "log-level":
			cfg.LogLevel = *logLevel
		}
	})
	return cfg, cfg.Validate()
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Validate checks cfg for mistakes.
func (c Config) Validate() error {
	var errs []error
	if c.Interval < Duration(time.Minute) {
		errs = append(errs, errors.New("interval must be at least 1m"))
	}
	if c.MinRequestInterval < 0 {
		errs = append(errs, errors.New("min-request-interval must not be negative"))
	}
	if c.MaxPagesPerRun < 1 {
		errs = append(errs, errors.New("max-pages-per-run must be at least 1"))
	}
	if c.MaxChecksPerRun == nil || *c.MaxChecksPerRun < 0 {
		errs = append(errs, errors.New("max-checks-per-run must not be negative"))
	}
	if c.StateDir == "" {
		errs = append(errs, errors.New("state-dir must be set"))
	}
	if _, err := sources.Lookup(c.Sources); err != nil {
		errs = append(errs, err)
	}
	if len(c.Searches) == 0 {
		errs = append(errs, errors.New("at least one search is needed"))
	}
	seen := map[string]bool{}
	for _, s := range c.Searches {
		switch {
		case s.Province != "BO" && s.Province != "MO":
			errs = append(errs, fmt.Errorf("search: province %q: want BO or MO", s.Province))
		case seen[s.Province]:
			// Disappeared adverts are detected per province.
			errs = append(errs, fmt.Errorf("search: province %s appears twice", s.Province))
		}
		seen[s.Province] = true
		for _, r := range [][3]any{
			{"price", s.PriceMin, s.PriceMax},
			{"surface", s.SurfaceMin, s.SurfaceMax},
			{"rooms", s.RoomsMin, s.RoomsMax},
		} {
			lo, hi := r[1].(*int), r[2].(*int)
			if (lo != nil && *lo < 0) || (hi != nil && *hi < 0) || (lo != nil && hi != nil && *lo > *hi) {
				errs = append(errs, fmt.Errorf("search %s: bad %s range", s.Province, r[0]))
			}
		}
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("log-level %q: want debug, info, warn or error", c.LogLevel))
	}
	return errors.Join(errs...)
}
