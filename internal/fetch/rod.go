// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package fetch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"santantone/internal/model"
)

// RodConfig configures a RodFetcher.
type RodConfig struct {
	// Chromium is the browser executable; empty means $SANTANTONE_CHROMIUM,
	// then launcher.LookPath().
	Chromium string
	// ProfileDir persists cookies (DataDome's included) between runs.
	ProfileDir string
	// NoSandbox disables the Chromium sandbox; it is also disabled when
	// running as root.
	NoSandbox bool
	// MinInterval is the minimum gap between two requests.
	MinInterval time.Duration
	// Settle is how long to wait after the load event before reading the
	// page.
	Settle time.Duration
	// PageTimeout bounds one page load.
	PageTimeout time.Duration
	Logger      *slog.Logger
}

// RodFetcher drives a stealth headless Chromium over CDP.  The browser is
// started lazily and killed by Close; the profile directory persists.
type RodFetcher struct {
	cfg     RodConfig
	limiter *Limiter

	mu       sync.Mutex
	launcher *launcher.Launcher
	browser  *rod.Browser
	ua       string
}

// NewRod returns a RodFetcher.  It does not start the browser.
func NewRod(cfg RodConfig) *RodFetcher {
	if cfg.Settle == 0 {
		cfg.Settle = 5 * time.Second
	}
	if cfg.PageTimeout == 0 {
		cfg.PageTimeout = 90 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &RodFetcher{cfg: cfg, limiter: &Limiter{Min: cfg.MinInterval}}
}

// FindChromium resolves the browser executable: explicit path, then
// $SANTANTONE_CHROMIUM, then the usual install locations.
func FindChromium(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if env := os.Getenv("SANTANTONE_CHROMIUM"); env != "" {
		return env, nil
	}
	if p, ok := launcher.LookPath(); ok {
		return p, nil
	}
	return "", errors.New("no Chromium found: use --chromium or SANTANTONE_CHROMIUM")
}

var versionRe = regexp.MustCompile(`(\d+)\.\d+\.\d+\.\d+`)

// chromeMajor returns the major version of the browser at bin, from
// "--version".  An empty result means the browser did not say.
func chromeMajor(ctx context.Context, bin string) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return ""
	}
	if m := versionRe.FindSubmatch(out); m != nil {
		return string(m[1])
	}
	return ""
}

// UserAgent returns the user agent of a regular Chrome with the given
// major version on this OS.  It must agree with the client hints that the
// real browser sends, or DataDome notices.
func UserAgent(major string) string {
	platform := "X11; Linux x86_64"
	switch runtime.GOOS {
	case "windows":
		platform = "Windows NT 10.0; Win64; x64"
	case "darwin":
		platform = "Macintosh; Intel Mac OS X 10_15_7"
	}
	return fmt.Sprintf("Mozilla/5.0 (%s) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s.0.0.0 Safari/537.36", platform, major)
}

func (f *RodFetcher) newLauncher(bin, ua string) *launcher.Launcher {
	l := launcher.New().Bin(bin).
		Leakless(false).
		Set("headless", "new").
		Set("lang", "it-IT").
		Set("disable-blink-features", "AutomationControlled").
		Delete("enable-automation").
		UserDataDir(f.cfg.ProfileDir)
	if ua != "" {
		l = l.Set("user-agent", ua)
	}
	if f.cfg.NoSandbox || isRoot() {
		l = l.NoSandbox(true)
	}
	return l
}

func isRoot() bool { return runtime.GOOS != "windows" && os.Geteuid() == 0 }

// start launches the browser.  Must hold f.mu.
func (f *RodFetcher) start(ctx context.Context) error {
	if f.browser != nil {
		return nil
	}
	bin, err := FindChromium(f.cfg.Chromium)
	if err != nil {
		return err
	}
	if f.cfg.ProfileDir != "" {
		if err := os.MkdirAll(f.cfg.ProfileDir, 0o700); err != nil {
			return err
		}
	}
	if f.ua == "" {
		major := chromeMajor(ctx, bin)
		if major == "" {
			// Some builds (Chrome on Windows) print no version: ask
			// the browser itself over CDP.
			major, err = f.probeMajor(bin)
			if err != nil {
				return fmt.Errorf("browser version: %w", err)
			}
		}
		f.ua = UserAgent(major)
		f.cfg.Logger.Info("browser", "path", bin, "user_agent", f.ua)
	}

	l := f.newLauncher(bin, f.ua).Context(ctx)
	u, err := l.Launch()
	if err != nil {
		return fmt.Errorf("launch %s: %w", bin, err)
	}
	b := rod.New().ControlURL(u)
	if err := b.Connect(); err != nil {
		l.Kill()
		return fmt.Errorf("connect to browser: %w", err)
	}
	// ESSENTIAL: rod's default device emulation sends a macOS Chrome 114
	// user agent, which contradicts the client hints; DataDome blocks it.
	f.browser = b.NoDefaultDevice()
	f.launcher = l
	return nil
}

func (f *RodFetcher) probeMajor(bin string) (string, error) {
	l := f.newLauncher(bin, "")
	u, err := l.Launch()
	if err != nil {
		return "", err
	}
	defer l.Kill()
	b := rod.New().ControlURL(u)
	if err := b.Connect(); err != nil {
		return "", err
	}
	defer b.Close()
	v, err := b.Version()
	if err != nil {
		return "", err
	}
	if m := versionRe.FindStringSubmatch(v.Product); m != nil {
		return m[1], nil
	}
	return "", fmt.Errorf("unexpected product %q", v.Product)
}

// Get loads url, waits for it to settle and returns the page.  Requests are
// spaced by the configured minimum interval.
func (f *RodFetcher) Get(ctx context.Context, url string) (model.Page, error) {
	var page model.Page
	err := f.limiter.Do(ctx, func() error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if err := f.start(context.WithoutCancel(ctx)); err != nil {
			return err
		}
		f.cfg.Logger.Debug("fetch", "url", url)
		var err error
		page, err = f.load(ctx, url)
		if err != nil {
			return err
		}
		return checkBlocked(url, page.HTML)
	})
	return page, err
}

// pageInfo reads the final URL and the HTTP status of the main document
// (Navigation Timing's responseStatus, Chrome 109 or later).
const pageInfo = `() => {
  const nav = performance.getEntriesByType('navigation')[0];
  return {url: location.href, status: (nav && nav.responseStatus) || 0};
}`

func (f *RodFetcher) load(ctx context.Context, url string) (model.Page, error) {
	b := f.browser.Context(ctx).Timeout(f.cfg.PageTimeout)
	p, err := b.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return model.Page{}, fmt.Errorf("new page: %w", err)
	}
	defer p.Close()
	if err := p.Navigate(url); err != nil {
		return model.Page{}, fmt.Errorf("navigate %s: %w", url, err)
	}
	if err := p.WaitLoad(); err != nil {
		return model.Page{}, fmt.Errorf("load %s: %w", url, err)
	}
	if err := sleep(ctx, f.cfg.Settle); err != nil {
		return model.Page{}, err
	}
	h, err := p.HTML()
	if err != nil {
		return model.Page{}, fmt.Errorf("read %s: %w", url, err)
	}
	page := model.Page{URL: url, HTML: []byte(h)}
	if info, err := p.Eval(pageInfo); err == nil {
		if u := info.Value.Get("url").Str(); u != "" {
			page.URL = u
		}
		page.Status = info.Value.Get("status").Int()
	} else {
		f.cfg.Logger.Warn("page info", "url", url, "err", err)
	}
	return page, nil
}

// Close kills the browser to free its memory.  The profile stays.
func (f *RodFetcher) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.browser == nil {
		return nil
	}
	err := f.browser.Close()
	f.launcher.Kill()
	f.browser, f.launcher = nil, nil
	if err != nil && !strings.Contains(err.Error(), "closed") {
		return err
	}
	return nil
}
