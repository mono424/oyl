package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The limit guard keeps a long run inside the account limits. It reads real usage:
// `codex app-server` answers for OpenAI without spending tokens, and every claude
// call reports its usage windows for Anthropic. Before each model call it waits
// while a provider is over the ceiling, until the window resets. The ceiling sits
// below 100% so that the student keeps room for their own work, and so that a run
// never spills into paid credits.

type provider string

const (
	providerAnthropic provider = "anthropic"
	providerOpenAI    provider = "openai"
	providerGoogle    provider = "google"
)

const (
	limitPollEvery    = 5 * time.Minute  // how old a usage reading may be before a call
	limitRecheckEvery = 10 * time.Minute // how often a wait looks again
	limitUnknownWait  = 15 * time.Minute // when a limit error gives no reset time
)

// errOutOfTime means a limit will not reset before the run's deadline.
var errOutOfTime = errors.New("the usage limit does not reset before the deadline")

// limitWindow is one usage window of a provider.
type limitWindow struct {
	Name    string
	UsedPct float64
	Resets  time.Time
}

// limitError is a model call refused because of a usage limit.
type limitError struct {
	Provider provider
	Until    time.Time // zero when the reply gave no reset time
	Message  string
}

func (e *limitError) Error() string { return fmt.Sprintf("%s usage limit: %s", e.Provider, e.Message) }

// limitTracker is safe to share between the panel's parallel calls.
type limitTracker struct {
	ceiling  float64
	deadline time.Time // no waiting past this; zero means no deadline
	logf     func(string, ...any)
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error
	// How to look at usage. A nil reader means this provider is only observed.
	read map[provider]func(context.Context) error
	// freeRead marks providers whose usage reader costs no tokens (e.g. codex app-server),
	// so it is safe to re-check mid-wait before the known reset time.
	freeRead map[provider]bool
	// onWait is notified when a wait starts (non-zero until) and ends (zero until).
	onWait func(p provider, until time.Time, why string)

	mu      sync.Mutex
	windows map[provider]map[string]limitWindow
	blocked map[provider]time.Time
	checked map[provider]time.Time
	noted   map[provider]string
}

func newLimitTracker(ceiling float64, logf func(string, ...any)) *limitTracker {
	return &limitTracker{
		ceiling: ceiling,
		logf:    logf,
		now:     time.Now,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-time.After(d):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		read:     map[provider]func(context.Context) error{},
		freeRead: map[provider]bool{},
		windows:  map[provider]map[string]limitWindow{},
		blocked:  map[provider]time.Time{},
		checked:  map[provider]time.Time{},
		noted:    map[provider]string{},
	}
}

// observe records usage a provider just reported.
func (l *limitTracker) observe(p provider, windows []limitWindow) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.windows[p] == nil {
		l.windows[p] = map[string]limitWindow{}
	}
	for _, w := range windows {
		l.windows[p][w.Name] = w
	}
	l.checked[p] = l.now()
}

// markLimited records that a provider refused a call.
func (l *limitTracker) markLimited(p provider, until time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if until.IsZero() || !until.After(l.now()) {
		until = l.now().Add(limitUnknownWait)
	}
	if until.After(l.blocked[p]) {
		l.blocked[p] = until
	}
}

// blockedUntil says until when a provider should not be called, and why. The
// zero time means go ahead.
func (l *limitTracker) blockedUntil(p provider) (time.Time, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var until time.Time
	why := ""
	if b := l.blocked[p]; b.After(now) {
		until, why = b, "it refused a call"
	}
	for name, w := range l.windows[p] {
		if !w.Resets.IsZero() && !w.Resets.After(now) {
			delete(l.windows[p], name) // the window has reset; the next reading says more
			continue
		}
		if w.UsedPct >= l.ceiling && w.Resets.After(until) {
			until, why = w.Resets, fmt.Sprintf("%s is at %.0f%%, ceiling %.0f%%", name, w.UsedPct, l.ceiling)
		}
	}
	return until, why
}

// wait returns when a provider may be called. It reads fresh usage when the last
// reading is old, sleeps through a limit, and gives up with errOutOfTime when the
// limit outlasts the deadline.
func (l *limitTracker) wait(ctx context.Context, p provider) error {
	if l == nil || p == "" {
		return nil
	}
	waited := false
	defer func() {
		if waited && l.onWait != nil {
			l.onWait(p, time.Time{}, "")
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Only poll on staleness if we are not already waiting on a known future reset
		// for a paid-probe provider (e.g. Anthropic Haiku).
		until, why := l.blockedUntil(p)
		if until.IsZero() || l.freeRead[p] {
			l.refresh(ctx, p, false)
			until, why = l.blockedUntil(p)
		}
		if until.IsZero() {
			l.mu.Lock()
			delete(l.noted, p)
			l.mu.Unlock()
			return nil
		}
		now := l.now()
		if !l.deadline.IsZero() && !now.Before(l.deadline) {
			return fmt.Errorf("%w: %s, %s", errOutOfTime, p, why)
		}
		pause := until.Sub(now)
		if pause > limitRecheckEvery {
			pause = limitRecheckEvery
		}
		if !l.deadline.IsZero() && now.Add(pause).After(l.deadline) {
			pause = l.deadline.Sub(now)
		}
		waited = true
		if l.onWait != nil {
			l.onWait(p, until, why)
		}
		l.note(p, fmt.Sprintf("limit: waiting for %s until %s (%s): %s", p, until.Format("Mon 15:04"), until.Sub(now).Round(time.Minute), why))
		if err := l.sleep(ctx, pause); err != nil {
			return err
		}
		// Only re-probe mid-wait if the reader is free or the known reset time has arrived.
		if l.freeRead[p] || !l.now().Before(until) {
			l.refresh(ctx, p, true)
		}
	}
}

// note logs a wait once, not on every recheck or from every parallel call.
func (l *limitTracker) note(p provider, msg string) {
	l.mu.Lock()
	seen := l.noted[p] == msg
	l.noted[p] = msg
	l.mu.Unlock()
	if !seen && l.logf != nil {
		l.logf("%s", msg)
	}
}

// refresh reads usage if the reading is old, or always when forced.
func (l *limitTracker) refresh(ctx context.Context, p provider, force bool) {
	read := l.read[p]
	if read == nil {
		return
	}
	l.mu.Lock()
	stale := force || l.now().Sub(l.checked[p]) >= limitPollEvery
	if stale {
		l.checked[p] = l.now() // parallel calls need only one reading
	}
	l.mu.Unlock()
	if !stale {
		return
	}
	if err := read(ctx); err != nil {
		var le *limitError
		if errors.As(err, &le) {
			l.markLimited(p, le.Until)
		} else if l.logf != nil {
			l.logf("    limit: could not read %s usage: %s", p, firstLine(err.Error()))
		}
	}
}

// summary is a one-line view of current usage, for logs and reports.
func (l *limitTracker) summary() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var parts []string
	for _, p := range []provider{providerAnthropic, providerOpenAI, providerGoogle} {
		names := make([]string, 0, len(l.windows[p]))
		for name := range l.windows[p] {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			w := l.windows[p][name]
			parts = append(parts, fmt.Sprintf("%s %s %.0f%%", p, name, w.UsedPct))
		}
	}
	return strings.Join(parts, ", ")
}

// ---------- Anthropic: what claude reports in stream-json ----------

type claudeLimitInfo struct {
	Status         string  `json:"status"`
	ResetsAt       float64 `json:"resetsAt"`
	RateLimitType  string  `json:"rateLimitType"`
	UnifiedWindows map[string]struct {
		Utilization float64 `json:"utilization"`
		ResetsAt    float64 `json:"resetsAt"`
		Status      string  `json:"status"`
	} `json:"unifiedWindows"`
}

// claudeWindows turns a rate_limit_event into usage windows, and says until when
// the account refuses calls if it does.
func claudeWindows(info claudeLimitInfo) ([]limitWindow, time.Time) {
	var windows []limitWindow
	var rejected time.Time
	for name, w := range info.UnifiedWindows {
		windows = append(windows, limitWindow{Name: name, UsedPct: w.Utilization * 100, Resets: unixTime(w.ResetsAt)})
		if w.Status == "rejected" && unixTime(w.ResetsAt).After(rejected) {
			rejected = unixTime(w.ResetsAt)
		}
	}
	if info.Status == "rejected" && unixTime(info.ResetsAt).After(rejected) {
		rejected = unixTime(info.ResetsAt)
	}
	return windows, rejected
}

func unixTime(seconds float64) time.Time {
	if seconds <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(seconds), 0)
}

var (
	limitTextRe = regexp.MustCompile(`(?i)usage limit|rate.?limit|hit your limit|limit reached|too many requests|\b429\b|quota exceeded|out of (credits|usage)`)
	resetUnixRe = regexp.MustCompile(`\b(1[6-9]\d{8})\b`)
	resetInRe   = regexp.MustCompile(`(?i)(?:try again|retry|resets?) in\s+(?:(\d+)\s*d\w*\s*)?(?:(\d+)\s*h\w*\s*)?(?:(\d+)\s*m\w*\s*)?(?:(\d+)\s*s\w*)?`)
)

// asLimitError recognizes a usage limit in a failed call's text.
func asLimitError(p provider, text string, now time.Time) *limitError {
	if !limitTextRe.MatchString(text) {
		return nil
	}
	e := &limitError{Provider: p, Message: tail(firstLine(strings.TrimSpace(text)), 160)}
	if m := resetUnixRe.FindString(text); m != "" {
		if n, err := strconv.ParseInt(m, 10, 64); err == nil {
			e.Until = time.Unix(n, 0)
		}
	} else if m := resetInRe.FindStringSubmatch(text); m != nil {
		part := func(i int) time.Duration {
			n, _ := strconv.Atoi(m[i])
			return time.Duration(n)
		}
		d := part(1)*24*time.Hour + part(2)*time.Hour + part(3)*time.Minute + part(4)*time.Second
		if d > 0 {
			e.Until = now.Add(d)
		}
	}
	return e
}

// parseClaudeStream reads a stream-json reply: the final text, what it says about
// usage, and whether the call failed.
func parseClaudeStream(stream []byte) (text string, windows []limitWindow, rejected time.Time, failed bool, status float64) {
	scanner := bufio.NewScanner(strings.NewReader(string(stream)))
	scanner.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for scanner.Scan() {
		var e struct {
			Type      string          `json:"type"`
			Info      claudeLimitInfo `json:"rate_limit_info"`
			Result    string          `json:"result"`
			IsError   bool            `json:"is_error"`
			APIStatus float64         `json:"api_error_status"`
		}
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			continue
		}
		switch e.Type {
		case "rate_limit_event":
			w, r := claudeWindows(e.Info)
			windows = append(windows, w...)
			if r.After(rejected) {
				rejected = r
			}
		case "result":
			text, failed, status = e.Result, e.IsError, e.APIStatus
		}
	}
	return text, windows, rejected, failed, status
}

// ---------- OpenAI: codex app-server ----------

type codexLimitWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins int     `json:"windowDurationMins"`
	ResetsAt           float64 `json:"resetsAt"`
}

type codexLimits struct {
	OrdinaryUsageAllowed *bool `json:"ordinaryUsageAllowed"`
	RateLimits           struct {
		Primary             *codexLimitWindow `json:"primary"`
		Secondary           *codexLimitWindow `json:"secondary"`
		SpendControlReached bool              `json:"spendControlReached"`
	} `json:"rateLimits"`
}

func windowName(minutes int) string {
	switch minutes {
	case 300:
		return "five_hour"
	case 10080:
		return "seven_day"
	}
	return fmt.Sprintf("%d_minute", minutes)
}

// codexWindows turns the app server's answer into usage windows.
func codexWindows(c codexLimits) ([]limitWindow, time.Time) {
	var windows []limitWindow
	var latest time.Time
	for _, w := range []*codexLimitWindow{c.RateLimits.Primary, c.RateLimits.Secondary} {
		if w == nil {
			continue
		}
		reset := unixTime(w.ResetsAt)
		windows = append(windows, limitWindow{Name: windowName(w.WindowDurationMins), UsedPct: w.UsedPercent, Resets: reset})
		if reset.After(latest) {
			latest = reset
		}
	}
	// Past this point codex would spend paid credits: treat it as a limit.
	if c.OrdinaryUsageAllowed != nil && !*c.OrdinaryUsageAllowed {
		return windows, latest
	}
	return windows, time.Time{}
}

// readCodexLimits asks `codex app-server` for usage over JSON-RPC on stdio. This
// spends no tokens.
func readCodexLimits(ctx context.Context, bin string) (codexLimits, error) {
	var out codexLimits
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "app-server")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return out, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return out, err
	}
	if err := cmd.Start(); err != nil {
		return out, err
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	for _, m := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"proposal-loop","title":"proposal-loop","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"account/rateLimits/read"}`,
	} {
		if _, err := io.WriteString(stdin, m+"\n"); err != nil {
			return out, err
		}
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		var reply struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(scanner.Bytes(), &reply) != nil || reply.ID != 2 {
			continue
		}
		if reply.Error != nil {
			return out, errors.New(reply.Error.Message)
		}
		return out, json.Unmarshal(reply.Result, &out)
	}
	return out, errors.New("codex app-server gave no answer")
}
