package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const samplePicture = `\begin{tikzpicture}
\node[draw] at (0,0) {Sample $\mu_s'$};
\end{tikzpicture}`

func figureDraft() *Draft {
	d := goodDraft()
	d.Body += "\n\n\\placeholder{Figure 1 to draw: A shows {nested} beams; B shows $x$.}\n\n\\emph{Figure 1.} The beams.\nStill the caption.\n\nNext paragraph.\n\n\\placeholder{Not a figure.}\n\n\\placeholder{Figure 2: the flow.}"
	return d
}

func TestFindFigures(t *testing.T) {
	d := figureDraft()
	figs := findFigures(d.Body)
	if len(figs) != 2 {
		t.Fatalf("found %d figures: %+v", len(figs), figs)
	}
	if figs[0].N != 1 || !strings.Contains(figs[0].Spec, "{nested} beams") {
		t.Errorf("first: %+v", figs[0])
	}
	if figs[0].Caption != "\\emph{Figure 1.} The beams.\nStill the caption." {
		t.Errorf("caption: %q", figs[0].Caption)
	}
	if figs[1].N != 2 || figs[1].Caption != "" {
		t.Errorf("second: %+v", figs[1])
	}
}

func TestPlaceFigureKeepsOtherPlaceholders(t *testing.T) {
	d := figureDraft()
	figs := findFigures(d.Body)
	out := assemble(d, []*figureResult{{Spec: figs[0], Passed: true, Picture: samplePicture}, {Spec: figs[1], Passed: false}})
	if strings.Contains(out.Body, "Figure 1 to draw") || !strings.Contains(out.Body, samplePicture) {
		t.Errorf("figure 1 not placed: %s", out.Body)
	}
	if !strings.Contains(out.Body, `\placeholder{Figure 2: the flow.}`) {
		t.Error("a figure that did not pass must stay a placeholder")
	}
	src := out.source()
	if !strings.Contains(src, `\usepackage{tikz}`) || !strings.Contains(src, `\usetikzlibrary{`) {
		t.Errorf("no TikZ setup: %s", src[:300])
	}
	if strings.Contains(goodDraft().source(), "tikz") {
		t.Error("a document without pictures needs no TikZ")
	}
}

func TestLintTikz(t *testing.T) {
	if issues := lintTikz(samplePicture); len(issues) != 0 {
		t.Errorf("clean picture: %v", issues)
	}
	wrap := func(s string) string { return "\\begin{tikzpicture}\n\\node {x};\n" + s + "\n\\end{tikzpicture}" }
	for pic, want := range map[string]string{
		wrap(`\input{/etc/passwd}`):                                    "not allowed",
		wrap(`\usepackage{siunitx}`):                                   "not allowed",
		wrap(`\includegraphics{a.png}`):                                "not allowed",
		wrap(`\write18{ls}`):                                           "not allowed",
		wrap(`\node[font=\tiny] {small};`):                             "not allowed",
		wrap(`\definecolor{a}{rgb}{1,0,0}`):                            "not allowed",
		wrap(`\node[font=\footnotesize] {x};`):                         "document class",
		wrap(`\node {μ};`):                                             "not ASCII",
		wrap(`\node {$x};`):                                            "never closed",
		"text " + samplePicture:                                        "exactly one",
		samplePicture + samplePicture:                                  "Draw one",
		"\\begin{tikzpicture}\\draw (0,0) -- (1,1);\\end{tikzpicture}": "no labels",
	} {
		if issues := strings.Join(lintTikz(pic), " | "); !strings.Contains(issues, want) {
			t.Errorf("%q: want %q in %q", pic, want, issues)
		}
	}
}

func TestPictureSyntaxIsNotRunningText(t *testing.T) {
	d := goodDraft()
	d.Body += "\n\n\\begin{center}\n\\begin{tikzpicture}\n\\node {a_b 50% & # μ $x$y};\n- (0,0);\n\\end{tikzpicture}\n\\end{center}"
	if issues := checkDraft(d); len(issues) != 0 {
		t.Errorf("issues from inside a picture: %v", issues)
	}
	if with, without := texWords(d.Body), texWords(goodDraft().Body); with != without {
		t.Errorf("words in a picture counted: %d vs %d", with, without)
	}
}

func TestVerdictsMustPassEveryCheck(t *testing.T) {
	yes := map[string]bool{"legible": true}
	no := map[string]bool{"legible": true, "no_overlaps": false}
	for name, c := range map[string]struct {
		v    *figureVerdict
		want bool
	}{
		"all good":       {&figureVerdict{Verdict: "pass", Checks: yes}, true},
		"said fix":       {&figureVerdict{Verdict: "fix", Checks: yes}, false},
		"a failed check": {&figureVerdict{Verdict: "pass", Checks: no}, false},
		"no checks":      {&figureVerdict{Verdict: "pass"}, false},
		"no verdict":     {nil, false},
	} {
		if got := c.v.passed(); got != c.want {
			t.Errorf("%s: passed = %v", name, got)
		}
	}
	if f := (&figureVerdict{Verdict: "pass", Checks: no}).failures(); len(f) != 1 || !strings.Contains(f[0], "no_overlaps") {
		t.Errorf("unexplained failed check: %v", f)
	}
}

// scriptedAgent answers the figure stage from fixed lists.
type scriptedAgent struct {
	FakeAgent
	drawings, verdicts []string
	seen               []string
}

func (s *scriptedAgent) Ask(_ context.Context, prompt string, _ bool) (string, error) {
	s.seen = append(s.seen, prompt)
	out := s.drawings[0]
	if len(s.drawings) > 1 {
		s.drawings = s.drawings[1:]
	}
	return out, nil
}

func (s *scriptedAgent) AskFiles(_ context.Context, prompt string, _ []string) (string, error) {
	s.seen = append(s.seen, prompt)
	out := s.verdicts[0]
	if len(s.verdicts) > 1 {
		s.verdicts = s.verdicts[1:]
	}
	return out, nil
}

const (
	passJSON  = `{"verdict":"pass","checks":{"legible":true},"problems":[]}`
	fixJSON   = `{"verdict":"fix","checks":{"legible":false},"problems":["Panel B label is cut off."]}`
	tikzReply = "<<<TIKZ\n" + samplePicture + "\nTIKZ>>>"
)

func figureRun(t *testing.T, drawings, verdictsA, verdictsB []string, render figureRenderer) (*Run, *scriptedAgent) {
	t.Helper()
	drawer := &scriptedAgent{FakeAgent: FakeAgent{key: "opus", display: "Opus"}, drawings: drawings}
	a := &scriptedAgent{FakeAgent: FakeAgent{key: "astra", display: "Astra"}, verdicts: verdictsA}
	b := &scriptedAgent{FakeAgent: FakeAgent{key: "fable", display: "Fable"}, verdicts: verdictsB}
	r := &Run{
		cfg:    config{drawer: "opus", figureAttempts: 3, timeout: time.Minute},
		out:    t.TempDir(),
		order:  []string{"astra", "opus", "fable"},
		agents: map[string]Agent{"astra": a, "opus": drawer, "fable": b},
		render: render,
	}
	if err := os.MkdirAll(filepath.Join(r.out, "log"), 0o755); err != nil {
		t.Fatal(err)
	}
	return r, drawer
}

func oneFigureDraft() *Draft {
	d := goodDraft()
	d.Body += "\n\n\\placeholder{Figure 1 to draw: the sensor.}\n\n\\emph{Figure 1.} The sensor."
	return d
}

func TestFigurePassesAfterTheDrawerFixesWhatValidatorsFound(t *testing.T) {
	r, drawer := figureRun(t, []string{tikzReply},
		[]string{fixJSON, passJSON}, []string{passJSON}, fakeRender)
	final := r.drawFigures(context.Background(), oneFigureDraft())
	if !strings.Contains(final.Body, samplePicture) || strings.Contains(final.Body, `\placeholder`) {
		t.Fatalf("not placed: %s", final.Body)
	}
	if len(drawer.seen) != 2 || !strings.Contains(drawer.seen[1], "Panel B label is cut off") {
		t.Errorf("the validators' problem did not reach the drawer: %d prompts", len(drawer.seen))
	}
}

func TestFigureThatNeverPassesStaysAPlaceholder(t *testing.T) {
	r, drawer := figureRun(t, []string{tikzReply}, []string{fixJSON}, []string{passJSON}, fakeRender)
	final := r.drawFigures(context.Background(), oneFigureDraft())
	if !strings.Contains(final.Body, `\placeholder{Figure 1`) || strings.Contains(final.Body, "tikzpicture") {
		t.Errorf("a rejected figure was placed: %s", final.Body)
	}
	if len(drawer.seen) != 3 {
		t.Errorf("attempts = %d", len(drawer.seen))
	}
	report, _ := os.ReadFile(filepath.Join(r.out, "figures", "report.md"))
	if !strings.Contains(string(report), "did NOT pass") {
		t.Errorf("report: %s", report)
	}
}

func TestMeasuredProblemsReachTheDrawerBeforeAnyValidator(t *testing.T) {
	calls := 0
	render := func(ctx context.Context, s, dir, name string) (*renderedFigure, error) {
		calls++
		fig, err := fakeRender(ctx, s, dir, name)
		if calls == 1 {
			fig.Issues = []string{`The labels "a" and "b" overlap.`}
		}
		return fig, err
	}
	a := []string{passJSON}
	r, drawer := figureRun(t, []string{tikzReply}, a, a, render)
	r.drawFigures(context.Background(), oneFigureDraft())
	if len(drawer.seen) < 2 || !strings.Contains(drawer.seen[1], "overlap") {
		t.Errorf("drawer prompts: %d", len(drawer.seen))
	}
}

func TestTheFinalCheckCanSendAFigureBack(t *testing.T) {
	// Validators pass the figure alone, object once in the final check, then pass.
	r, drawer := figureRun(t, []string{tikzReply},
		[]string{passJSON, fixJSON, passJSON, passJSON}, []string{passJSON}, fakeRender)
	final := r.drawFigures(context.Background(), oneFigureDraft())
	if !strings.Contains(final.Body, samplePicture) {
		t.Errorf("not placed after the redraw: %s", final.Body)
	}
	if len(drawer.seen) != 2 || !strings.Contains(drawer.seen[1], "Panel B label is cut off") {
		t.Errorf("drawer prompts: %d", len(drawer.seen))
	}
}

func TestAnEngineErrorIsReadFromTeXsOwnLog(t *testing.T) {
	got := engineError(renderReport{Error: "TeX stopped.", Log: []string{"noise", "! Undefined control sequence.", "x", "l.7 \\badcommand"}})
	if got != `Undefined control sequence. At: l.7 \badcommand` {
		t.Errorf("got %q", got)
	}
	if got := engineError(renderReport{Error: "TeX stopped."}); got != "TeX stopped." {
		t.Errorf("got %q", got)
	}
}

func TestAFailedFigureContinuesFromItsLastPictureAndObjections(t *testing.T) {
	r, drawer := figureRun(t, []string{tikzReply}, []string{fixJSON}, []string{passJSON}, fakeRender)
	r.figureSeeds = map[int]string{}
	r.drawFigures(context.Background(), oneFigureDraft())
	dir := filepath.Join(r.out, "figures")
	seed, err := os.ReadFile(filepath.Join(dir, "figure-1.seed.tex"))
	if err != nil || !strings.Contains(string(seed), "tikzpicture") {
		t.Fatalf("seed: %q, %v", seed, err)
	}

	// A later run, in the same directory, starts where this one stopped.
	again, drawer2 := figureRun(t, []string{tikzReply}, []string{passJSON}, []string{passJSON}, fakeRender)
	again.out = r.out
	d := again.restoreFigures(oneFigureDraft(), again.out)
	final := again.drawFigures(context.Background(), d)
	if !strings.Contains(final.Body, samplePicture) {
		t.Errorf("not placed: %s", final.Body)
	}
	if !strings.Contains(drawer2.seen[0], "IT DID NOT PASS") || !strings.Contains(drawer2.seen[0], "Panel B label is cut off") {
		t.Errorf("first prompt lacks the earlier objections: %s", oneLine(drawer2.seen[0], 200))
	}
	if _, err := os.Stat(filepath.Join(dir, "figure-1.problems.txt")); err == nil {
		t.Error("a figure that passed should leave no objections behind")
	}
	_ = drawer
}

func TestAPictureNobodyObjectedToIsCheckedBeforeAnyRedraw(t *testing.T) {
	r, drawer := figureRun(t, []string{tikzReply}, []string{passJSON}, []string{passJSON}, fakeRender)
	r.figureSeeds = map[int]string{1: samplePicture}
	final := r.drawFigures(context.Background(), oneFigureDraft())
	if !strings.Contains(final.Body, samplePicture) {
		t.Errorf("not placed: %s", final.Body)
	}
	if len(drawer.seen) != 0 {
		t.Errorf("the drawer was asked %d times", len(drawer.seen))
	}
}

func TestCommonFontSize(t *testing.T) {
	svg := `<text font-size="6"/><text font-size="8"/><text font-size="8"/>`
	if got := commonFontSize(svg); got != 8 {
		t.Errorf("got %v", got)
	}
	if got := commonFontSize("<svg/>"); got != 0 {
		t.Errorf("no text: got %v", got)
	}
}

// fitRun scripts the page counts the measurement reports, in order.
func fitRun(t *testing.T, replies []string, pages ...int) (*Run, *scriptedAgent) {
	t.Helper()
	r, writer := figureRun(t, replies, nil, nil, fakeRender)
	r.cfg.writer, r.cfg.words = "opus", 950
	r.measure = func(string) (pageFill, error) {
		n := pages[0]
		if len(pages) > 1 {
			pages = pages[1:]
		}
		return pageFill{Pages: n, Used: 136, Height: 650}, nil
	}
	return r, writer
}

func TestFitPagesCutsUntilTheProposalFits(t *testing.T) {
	long := oneFigureDraft()
	long.Body = strings.Replace(long.Body, "\\section{Specific Aims}", "\\section{Specific Aims}\n\nA sentence too many here.", 1)
	r, writer := fitRun(t, []string{oneFigureDraft().text()}, 3, 2)
	got := r.fitAndKeep(context.Background(), long)
	if strings.Contains(got.Body, "too many") {
		t.Errorf("not cut: %s", got.Body)
	}
	if len(writer.seen) != 1 || !strings.Contains(writer.seen[0], "12 lines past") || !strings.Contains(writer.seen[0], "168 words") {
		t.Errorf("prompt: %v", writer.seen)
	}
	if _, err := os.Stat(filepath.Join(r.out, "proposal-before-fit.tex")); err != nil {
		t.Errorf("the uncut text is not kept: %v", err)
	}
}

func TestFitPagesLeavesAFittingProposalAlone(t *testing.T) {
	r, writer := fitRun(t, []string{"unused"}, 2)
	d := oneFigureDraft()
	if got := r.fitPages(context.Background(), d); got != d || len(writer.seen) != 0 {
		t.Errorf("changed a proposal that fits, %d calls", len(writer.seen))
	}
}

func TestFitPagesRefusesACutThatChangesTheFigure(t *testing.T) {
	r, _ := fitRun(t, []string{goodDraft().text()}, 3)
	d := oneFigureDraft()
	if got := r.fitPages(context.Background(), d); got != d {
		t.Errorf("accepted a cut without the figure: %s", got.Body)
	}
}

func TestMeasureTeX(t *testing.T) {
	if _, err := exec.LookPath("pdflatex"); err != nil {
		t.Skip("no pdflatex")
	}
	d := goodDraft()
	short, err := measureTeX(d.source())
	if err != nil || short.Pages != 1 || short.Used <= 0 || short.Height <= 0 {
		t.Fatalf("short: %+v, %v", short, err)
	}
	d.Body += strings.Repeat("\n\n\\rule{0pt}{5cm}", 12)
	long, err := measureTeX(d.source())
	if err != nil || long.Pages < 2 {
		t.Errorf("long: %+v, %v", long, err)
	}
}

func TestRetryRenderOnlyRetriesAnUnreachableEngine(t *testing.T) {
	calls := 0
	failing := func(message string, failures int) figureRenderer {
		return func(ctx context.Context, source, dir, name string) (*renderedFigure, error) {
			calls++
			if calls <= failures {
				return nil, errors.New(message)
			}
			return fakeRender(ctx, source, dir, name)
		}
	}
	if _, err := retryRender(failing("the app's TeX engine could not draw it: network error", 2))(context.Background(), "", t.TempDir(), "f"); err != nil || calls != 3 {
		t.Errorf("network: %d calls, %v", calls, err)
	}
	calls = 0
	if _, err := retryRender(failing("the app's TeX engine could not draw it: Undefined control sequence", 9))(context.Background(), "", t.TempDir(), "f"); err == nil || calls != 1 {
		t.Errorf("a real TeX error: %d calls, %v", calls, err)
	}
}
