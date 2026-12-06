package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// taskAgent answers by task, and records what it was asked.
type taskAgent struct {
	FakeAgent
	mu      sync.Mutex
	answers map[string]func(prompt string) (string, error)
	calls   []string
}

func (a *taskAgent) Ask(_ context.Context, prompt string, _ bool) (string, error) {
	task := taskRe.FindStringSubmatch(prompt)[1]
	a.mu.Lock()
	a.calls = append(a.calls, task)
	f := a.answers[task]
	a.mu.Unlock()
	if f != nil {
		return f(prompt)
	}
	switch task {
	case "discuss-draft":
		return "Fine.", nil
	case "decide-draft":
		return `{"action":"accept","must_fix":[],"reason":"ok"}`, nil
	case "review":
		return `{"verdict":"accept","scores":{"approach":8},"must_fix":[]}`, nil
	}
	return "", nil
}

func revised(body string) func(string) (string, error) {
	return func(string) (string, error) {
		return "TITLE: A title\n<<<PAPERS\n[{\"cite_key\":\"smith2020\",\"title\":\"A paper\",\"authors\":\"Smith, J.\",\"year\":\"2020\"}]\nPAPERS>>>\n<<<LATEX\n\\section{Specific Aims}\n" + body + " \\cite{smith2020}\nLATEX>>>", nil
	}
}

func improveRun(t *testing.T, iterations int) (*Run, *taskAgent, *taskAgent, *taskAgent) {
	t.Helper()
	long := strings.Repeat("word ", 90)
	writer := &taskAgent{FakeAgent: FakeAgent{key: "opus", display: "Opus"}, answers: map[string]func(string) (string, error){"revise": revised(long + "repaired")}}
	skeptic := &taskAgent{FakeAgent: FakeAgent{key: "astra", display: "Astra"}, answers: map[string]func(string) (string, error){
		"skeptic": func(string) (string, error) {
			return `{"holes":[{"severity":"major","where":"Aim 1","claim":"c","why":"y","fix":"f"},{"severity":"minor","where":"x","claim":"c","why":"y","fix":"f"}],"summary":"Aim 1."}`, nil
		},
		"triage": func(string) (string, error) {
			return `{"accepted":["Aim 1: fix the control."],"rejected":[{"hole":"x","reason":"false alarm"}]}`, nil
		},
	}}
	referee := &taskAgent{FakeAgent: FakeAgent{key: "fable", display: "Fable"}, answers: skeptic.answers}
	r := &Run{
		cfg:     config{writer: "opus", drawer: "opus", words: 100, revisions: 0, timeout: time.Minute, maxIterations: iterations, figureAttempts: 1},
		out:     t.TempDir(),
		order:   []string{"astra", "opus", "fable"},
		agents:  map[string]Agent{"astra": skeptic, "opus": writer, "fable": referee},
		render:  fakeRender,
		measure: func(string) (pageFill, error) { return pageFill{Pages: 2}, nil },
	}
	for _, d := range []string{"log", "drafts"} {
		if err := os.MkdirAll(filepath.Join(r.out, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return r, writer, skeptic, referee
}

func startDraft() *Draft {
	d := goodDraft()
	d.Body = strings.Repeat("word ", 90) + d.Body
	return d
}

func compareAnswer(better string) func(string) (string, error) {
	return func(string) (string, error) {
		return `{"better":"` + better + `","score_a":7,"score_b":8,"reason":"Clearer."}`, nil
	}
}

func TestSkepticHolesReachTheWriterAndOnlyAWinReplacesTheBest(t *testing.T) {
	r, writer, skeptic, referee := improveRun(t, 2)
	// Judges see versions in random order, so they name the repaired one by its text.
	pick := func(prompt string) (string, error) {
		a := prompt[strings.Index(prompt, "VERSION A:"):strings.Index(prompt, "VERSION B:")]
		if strings.Contains(a, "repaired") {
			return compareAnswer("A")(prompt)
		}
		return compareAnswer("B")(prompt)
	}
	skeptic.answers["compare-drafts"], referee.answers["compare-drafts"] = pick, pick
	best := r.improve(context.Background(), startDraft(), time.Now())
	if !strings.Contains(best.Body, "repaired") {
		t.Errorf("the repaired version should have won: %s", oneLine(best.Body, 100))
	}
	if !strings.Contains(strings.Join(writer.calls, ","), "revise") {
		t.Errorf("writer calls: %v", writer.calls)
	}
	if len(r.iterations) != 2 || r.iterations[0].Holes != 2 || r.iterations[0].Fixed != 1 {
		t.Fatalf("records: %+v", r.iterations)
	}
	if r.iterations[1].Lens == r.iterations[0].Lens {
		t.Error("each iteration should look from another angle")
	}
	if r.iterations[0].Skeptic == r.iterations[1].Skeptic {
		t.Error("the skeptic should rotate")
	}
	onDisk, err := loadDraft(r.out)
	if err != nil || !strings.Contains(onDisk.Body, "repaired") {
		t.Errorf("the best version must be on disk: %v", err)
	}
	for _, f := range []string{"iterations/iteration-01/skeptic.json", "iterations/iteration-02/best.tex", "ledger.md"} {
		if _, err := os.Stat(filepath.Join(r.out, f)); err != nil {
			t.Error(err)
		}
	}
}

func TestAWorseRevisionDoesNotReplaceTheBest(t *testing.T) {
	r, _, skeptic, referee := improveRun(t, 2)
	keep := func(prompt string) (string, error) {
		a := prompt[strings.Index(prompt, "VERSION A:"):strings.Index(prompt, "VERSION B:")]
		if strings.Contains(a, "repaired") {
			return compareAnswer("B")(prompt)
		}
		return compareAnswer("A")(prompt)
	}
	skeptic.answers["compare-drafts"], referee.answers["compare-drafts"] = keep, keep
	start := startDraft()
	best := r.improve(context.Background(), start, time.Now())
	if strings.Contains(best.Body, "repaired") {
		t.Error("the judges preferred the old version, but the new one was kept")
	}
	if onDisk, _ := loadDraft(r.out); strings.Contains(onDisk.Body, "repaired") {
		t.Error("the file on disk must stay the best version too")
	}
}

func TestLaterSkepticsSeeWhatWasAlreadyRaised(t *testing.T) {
	r, _, skeptic, referee := improveRun(t, 3)
	skeptic.answers["compare-drafts"], referee.answers["compare-drafts"] = compareAnswer("A"), compareAnswer("A")
	var prompts []string
	raise := skeptic.answers["skeptic"]
	record := func(p string) (string, error) { prompts = append(prompts, p); return raise(p) }
	skeptic.answers["skeptic"], referee.answers["skeptic"] = record, record
	r.improve(context.Background(), startDraft(), time.Now())
	if len(prompts) < 2 || strings.Contains(prompts[0], "ALREADY RAISED") || !strings.Contains(prompts[1], "Aim 1: fix the control") {
		t.Errorf("%d skeptic prompts; ledger reached the second: %v", len(prompts), len(prompts) > 1 && strings.Contains(prompts[1], "ALREADY RAISED"))
	}
}

func TestTheLoopStopsWhenTimeIsUp(t *testing.T) {
	r, _, _, _ := improveRun(t, 0)
	r.cfg.duration = time.Hour
	best := r.improve(context.Background(), startDraft(), time.Now().Add(-2*time.Hour))
	if len(r.iterations) != 0 || best == nil {
		t.Errorf("ran %d iterations after the deadline", len(r.iterations))
	}
}

func TestFinishReserve(t *testing.T) {
	if got := finishReserve(6 * time.Hour); got != 40*time.Minute {
		t.Errorf("6h: %s", got)
	}
	if got := finishReserve(30 * time.Minute); got != 5*time.Minute {
		t.Errorf("30m: %s", got)
	}
}

func TestRestoreFiguresKeepsPicturesAsSeeds(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "figures"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "figures", "figure-1.spec.txt"), []byte("Figure 1 to draw: beams.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := goodDraft()
	d.Body += "\n\n\\begin{center}\n" + samplePicture + "\n\\end{center}\n\n\\emph{Figure 1.} The beams."
	r := &Run{out: t.TempDir()}
	out := r.restoreFigures(d, dir)
	if strings.Contains(out.Body, "tikzpicture") || !strings.Contains(out.Body, `\placeholder{Figure 1 to draw: beams.}`) {
		t.Errorf("body: %s", out.Body)
	}
	if r.figureSeeds[1] != samplePicture {
		t.Errorf("seed: %q", r.figureSeeds[1])
	}
	if !strings.Contains(d.Body, "tikzpicture") {
		t.Error("the original draft must stay as it was")
	}
	if figs := findFigures(out.Body); len(figs) != 1 || figs[0].Caption == "" {
		t.Errorf("figures: %+v", figs)
	}
}

func TestTheTitleSuffixMakesASecondDocument(t *testing.T) {
	f := &fakeBolo{t: t}
	r, c := testRun(t, f)
	r.cfg.titleSuffix = " (v2)"
	doc, err := r.uploadDraft(context.Background(), c, goodDraft())
	if err != nil {
		t.Fatal(err)
	}
	if f.doc.Title != "A title (v2)" || doc.Title != "A title (v2)" {
		t.Errorf("title: %q", f.doc.Title)
	}
}

func TestAResumedRunRemembersObjectionsAndFigureSeeds(t *testing.T) {
	r, _, skeptic, referee := improveRun(t, 1)
	skeptic.answers["compare-drafts"], referee.answers["compare-drafts"] = compareAnswer("A"), compareAnswer("A")
	if err := os.WriteFile(filepath.Join(r.out, "ledger.md"), []byte("[physics, upheld] An earlier objection.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.out, "iterations", "iteration-04"), 0o755); err != nil {
		t.Fatal(err)
	}
	var prompt string
	raise := skeptic.answers["skeptic"]
	record := func(p string) (string, error) { prompt = p; return raise(p) }
	skeptic.answers["skeptic"], referee.answers["skeptic"] = record, record
	r.improve(context.Background(), startDraft(), time.Now())
	if !strings.Contains(prompt, "An earlier objection") {
		t.Error("the resumed skeptic did not see the earlier objection")
	}
	if len(r.iterations) != 1 || r.iterations[0].N != 5 {
		t.Errorf("numbering did not continue: %+v", r.iterations)
	}

	// A draft that already has placeholders takes its seed from the run's directory.
	dir := filepath.Join(r.out, "figures")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "figure-1.seed.tex"), []byte(samplePicture+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := goodDraft()
	d.Body += "\n\n\\placeholder{Figure 1 to draw: beams.}"
	r.restoreFigures(d, r.out)
	if r.figureSeeds[1] != samplePicture {
		t.Errorf("seed: %q", r.figureSeeds[1])
	}
}

// judgeBy has both judges prefer the version containing text.
func judgeBy(text string, judges ...*taskAgent) {
	pick := func(prompt string) (string, error) {
		a := prompt[strings.Index(prompt, "VERSION A:"):strings.Index(prompt, "VERSION B:")]
		if strings.Contains(a, text) {
			return compareAnswer("A")(prompt)
		}
		return compareAnswer("B")(prompt)
	}
	for _, j := range judges {
		j.answers["compare-drafts"] = pick
	}
}

// preferOld has both judges pick the version without the text.
func preferOld(text string, agents ...*taskAgent) {
	keep := func(prompt string) (string, error) {
		a := prompt[strings.Index(prompt, "VERSION A:"):strings.Index(prompt, "VERSION B:")]
		if strings.Contains(a, text) {
			return compareAnswer("B")(prompt)
		}
		return compareAnswer("A")(prompt)
	}
	for _, a := range agents {
		a.answers["compare-drafts"] = keep
	}
}

func TestARejectedRepairStaysOpenAndAResumedRunTriesEverythingNoVersionHas(t *testing.T) {
	r, writer, skeptic, referee := improveRun(t, 2)
	preferOld("repaired", skeptic, referee)
	r.improve(context.Background(), startDraft(), time.Now())
	if !strings.Contains(strings.Join(writer.calls, ","), "revise") {
		t.Errorf("the writer should have tried the repair: %v", writer.calls)
	}
	if len(r.openHoles) != 2 || !strings.Contains(r.openHoles[0], "Aim 1") {
		t.Errorf("open holes: %v", r.openHoles)
	}

	again, writer2, skeptic2, referee2 := improveRun(t, 1)
	again.out = r.out
	judgeBy("repaired", skeptic2, referee2)
	var prompts []string
	repair := writer2.answers["revise"]
	writer2.answers["revise"] = func(p string) (string, error) { prompts = append(prompts, p); return repair(p) }
	best := again.improve(context.Background(), startDraft(), time.Now())
	if len(prompts) == 0 || strings.Count(prompts[0], "Aim 1: fix the control.") != 2 {
		t.Errorf("the holes of both earlier iterations should reach the writer together: %d prompts", len(prompts))
	}
	if !strings.Contains(best.Body, "repaired") {
		t.Errorf("the repair should have won: %s", oneLine(best.Body, 100))
	}
	if len(again.iterations) != 3 || !again.iterations[1].Repaired {
		t.Errorf("the report lost earlier iterations or their repair: %+v", again.iterations)
	}
	if holes := again.leftoverHoles(2); len(holes) != 0 {
		t.Errorf("a later resume would repeat the repair: %v", holes)
	}
}

func TestATieKeepsWhatTheRefereeUpheld(t *testing.T) {
	r, _, skeptic, _ := improveRun(t, 1)
	var calls atomic.Int32
	skeptic.answers["compare-drafts"] = func(prompt string) (string, error) {
		n := calls.Add(1)
		// The first judge picks the repair, the second the old text.
		a := prompt[strings.Index(prompt, "VERSION A:"):strings.Index(prompt, "VERSION B:")]
		if strings.Contains(a, "repaired") == (n == 1) {
			return compareAnswer("A")(prompt)
		}
		return compareAnswer("B")(prompt)
	}
	best := r.improve(context.Background(), startDraft(), time.Now())
	if calls.Load() != 2 || !strings.Contains(best.Body, "repaired") {
		t.Errorf("%d votes; the repair should stand on a tie: %s", calls.Load(), oneLine(best.Body, 100))
	}
}

func TestNoRefineGoesFromSkepticToRepair(t *testing.T) {
	r, writer, skeptic, referee := improveRun(t, 1)
	r.cfg.noRefine = true
	judgeBy("repaired", skeptic, referee)
	best := r.improve(context.Background(), startDraft(), time.Now())
	if calls := strings.Join(append(skeptic.calls, referee.calls...), ","); strings.Contains(calls, "review") {
		t.Errorf("no review was asked for: %s", calls)
	}
	if !strings.Contains(best.Body, "repaired") || !strings.Contains(strings.Join(writer.calls, ","), "revise") {
		t.Errorf("writer calls %v, best %s", writer.calls, oneLine(best.Body, 100))
	}
}

func TestAFailedSkepticDoesNotEndTheRun(t *testing.T) {
	r, _, skeptic, _ := improveRun(t, 2)
	r.cfg.noRefine = true
	skeptic.answers["skeptic"] = func(string) (string, error) { return "", errors.New("no answer") }
	if best := r.improve(context.Background(), startDraft(), time.Now()); best == nil || len(r.iterations) != 2 {
		t.Errorf("iterations: %+v", r.iterations)
	}
}

func TestJudgesCompareTheVersionCutToTwoPages(t *testing.T) {
	r, writer, skeptic, referee := improveRun(t, 1)
	judgeBy("trimmed", skeptic, referee)
	writer.answers["fit"] = revised(strings.Repeat("word ", 85) + "trimmed")
	var mu sync.Mutex
	var compared []string
	judge := skeptic.answers["compare-drafts"]
	record := func(p string) (string, error) {
		mu.Lock()
		compared = append(compared, p)
		mu.Unlock()
		return judge(p)
	}
	skeptic.answers["compare-drafts"], referee.answers["compare-drafts"] = record, record
	r.measure = func(source string) (pageFill, error) {
		if strings.Contains(source, "repaired") {
			return pageFill{Pages: 3, Used: 27, Height: 650}, nil
		}
		return pageFill{Pages: 2}, nil
	}
	best := r.improve(context.Background(), startDraft(), time.Now())
	if !strings.Contains(best.Body, "trimmed") {
		t.Errorf("best: %s", oneLine(best.Body, 100))
	}
	if len(compared) == 0 {
		t.Fatal("no comparison")
	}
	for _, p := range compared {
		if strings.Contains(p, "repaired") {
			t.Error("the judges saw the version over two pages")
		}
	}
	if _, err := os.Stat(filepath.Join(r.iterationDir(1), "before-fit.tex")); err != nil {
		t.Errorf("the uncut version is not kept: %v", err)
	}
}

func newsViewsDraft() *Draft {
	section := func(name string, n int) string {
		return `\section{` + name + "}\n" + strings.Repeat("Glucose rotates polarized light in a way sound can help model today. ", n) + "\n\n"
	}
	figure := func(n int) string {
		return fmt.Sprintf("\\placeholder{Figure %d to draw: a picture.}\n\n\\emph{Figure %d.} What to see.\n\n", n, n)
	}
	return &Draft{
		Title:      "Listening to glucose & co",
		Kicker:     "biosensors",
		Standfirst: "Light can tell glucose from other molecules, but tissue scrambles the message. Sound made by the same light may show how, and a clip on the earlobe could test it.",
		Author:     "Khadim",
		Papers:     []Paper{{CiteKey: "stark2019", Title: "A paper"}},
		Body: section("Introduction", 10) + `See \cite{stark2019}.` + "\n\n" + figure(1) + section("Optical Glucose Sensing", 10) + figure(2) +
			extensionStart + "\n" + section("An Adaptive Earlobe Sensor", 15) + figure(3) + extensionEnd + "\n" + section("Conclusion", 3),
	}
}

func TestNewsViewsDraftSurvivesTheRoundTrip(t *testing.T) {
	d := newsViewsDraft()
	back, err := parseDraft(d.text())
	if err != nil {
		t.Fatal(err)
	}
	if back.Kicker != d.Kicker || back.Standfirst != d.Standfirst {
		t.Fatalf("parsed kicker %q, standfirst %q", back.Kicker, back.Standfirst)
	}
	dir := t.TempDir()
	if err := d.save(dir); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadDraft(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(loaded.Body, "twocolumn") || loaded.Kicker != d.Kicker {
		t.Fatalf("the head should come from the fields, not the body:\n%s", loaded.Body)
	}
	if loaded.source() != d.source() {
		t.Fatal("saving and loading changed the document")
	}
	if issues := checkDraft(d); len(issues) > 0 {
		t.Fatalf("a good article has problems: %v", issues)
	}
	for _, want := range []string{"twocolumn]{article}", `\twocolumn[{%`, "BIOSENSORS", `glucose \& co`, `\textbf{Light can tell`} {
		if !strings.Contains(d.source(), want) {
			t.Errorf("the document lacks %q", want)
		}
	}
}

func TestFormatProblemsCatchTheWrongKindOfText(t *testing.T) {
	r := &Run{article: &newsViewsFormat}
	good := newsViewsDraft()
	if issues := r.formatProblems(good); len(issues) > 0 {
		t.Fatalf("a good article has problems: %v", issues)
	}
	cases := map[string]func(d *Draft){
		"KICKER":     func(d *Draft) { d.Kicker = "" },
		"STANDFIRST": func(d *Draft) { d.Standfirst = "Too short." },
		"EXTENSION":  func(d *Draft) { d.Body = extensionMarkRe.ReplaceAllString(d.Body, "") },
		"one third":  func(d *Draft) { d.Body += strings.Repeat("More background on what others did. ", 300) },
		"grant":      func(d *Draft) { d.Body = `\section{Specific Aims}` + "\n" + d.Body },
		"Aim 1":      func(d *Draft) { d.Body += "In Aim 1 we build it." },
		"figures":    func(d *Draft) { d.Body = strings.Replace(d.Body, `\placeholder{Figure 1 to draw: a picture.}`, "", 1) },
	}
	for want, change := range cases {
		d := *newsViewsDraft()
		change(&d)
		if issues := strings.Join(r.formatProblems(&d), " "); !strings.Contains(issues, want) {
			t.Errorf("after the %s change: %q", want, issues)
		}
	}
	if issues := (&Run{article: &twoPageFormat}).formatProblems(&Draft{}); len(issues) > 0 {
		t.Errorf("a two-page proposal has no such rules: %v", issues)
	}
}

func TestWordsLeaveOutWhatTheReaderDoesNotSee(t *testing.T) {
	body := "One two three.\n%EXTENSION-START\n\\placeholder{Figure 1 to draw: {nested} many words here}\n\nFour five.\n%EXTENSION-END\n"
	if got := texWords(body); got != 5 {
		t.Fatalf("got %d words", got)
	}
	if got := extensionShare(body); got != 0.4 {
		t.Fatalf("extension share %v", got)
	}
}

func TestAChangeStandsOnATieAndStopsWhenBothJudgesRejectIt(t *testing.T) {
	r, writer, skeptic, referee := improveRun(t, 1)
	r.cfg.changePath = filepath.Join(t.TempDir(), "change.md")
	if err := os.WriteFile(r.cfg.changePath, []byte("Write the testing section more simply."), 0o644); err != nil {
		t.Fatal(err)
	}
	var prompt string
	revise := writer.answers["revise"]
	writer.answers["revise"] = func(p string) (string, error) { prompt = p; return revise(p) }

	preferOld("repaired", skeptic, referee)
	if _, err := r.applyChange(context.Background(), startDraft()); err == nil {
		t.Error("a change both judges reject should stop the run")
	}
	if !strings.Contains(prompt, "Write the testing section more simply.") {
		t.Errorf("the request did not reach the writer: %s", oneLine(prompt, 200))
	}

	var calls atomic.Int32
	skeptic.answers["compare-drafts"] = func(p string) (string, error) {
		n := calls.Add(1)
		if !strings.Contains(p, "<request>\nWrite the testing section more simply.\n</request>") {
			t.Errorf("the request did not reach the judge: %s", oneLine(p, 200))
		}
		a := p[strings.Index(p, "VERSION A:"):strings.Index(p, "VERSION B:")]
		if strings.Contains(a, "repaired") == (n == 1) {
			return compareAnswer("A")(p)
		}
		return compareAnswer("B")(p)
	}
	changed, err := r.applyChange(context.Background(), startDraft())
	if err != nil || !strings.Contains(changed.Body, "repaired") {
		t.Errorf("a tie should let the change stand: %v", err)
	}
}

func TestCancelStopsReviewLoopImmediately(t *testing.T) {
	r, writer, skeptic, referee := improveRun(t, 1)
	r.cfg.revisions = 2
	ctx, cancel := context.WithCancel(context.Background())
	skeptic.answers["review"] = func(string) (string, error) {
		cancel()
		return "", context.Canceled
	}
	referee.answers["review"] = func(string) (string, error) {
		return "", context.Canceled
	}
	r.improve(ctx, startDraft(), time.Now())
	for _, a := range []*taskAgent{writer, skeptic, referee} {
		for _, c := range a.calls {
			if c == "discuss-draft" || c == "decide-draft" || c == "compare-drafts" || c == "skeptic" {
				t.Errorf("%s ran %q after cancellation", a.Name(), c)
			}
		}
	}
}

func TestImproveSkipsWastedFinalReviewPass(t *testing.T) {
	r, writer, skeptic, referee := improveRun(t, 1)
	r.cfg.revisions = 1
	skeptic.answers["decide-draft"] = func(string) (string, error) {
		return `{"action":"revise","must_fix":["Tighten aim 1."],"reason":"needs work"}`, nil
	}
	referee.answers["decide-draft"] = skeptic.answers["decide-draft"]
	writer.answers["decide-draft"] = skeptic.answers["decide-draft"]
	judgeBy("repaired", skeptic, referee)
	r.improve(context.Background(), startDraft(), time.Now())

	reviews := 0
	for _, c := range append(skeptic.calls, referee.calls...) {
		if c == "review" {
			reviews++
		}
	}
	// Only 1 review round (2 reviewers) before the revision, NOT a second wasted round on Draft 2.
	if reviews != 2 {
		t.Errorf("expected 2 review calls (1 round), got %d", reviews)
	}
}

func TestCompareDraftsPassesDiffAndRepairContextAndBreaksClearScoreTies(t *testing.T) {
	r, _, skeptic, referee := improveRun(t, 1)
	// Give referee its own answers map so the two judges can vote differently.
	refAnswers := map[string]func(string) (string, error){}
	for k, v := range referee.answers {
		refAnswers[k] = v
	}
	referee.answers = refAnswers
	var seenDiff, seenRepair atomic.Bool
	skeptic.answers["compare-drafts"] = func(prompt string) (string, error) {
		if strings.Contains(prompt, "SUMMARY OF DIFFERENCES") {
			seenDiff.Store(true)
		}
		if strings.Contains(prompt, "referee-upheld objections") {
			seenRepair.Store(true)
		}
		a := prompt[strings.Index(prompt, "VERSION A:"):strings.Index(prompt, "VERSION B:")]
		if strings.Contains(a, "repaired") {
			return `{"better":"A","score_a":9.0,"score_b":7.5,"reason":"Much stronger."}`, nil
		}
		return `{"better":"B","score_a":7.5,"score_b":9.0,"reason":"Much stronger."}`, nil
	}
	referee.answers["compare-drafts"] = func(prompt string) (string, error) {
		a := prompt[strings.Index(prompt, "VERSION A:"):strings.Index(prompt, "VERSION B:")]
		if strings.Contains(a, "repaired") {
			return `{"better":"B","score_a":7.9,"score_b":8.0,"reason":"Slight preference."}`, nil
		}
		return `{"better":"A","score_a":8.0,"score_b":7.9,"reason":"Slight preference."}`, nil
	}
	// Repair context check through improve():
	r.improve(context.Background(), startDraft(), time.Now())
	if !seenDiff.Load() || !seenRepair.Load() {
		t.Errorf("comparePrompt missing diff (%v) or repairContext (%v)", seenDiff.Load(), seenRepair.Load())
	}
	// Direct tieAdopts=false check: +1.5 vs -0.1 => mean delta +0.7 >= 0.25 => adopts!
	cand := startDraft()
	cand.Body += "\nrepaired line\n"
	adopted, _, err := r.compareDrafts(context.Background(), startDraft(), cand, false)
	if err != nil || !adopted {
		t.Errorf("clear score-margin tie should adopt: adopted=%v err=%v", adopted, err)
	}
}

func TestResumeDirCarriesLedgerAndIterationNumber(t *testing.T) {
	prev := t.TempDir()
	if err := os.WriteFile(filepath.Join(prev, "ledger.md"), []byte("[novelty, upheld] Prior finding.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prev, "iterations", "iteration-03"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, _, skeptic, referee := improveRun(t, 1)
	r.cfg.resumeDir = prev
	r.cfg.noRefine = true
	judgeBy("repaired", skeptic, referee)
	var skepticPrompt string
	origSkeptic := skeptic.answers["skeptic"]
	skeptic.answers["skeptic"] = func(p string) (string, error) { skepticPrompt = p; return origSkeptic(p) }
	referee.answers["skeptic"] = skeptic.answers["skeptic"]

	r.improve(context.Background(), startDraft(), time.Now())
	if !strings.Contains(skepticPrompt, "Prior finding.") {
		t.Errorf("resumed skeptic did not inherit ledger from -resume dir")
	}
	if len(r.iterations) != 1 || r.iterations[0].N != 4 {
		t.Errorf("expected iteration 4 from -resume, got %+v", r.iterations)
	}
}

func TestImproveStopsAfterConsecutiveFailedIterations(t *testing.T) {
	origBackoff := failedIterationBackoff
	failedIterationBackoff = 0
	t.Cleanup(func() { failedIterationBackoff = origBackoff })

	r, writer, skeptic, referee := improveRun(t, 0)
	r.cfg.duration = 10 * time.Minute
	fail := func(string) (string, error) { return "", errors.New("broken temp dir") }
	for _, a := range []*taskAgent{writer, skeptic, referee} {
		for _, task := range []string{"review", "discuss-draft", "decide-draft", "revise", "skeptic", "triage", "compare-drafts"} {
			a.answers[task] = fail
		}
	}

	r.improve(context.Background(), startDraft(), time.Now())
	if len(r.iterations) != maxFailedIterations {
		t.Fatalf("expected %d iterations before stopping, got %d", maxFailedIterations, len(r.iterations))
	}
}

func TestMkdirTempFallsBackWhenTMPDIRMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "deleted-tmpdir")
	t.Setenv("TMPDIR", missing)

	dir, err := mkdirTemp("panel-test-")
	if err != nil {
		t.Fatalf("mkdirTemp failed when TMPDIR was missing: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if !strings.HasPrefix(dir, "/tmp/") {
		t.Errorf("expected fallback under /tmp, got %s", dir)
	}
}
