package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Agent is one panel member backed by a native CLI.
type Agent interface {
	Name() string  // short key: astra, opus, fable
	Label() string // display name with model id
	Provider() provider
	Ask(ctx context.Context, prompt string, web bool) (string, error)
	// AskFiles is Ask with files to look at. Images always work; PDFs only with claude.
	AskFiles(ctx context.Context, prompt string, files []string) (string, error)
}

func systemPrompt(name string) string {
	return fmt.Sprintf("You are %s, a member of a three-person expert panel (Astra, Opus, Fable) "+
		"that helps a UC Berkeley BioE 163/263 student develop a midterm research proposal "+
		"in molecular and cellular biophotonics. Be rigorous, specific and honest; never invent "+
		"data or references. Follow the output format requested in each message exactly.", name)
}

// formatSystemPrompt is the format's system prompt for this panelist, or the BioE one.
func formatSystemPrompt(system, name string) string {
	if system != "" {
		return fmt.Sprintf(system, name)
	}
	return systemPrompt(name)
}

// ClaudeAgent calls the native `claude` CLI in print mode.
type ClaudeAgent struct {
	key, display, bin, model, effort string
	system                           string // the format's system prompt; empty for BioE
	limits                           *limitTracker
}

func (a *ClaudeAgent) Provider() provider { return providerAnthropic }
func (a *ClaudeAgent) Name() string       { return a.key }
func (a *ClaudeAgent) Label() string      { return fmt.Sprintf("%s (%s)", a.display, a.model) }

func (a *ClaudeAgent) Ask(ctx context.Context, prompt string, web bool) (string, error) {
	return a.run(ctx, prompt, web, nil)
}

func (a *ClaudeAgent) AskFiles(ctx context.Context, prompt string, files []string) (string, error) {
	return a.run(ctx, prompt, false, files)
}

func (a *ClaudeAgent) run(ctx context.Context, prompt string, web bool, files []string) (string, error) {
	args := []string{
		"-p", "--model", a.model,
		// Stream JSON carries the account's usage windows along with the reply.
		"--output-format", "stream-json", "--verbose",
		"--no-session-persistence",
		// Skip user settings and plugins so personal hooks/styles never leak into the paper.
		"--setting-sources", "project",
		"--strict-mcp-config",
		"--disable-slash-commands",
		"--system-prompt", formatSystemPrompt(a.system, a.display),
	}
	if a.effort != "" {
		args = append(args, "--effort", a.effort)
	}
	switch {
	case len(files) > 0:
		args = append(args, "--tools", "Read", "--allowedTools", "Read")
	case web:
		args = append(args, "--tools", "WebSearch,WebFetch", "--allowedTools", "WebSearch", "WebFetch")
	default:
		args = append(args, "--tools", "")
	}
	dir, err := mkdirTemp("proposal-claude-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	// Copies in its working directory, the only place Read may look.
	var listed []string
	for i, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		local := filepath.Join(dir, fmt.Sprintf("file-%d%s", i+1, filepath.Ext(f)))
		if err := os.WriteFile(local, b, 0o644); err != nil {
			return "", err
		}
		listed = append(listed, local)
	}
	if len(listed) > 0 {
		prompt += "\n\nATTACHED FILES, in order. Open each one with your Read tool and look at it before you answer:\n" + strings.Join(listed, "\n") + "\n"
	}

	cmd := exec.CommandContext(ctx, a.bin, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	text, windows, rejected, failed, status := parseClaudeStream(stdout.Bytes())
	a.limits.observe(providerAnthropic, windows)
	if leaked := userPlugins(stdout.Bytes()); len(leaked) > 0 {
		return "", fmt.Errorf("claude loaded the user's plugins %s despite --setting-sources project, so their hooks or styles could shape the reply; it is not used", strings.Join(leaked, ", "))
	}
	out := strings.TrimSpace(text)
	if runErr != nil || failed || out == "" {
		detail := strings.TrimSpace(text + " " + stderr.String())
		if detail == "" {
			detail = tail(stdout.String(), 800)
		}
		if le := asLimitError(providerAnthropic, detail, time.Now()); le != nil || status == 429 || !rejected.IsZero() {
			if le == nil {
				le = &limitError{Provider: providerAnthropic, Message: tail(detail, 160)}
			}
			if !rejected.IsZero() {
				le.Until = rejected
			}
			return "", le
		}
		return "", fmt.Errorf("claude %s: %v: %s", a.model, runErr, tail(detail, 800))
	}
	return out, nil
}

// userPlugins names the plugins a claude call loaded that are not built in. The flags keep
// them out; this makes sure, as a style plugin would otherwise rewrite the panel's text.
func userPlugins(stream []byte) []string {
	var names []string
	for _, line := range bytes.Split(stream, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"init"`)) {
			continue
		}
		var e struct {
			Type, Subtype string
			Plugins       []struct{ Name, Path string }
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "system" || e.Subtype != "init" {
			continue
		}
		for _, p := range e.Plugins {
			if p.Path != "builtin" {
				names = append(names, p.Name)
			}
		}
	}
	return names
}

// CodexAgent calls the native `codex exec` CLI (used for Astra / gpt-6-astra).
type CodexAgent struct {
	key, display, bin, model, effort string
	system                           string // the format's system prompt; empty for BioE
	limits                           *limitTracker
}

func (a *CodexAgent) Provider() provider { return providerOpenAI }
func (a *CodexAgent) Name() string       { return a.key }
func (a *CodexAgent) Label() string      { return fmt.Sprintf("%s (%s)", a.display, a.model) }

func (a *CodexAgent) Ask(ctx context.Context, prompt string, web bool) (string, error) {
	return a.run(ctx, prompt, web, nil)
}

func (a *CodexAgent) AskFiles(ctx context.Context, prompt string, files []string) (string, error) {
	return a.run(ctx, prompt, false, files)
}

func (a *CodexAgent) run(ctx context.Context, prompt string, web bool, files []string) (string, error) {
	dir, err := mkdirTemp("proposal-codex-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	outFile := filepath.Join(dir, "last-message.txt")

	args := []string{
		"exec", "-m", a.model,
		// Skip user config (MCP servers, notify hooks); auth still comes from CODEX_HOME.
		"--ignore-user-config", "--ignore-rules",
		"--skip-git-repo-check", "--ephemeral",
		"-s", "read-only", "-C", dir,
		"--color", "never",
		"-o", outFile,
	}
	if a.effort != "" {
		args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", a.effort))
	}
	// Codex searches by default, which can eat a whole call's time budget.
	if web {
		args = append(args, "-c", `web_search="live"`)
	} else {
		args = append(args, "-c", `web_search="disabled"`)
	}
	for _, f := range files {
		args = append(args, "--image="+f)
	}
	args = append(args, "-")

	cmd := exec.CommandContext(ctx, a.bin, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(formatSystemPrompt(a.system, a.display) + "\n\n" + prompt)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Run(); err != nil {
		if le := asLimitError(providerOpenAI, tail(logs.String(), 1200), time.Now()); le != nil {
			return "", le
		}
		return "", fmt.Errorf("codex %s: %w: %s", a.model, err, tail(logs.String(), 800))
	}
	b, err := os.ReadFile(outFile)
	if err != nil || strings.TrimSpace(string(b)) == "" {
		return "", fmt.Errorf("codex %s: no final message: %s", a.model, tail(logs.String(), 800))
	}
	return strings.TrimSpace(string(b)), nil
}

// AntigravityAgent calls the native `agy` / `antigravity` CLI in headless stream-json mode
// (used for Neon / gemini-4-neon).
type AntigravityAgent struct {
	key, display, bin, model, effort string
	system                           string
	limits                           *limitTracker
}

func (a *AntigravityAgent) Provider() provider { return providerGoogle }
func (a *AntigravityAgent) Name() string       { return a.key }
func (a *AntigravityAgent) Label() string      { return fmt.Sprintf("%s (%s)", a.display, a.model) }

func (a *AntigravityAgent) Ask(ctx context.Context, prompt string, web bool) (string, error) {
	return a.run(ctx, prompt, web, nil)
}

func (a *AntigravityAgent) AskFiles(ctx context.Context, prompt string, files []string) (string, error) {
	return a.run(ctx, prompt, false, files)
}

func (a *AntigravityAgent) run(ctx context.Context, prompt string, _ bool, files []string) (string, error) {
	dir, err := mkdirTemp("proposal-agy-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	var listed []string
	for i, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		local := filepath.Join(dir, fmt.Sprintf("file-%d%s", i+1, filepath.Ext(f)))
		if err := os.WriteFile(local, b, 0o644); err != nil {
			return "", err
		}
		listed = append(listed, local)
	}
	if len(listed) > 0 {
		prompt += "\n\nATTACHED FILES, in order. Open each one and look at it before you answer:\n" + strings.Join(listed, "\n") + "\n"
	}

	args := []string{
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--disable-slash-commands",
	}
	if a.model != "" {
		args = append(args, "--model", a.model)
	}
	if a.effort != "" && !strings.Contains(strings.ToLower(a.model), "orchestrator") {
		args = append(args, "--effort", a.effort)
	}

	fullPrompt := formatSystemPrompt(a.system, a.display) + "\n\n" + prompt
	msg, err := json.Marshal(map[string]any{
		"event":   "user",
		"message": map[string]any{"content": fullPrompt},
	})
	if err != nil {
		return "", err
	}
	msg = append(msg, '\n')

	cmd := exec.CommandContext(ctx, a.bin, args...)
	cmd.Dir = dir
	cmd.Env = cleanAntigravityEnv(os.Environ())
	cmd.Stdin = bytes.NewReader(msg)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	text, errMsg, failed := parseAntigravityStream(stdout.Bytes())
	out := strings.TrimSpace(text)
	if runErr != nil || failed || out == "" {
		detail := strings.TrimSpace(strings.Join([]string{errMsg, stderr.String()}, " "))
		if detail == "" {
			detail = tail(stdout.String(), 800)
		}
		if le := asLimitError(providerGoogle, detail, time.Now()); le != nil {
			return "", le
		}
		return "", fmt.Errorf("antigravity %s: %v: %s", a.model, runErr, tail(detail, 800))
	}
	return out, nil
}

// cleanAntigravityEnv strips enclosing SSH/harness variables that make the
// Antigravity CLI skip the local OS Keychain and fail headless auth.
func cleanAntigravityEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY", "AGY_ACP_FORCE_FILE_STORAGE", "ANTIGRAVITY_SOURCE_METADATA":
			continue
		}
		out = append(out, kv)
	}
	return out
}

// parseAntigravityStream reads NDJSON events from `agy --output-format stream-json`.
func parseAntigravityStream(stream []byte) (text string, errMsg string, failed bool) {
	var deltas strings.Builder
	for _, line := range bytes.Split(stream, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var ev struct {
			Event      string `json:"event"`
			StepUpdate *struct {
				StepType  string `json:"step_type"`
				TextDelta string `json:"text_delta"`
			} `json:"step_update"`
			Result *struct {
				Status   string `json:"status"`
				Response string `json:"response"`
				Error    string `json:"error"`
			} `json:"result"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Event {
		case "step_update":
			if ev.StepUpdate != nil && ev.StepUpdate.StepType == "agent_response" && ev.StepUpdate.TextDelta != "" {
				deltas.WriteString(ev.StepUpdate.TextDelta)
			}
		case "result":
			if ev.Result != nil {
				if ev.Result.Response != "" {
					text = ev.Result.Response
				}
				if ev.Result.Status != "" && ev.Result.Status != "SUCCESS" {
					failed = true
					errMsg = ev.Result.Error
					if errMsg == "" {
						errMsg = "status " + ev.Result.Status
					}
				}
			}
		}
	}
	if text == "" {
		text = deltas.String()
	}
	return text, errMsg, failed
}

// findAntigravity looks on PATH for agy/antigravity, then ~/.local/bin/agy, then T3 Code's managed tool directory.
func findAntigravity() string {
	for _, name := range []string{"agy", "antigravity"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		if p := filepath.Join(home, ".local", "bin", "agy"); isExecutable(p) {
			return p
		}
		if p := findManagedAntigravity(filepath.Join(home, ".t3", "tools", "antigravity-acp")); p != "" {
			return p
		}
	}
	return "agy"
}

// findManagedAntigravity finds T3 Code's managed antigravity binary under ~/.t3/tools/antigravity-acp/<os-arch>/.
func findManagedAntigravity(root string) string {
	platform := runtime.GOOS + "-" + runtime.GOARCH
	pdir := filepath.Join(root, platform)
	if b, err := os.ReadFile(filepath.Join(pdir, "active.json")); err == nil {
		var active struct {
			ReleaseID string `json:"releaseId"`
		}
		if json.Unmarshal(b, &active) == nil && active.ReleaseID != "" && !strings.ContainsAny(active.ReleaseID, `/\`) {
			if p := filepath.Join(pdir, "versions", active.ReleaseID, "antigravity"); isExecutable(p) {
				return p
			}
		}
	}
	matches, _ := filepath.Glob(filepath.Join(pdir, "versions", "*", "antigravity"))
	for _, m := range matches {
		if isExecutable(m) {
			return m
		}
	}
	return ""
}

// findClaude prefers Claude Code's native install (~/.local/bin/claude) over
// PATH so an older package-manager binary earlier on PATH cannot shadow it.
func findClaude() string {
	if home, err := os.UserHomeDir(); err == nil {
		if p := filepath.Join(home, ".local", "bin", "claude"); isExecutable(p) {
			return p
		}
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	return "claude"
}

// findCodex looks on PATH first, then in T3 Code's managed tool directory.
func findCodex() string {
	if p, err := exec.LookPath("codex"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	if p := findManagedCodex(filepath.Join(home, ".t3", "tools", "codex")); p != "" {
		return p
	}
	return "codex"
}

// findManagedCodex picks the version active.json names, if its binary is there, and
// otherwise the newest installed version. A version directory without a runnable binary
// (an update that was removed or never finished) is skipped.
func findManagedCodex(root string) string {
	if b, err := os.ReadFile(filepath.Join(root, "active.json")); err == nil {
		var active struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(b, &active) == nil && active.Version != "" && !strings.ContainsAny(active.Version, `/\`) {
			if p := filepath.Join(root, active.Version, "bin", "codex"); isExecutable(p) {
				return p
			}
		}
	}
	matches, _ := filepath.Glob(filepath.Join(root, "*", "bin", "codex"))
	var found []string
	for _, m := range matches {
		if isExecutable(m) {
			found = append(found, m)
		}
	}
	if len(found) == 0 {
		return ""
	}
	version := func(p string) string { return filepath.Base(filepath.Dir(filepath.Dir(p))) }
	sort.Slice(found, func(i, j int) bool { return versionLess(version(found[i]), version(found[j])) })
	return found[len(found)-1]
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// versionLess compares dotted versions number by number, so 0.99.0 < 0.166.0.
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return a < b
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// ask adds a per-call timeout, retries, and a transcript of every exchange.
func (r *Run) ask(ctx context.Context, a Agent, task, prompt string, web bool) (string, error) {
	return r.call(ctx, a, task, prompt, func(cctx context.Context) (string, error) { return a.Ask(cctx, prompt, web) })
}

// askFiles is ask with files for the model to look at.
func (r *Run) askFiles(ctx context.Context, a Agent, task, prompt string, files []string) (string, error) {
	return r.call(ctx, a, task, prompt, func(cctx context.Context) (string, error) { return a.AskFiles(cctx, prompt, files) })
}

func (r *Run) call(ctx context.Context, a Agent, task, prompt string, do func(context.Context) (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	n := r.nextCall()
	base := filepath.Join(r.out, "log", fmt.Sprintf("%03d-%s-%s", n, task, a.Name()))
	_ = os.WriteFile(base+".prompt.md", []byte(prompt), 0o644)

	var lastErr error
	for attempt := 1; attempt <= r.cfg.retries+1; attempt++ {
		if err := r.limits.wait(ctx, a.Provider()); err != nil {
			_ = os.WriteFile(base+".error.txt", []byte(err.Error()), 0o644)
			return "", err
		}
		start := time.Now()
		cctx, cancel := context.WithTimeout(ctx, r.cfg.timeout)
		out, err := do(cctx)
		cancel()
		// A usage limit is not a failed attempt: wait it out and call again.
		var limited *limitError
		if errors.As(err, &limited) && ctx.Err() == nil {
			r.logf("    %s %s stopped by a limit: %s", a.Name(), task, firstLine(limited.Message))
			r.limits.markLimited(limited.Provider, limited.Until)
			attempt--
			continue
		}
		if err == nil {
			r.recordCall(true)
			r.logf("    %s %s done in %s", a.Name(), task, time.Since(start).Round(time.Second))
			_ = os.WriteFile(base+".response.md", []byte(out), 0o644)
			return out, nil
		}
		lastErr = err
		if errors.Is(ctx.Err(), context.Canceled) {
			break
		}
		r.logf("    %s %s attempt %d failed: %v", a.Name(), task, attempt, firstLine(err.Error()))
	}
	r.recordCall(false)
	_ = os.WriteFile(base+".error.txt", []byte(lastErr.Error()), 0o644)
	return "", lastErr
}

func (r *Run) recordCall(ok bool) {
	r.mu.Lock()
	if ok {
		r.callSuccesses++
	} else {
		r.callFailures++
	}
	r.mu.Unlock()
}

func (r *Run) callCounts() (ok, failed int) {
	r.mu.Lock()
	ok, failed = r.callSuccesses, r.callFailures
	r.mu.Unlock()
	return ok, failed
}

// ensureTempDir switches TMPDIR to /tmp if the inherited temp directory does
// not exist, so both this process and child CLIs get a usable temp path.
func ensureTempDir() {
	dir := os.TempDir()
	if dir == "/tmp" {
		return
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		_ = os.Setenv("TMPDIR", "/tmp")
	}
}

// mkdirTemp creates a temp directory, falling back to /tmp if TMPDIR disappeared
// mid-run (for example when a parent launcher cleaned up its own temp folder).
func mkdirTemp(pattern string) (string, error) {
	dir, err := os.MkdirTemp("", pattern)
	if err == nil {
		return dir, nil
	}
	if !os.IsNotExist(err) || os.TempDir() == "/tmp" {
		return "", err
	}
	_ = os.Setenv("TMPDIR", "/tmp")
	return os.MkdirTemp("/tmp", pattern)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// ping asks every panelist for one short sentence, to check the CLIs, the models and that
// no personal plugin or style reaches the reply. It reports whether all of them answered.
func (r *Run) ping(ctx context.Context) bool {
	const question = "In one complete English sentence of at most 25 words, say what a fuzzer does."
	ok := true
	if c, isCodex := r.agents["astra"].(*CodexAgent); isCodex {
		r.logf("codex: %s", c.bin)
	}
	for _, key := range r.order {
		a := r.agents[key]
		start := time.Now()
		cctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		out, err := a.Ask(cctx, question, false)
		cancel()
		if err != nil {
			ok = false
			fmt.Printf("%-6s %s FAILED after %s: %s\n", key, a.Label(), time.Since(start).Round(time.Second), firstLine(err.Error()))
			continue
		}
		fmt.Printf("%-6s %s OK in %s: %s\n", key, a.Label(), time.Since(start).Round(time.Second), oneLine(out, 300))
	}
	return ok
}
