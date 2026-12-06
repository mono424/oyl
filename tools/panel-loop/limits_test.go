package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// fakeClock lets a wait pass in no time.
type fakeClock struct {
	now   time.Time
	slept []time.Duration
}

func (c *fakeClock) tracker(ceiling float64) *limitTracker {
	l := newLimitTracker(ceiling, nil)
	l.now = func() time.Time { return c.now }
	l.sleep = func(_ context.Context, d time.Duration) error {
		c.slept = append(c.slept, d)
		c.now = c.now.Add(d)
		return nil
	}
	return l
}

func TestUnderTheCeilingThereIsNoWait(t *testing.T) {
	c := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	l := c.tracker(90)
	l.observe(providerAnthropic, []limitWindow{{Name: "seven_day", UsedPct: 36, Resets: c.now.Add(24 * time.Hour)}})
	if err := l.wait(context.Background(), providerAnthropic); err != nil || len(c.slept) != 0 {
		t.Errorf("err=%v slept=%v", err, c.slept)
	}
}

func TestAtTheCeilingItWaitsUntilTheWindowResets(t *testing.T) {
	c := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	l := c.tracker(90)
	reset := c.now.Add(95 * time.Minute)
	l.observe(providerOpenAI, []limitWindow{{Name: "five_hour", UsedPct: 91, Resets: reset}})
	if err := l.wait(context.Background(), providerOpenAI); err != nil {
		t.Fatal(err)
	}
	if c.now.Before(reset) {
		t.Errorf("stopped waiting at %s, window resets at %s", c.now, reset)
	}
	for _, d := range c.slept {
		if d > limitRecheckEvery {
			t.Errorf("slept %s in one go: it must look again every %s", d, limitRecheckEvery)
		}
	}
}

func TestProvidersWaitIndependently(t *testing.T) {
	c := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	l := c.tracker(90)
	l.observe(providerOpenAI, []limitWindow{{Name: "seven_day", UsedPct: 99, Resets: c.now.Add(time.Hour)}})
	if until, _ := l.blockedUntil(providerAnthropic); !until.IsZero() {
		t.Errorf("anthropic blocked until %s", until)
	}
}

func TestALimitThatOutlastsTheDeadlineEndsTheWaitAtTheDeadline(t *testing.T) {
	c := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	l := c.tracker(90)
	l.deadline = c.now.Add(30 * time.Minute)
	l.observe(providerAnthropic, []limitWindow{{Name: "seven_day", UsedPct: 95, Resets: c.now.Add(72 * time.Hour)}})
	err := l.wait(context.Background(), providerAnthropic)
	if !errors.Is(err, errOutOfTime) {
		t.Fatalf("err = %v", err)
	}
	if c.now.After(l.deadline) || c.now.Before(l.deadline) {
		t.Errorf("gave up at %s, deadline %s", c.now, l.deadline)
	}
}

func TestARefusedCallWithoutAResetTimeStillWaitsAndLooksAgain(t *testing.T) {
	c := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	l := c.tracker(90)
	reads := 0
	l.read[providerAnthropic] = func(context.Context) error { reads++; return nil }
	l.markLimited(providerAnthropic, time.Time{})
	if err := l.wait(context.Background(), providerAnthropic); err != nil {
		t.Fatal(err)
	}
	if got := c.now.Sub(time.Unix(1_800_000_000, 0)); got < limitUnknownWait {
		t.Errorf("waited only %s", got)
	}
	if reads == 0 {
		t.Error("never looked at usage again")
	}
}

func TestParseClaudeStream(t *testing.T) {
	stream := `{"type":"system","subtype":"init"}
{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1793646000,"rateLimitType":"seven_day","unifiedWindows":{"seven_day":{"utilization":0.36,"resetsAt":1793646000,"status":"allowed"},"five_hour":{"utilization":0.92,"resetsAt":1793000000,"status":"allowed_warning"}}}}
{"type":"assistant","message":{"content":[]}}
{"type":"result","subtype":"success","is_error":false,"result":"The answer."}`
	text, windows, rejected, failed, _ := parseClaudeStream([]byte(stream))
	if text != "The answer." || failed || !rejected.IsZero() {
		t.Errorf("text=%q failed=%v rejected=%v", text, failed, rejected)
	}
	got := map[string]float64{}
	for _, w := range windows {
		got[w.Name] = w.UsedPct
	}
	if got["seven_day"] != 36 || got["five_hour"] != 92 {
		t.Errorf("windows: %v", got)
	}
}

func TestParseClaudeStreamSeesARefusal(t *testing.T) {
	stream := `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1793646000,"rateLimitType":"five_hour"}}
{"type":"result","is_error":true,"api_error_status":429,"result":"You've hit your limit"}`
	_, _, rejected, failed, status := parseClaudeStream([]byte(stream))
	if rejected != time.Unix(1793646000, 0) || !failed || status != 429 {
		t.Errorf("rejected=%v failed=%v status=%v", rejected, failed, status)
	}
}

func TestCodexWindowsAndPaidCredits(t *testing.T) {
	allowed, denied := true, false
	c := codexLimits{OrdinaryUsageAllowed: &allowed}
	c.RateLimits.Primary = &codexLimitWindow{UsedPercent: 8, WindowDurationMins: 10080, ResetsAt: 1793783659}
	windows, refused := codexWindows(c)
	if len(windows) != 1 || windows[0].Name != "seven_day" || windows[0].UsedPct != 8 || !refused.IsZero() {
		t.Errorf("windows=%v refused=%v", windows, refused)
	}
	// Past ordinary usage, codex would spend paid credits: that counts as a limit.
	c.OrdinaryUsageAllowed = &denied
	if _, refused := codexWindows(c); refused != time.Unix(1793783659, 0) {
		t.Errorf("refused = %v", refused)
	}
}

func TestAsLimitError(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for text, wait := range map[string]time.Duration{
		"You've hit your usage limit. Try again in 2h 30m.": 150 * time.Minute,
		"rate limit exceeded, retry in 45s":                 45 * time.Second,
		"Claude usage limit reached|1800003600":             time.Hour,
		"Error 429: too many requests":                      0,
	} {
		e := asLimitError(providerOpenAI, text, now)
		if e == nil {
			t.Errorf("%q: not recognized", text)
			continue
		}
		got := time.Duration(0)
		if !e.Until.IsZero() {
			got = e.Until.Sub(now)
		}
		if got != wait {
			t.Errorf("%q: wait %s, want %s", text, got, wait)
		}
	}
	for _, text := range []string{"pdflatex: Undefined control sequence", "the network is down", "overloaded"} {
		if e := asLimitError(providerOpenAI, text, now); e != nil {
			t.Errorf("%q wrongly read as a limit", text)
		}
	}
}

func TestSummary(t *testing.T) {
	c := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	l := c.tracker(90)
	l.observe(providerOpenAI, []limitWindow{{Name: "seven_day", UsedPct: 8, Resets: c.now.Add(time.Hour)}})
	l.observe(providerAnthropic, []limitWindow{{Name: "seven_day", UsedPct: 36, Resets: c.now.Add(time.Hour)}})
	if s := l.summary(); !strings.Contains(s, "anthropic seven_day 36%") || !strings.Contains(s, "openai seven_day 8%") {
		t.Errorf("summary: %s", s)
	}
	var none *limitTracker
	if none.summary() != "" || none.wait(context.Background(), providerOpenAI) != nil {
		t.Error("a nil tracker must do nothing")
	}
}

func TestPaidProbeIsNotCalledMidWaitBeforeReset(t *testing.T) {
	c := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	l := c.tracker(90)
	reads := 0
	l.read[providerAnthropic] = func(context.Context) error { reads++; return nil }
	// Known reset 1 hour away: should NOT burn Haiku probes every 10 minutes before reset.
	l.observe(providerAnthropic, []limitWindow{{Name: "five_hour", UsedPct: 95, Resets: c.now.Add(time.Hour)}})
	if err := l.wait(context.Background(), providerAnthropic); err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Errorf("expected exactly 1 probe at reset time, got %d", reads)
	}
}
