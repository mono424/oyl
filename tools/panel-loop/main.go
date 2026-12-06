// panel-loop (formerly proposal-loop): Astra (gpt-6-astra via codex), Opus 5.5 and Fable 5.1
// (via claude) brainstorm, score and debate research ideas in loops, then write and revise a
// BioE 163/263 proposal for a given subject. With -paper it improves an existing LaTeX paper
// in its own folder instead, for Oyl (see paper.go and events.go).
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type config struct {
	changePath                         string
	noRefine                           bool
	format                             string
	convert                            bool
	subject, author, out, guidePath    string
	ideaPath                           string
	publishDir, boloCourse             string
	boloURL, boloKeyFile               string
	boloOverwrite                      bool
	figuresDir, drawer                 string
	figureAttempts                     int
	noFigures                          bool
	duration                           time.Duration
	maxIterations                      int
	fromDir, titleSuffix               string
	usageCeiling                       float64
	noBolo                             bool
	contextFiles                       []string
	rounds, minRounds, ideas, board    int
	discuss, revisions, words, retries int
	writer, effort                     string
	claudeBin, codexBin, antigravityBin          string
	opusModel, fableModel, astraModel, neonModel string
	brainstormers                                []string
	timeout                                      time.Duration
	web, dryRun                                  bool
	// CS 264 outline
	seedTex, seedBib string
	results          []string
	paperPages       int
	boloCourseSet    bool // -bolo-course was given: an outline is published only then
	ping             bool
	// Oyl paper mode
	paperDir, mainFile string
	template           string
	pages              int // -1: the format's page limit
	requirementsPath   string
	resumeDir          string
	panel, judges      []string
	events             bool
}

type JudgeEval struct {
	Scores    map[string]float64 `json:"scores"`
	Total     float64            `json:"total"`
	Strongest string             `json:"strongest_point"`
	FatalFlaw string             `json:"fatal_flaw"`
	Fix       string             `json:"fix"`
}

type Idea struct {
	ID           string                `json:"id"`
	Author       string                `json:"author"`
	Round        int                   `json:"round"`
	Title        string                `json:"title"`
	Pitch        string                `json:"pitch"`
	TargetSample string                `json:"target_and_sample"`
	Mechanism    string                `json:"mechanism"`
	Aims         []string              `json:"aims"`
	Readout      string                `json:"readout_and_quantification"`
	Controls     string                `json:"controls"`
	Innovation   string                `json:"innovation"`
	Feasibility  string                `json:"feasibility"`
	KeyRisk      string                `json:"key_risk"`
	Alternative  string                `json:"alternative"`
	BuildsOn     string                `json:"builds_on"`
	Judges       map[string]*JudgeEval `json:"judges,omitempty"`
	Mean         float64               `json:"mean"`
}

type Vote struct {
	Action    string   `json:"action"`
	FocusIDs  []string `json:"focus_ids"`
	Direction string   `json:"direction"`
	MustFix   []string `json:"must_fix"`
	Reason    string   `json:"reason"`
}

type Review struct {
	Verdict    string             `json:"verdict"`
	Scores     map[string]float64 `json:"scores"`
	MustFix    []string           `json:"must_fix"`
	NiceToHave []string           `json:"nice_to_have"`
	References []string           `json:"reference_concerns"`
}

func (rv *Review) mean() float64 {
	if len(rv.Scores) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range rv.Scores {
		s += v
	}
	return s / float64(len(rv.Scores))
}

type Run struct {
	cfg            config
	guide          string
	studentContext string
	idea           string // the student's fixed core idea, shown in every prompt
	changeRequest  string // what the student asked -change to do, shown to the judges
	out            string
	agents         map[string]Agent
	order          []string // discussion order

	mu            sync.Mutex
	calls         int
	callSuccesses int
	callFailures  int

	ideas          []*Idea
	direction      string
	lastAction     string
	lastTranscript string
	chosen         *Idea
	merge          []*Idea
	history        []string // summary lines
	render         figureRenderer
	measure        func(source string) (pageFill, error)
	openHoles      []string

	limits      *limitTracker
	ledger      []string // every objection so far, so the skeptic does not repeat itself
	iterations  []iterationRecord
	improving   bool // the best version on disk is only replaced by a win
	figureSeeds map[int]string
	draftCount  int
	article     *articleFormat
	results     *resultSet // -results: the only source of result numbers in an outline

	// Paper mode
	paper         *paperFiles
	workingBib    string          // active BibTeX base during revisions so new entries are never lost
	requirements  string          // -requirements: the student's binding requirements
	repairContext []string        // upheld objections being judged in repairBest
	written       map[string]bool // files of the paper this run wrote
	state         runState        // what -events reports
	lastCompare   [2]float64      // the judges' mean old and new score in the last comparison
}

func main() {
	ensureTempDir()
	cfg := parseFlags()
	if cfg.events {
		events = &emitter{w: os.Stdout}
	}
	r, err := newRun(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		events.failed(err.Error())
		os.Exit(1)
	}
	cfg = r.cfg // newRun settles the format, the word budget and, for an outline, publishing
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.ping {
		if !r.ping(ctx) {
			os.Exit(1)
		}
		return
	}
	if cfg.publishDir != "" || cfg.figuresDir != "" {
		d, err := loadDraft(r.out)
		if err != nil {
			r.fail(err)
		}
		if cfg.figuresDir != "" {
			d = r.restoreFigures(d, r.out)
			if cfg.changePath != "" {
				if d, err = r.applyChange(ctx, d); err != nil {
					r.fail(err)
				}
			}
			d = r.drawFigures(ctx, r.fitAndKeep(ctx, d))
			if r.format().Outline && cfg.noBolo {
				if err := d.save(r.out); err != nil {
					r.fail(err)
				}
				fmt.Println(filepath.Join(r.out, "proposal.tex"))
				return
			}
			// This run may be replacing validated pictures in a published document.
			if left := findFigures(d.Body); len(left) > 0 {
				r.fail(fmt.Errorf("%d figures did not pass, so nothing was published; -publish %s would publish them as placeholders", len(left), r.out))
			}
		}
		link, err := r.publish(ctx, d)
		if err != nil {
			r.fail(err)
		}
		fmt.Println(link)
		return
	}

	start := time.Now()
	if cfg.paperDir != "" {
		// Oyl shows the run at once; reading usage first can take a few seconds.
		r.state.started = start
		r.phase("Prepare")
	}
	r.startLimits(ctx, start)
	if cfg.paperDir != "" {
		r.paperMain(ctx, start)
		if !cfg.events {
			fmt.Println(r.paper.Main)
		}
		return
	}
	var old, final *Draft
	if cfg.fromDir != "" {
		loaded, err := loadDraft(cfg.fromDir)
		if err != nil {
			r.fail(err)
		}
		if r.cfg.subject == "" {
			r.cfg.subject = loaded.Title
		}
		r.logf("starting from %s: %s", cfg.fromDir, loaded.Title)
		old = loaded
		if cfg.convert {
			converted, err := r.convert(ctx, loaded)
			if err != nil {
				r.fail(err)
			}
			final = converted
		} else {
			final = r.restoreFigures(loaded, cfg.fromDir)
		}
	} else if cfg.seedTex != "" {
		seed, err := loadSeedTex(cfg.seedTex, cfg.seedBib)
		if err != nil {
			r.fail(err)
		}
		seed.Author = cfg.author
		if r.cfg.subject == "" {
			r.cfg.subject = seed.Title
		}
		r.logf("starting from the outline %s: %s (%d words)", cfg.seedTex, seed.Title, texWords(seed.Body))
		r.logf("panel: %s | writer: %s | output: %s", r.panelLabels(), cfg.writer, r.out)
		written, err := r.writeFromSeed(ctx, seed)
		if err != nil {
			r.fail(err)
		}
		old, final = seed, written
	} else {
		r.logf("subject: %s", cfg.subject)
		r.logf("panel: %s | writer: %s | output: %s", r.panelLabels(), cfg.writer, r.out)
		if err := r.ideate(ctx); err != nil {
			r.fail(err)
		}
		written, err := r.writeAndRevise(ctx)
		if err != nil {
			r.fail(err)
		}
		old, final = written, written
	}
	if cfg.duration > 0 || cfg.maxIterations > 0 {
		final = r.improve(ctx, final, start)
	}
	final = r.fitAndKeep(ctx, final)
	if !cfg.noFigures {
		final = r.drawFigures(ctx, final)
	} else if r.format().Outline {
		final = r.putBackSeedPictures(final)
	}
	r.writeComparison(old, final)
	r.logf("usage at the end: %s", r.limits.summary())
	r.writeSummary(final)
	r.logf("panel finished in %s", time.Since(start).Round(time.Second))
	if cfg.noBolo {
		r.say(filepath.Join(r.out, "proposal.tex"))
		return
	}
	link, err := r.publish(ctx, final)
	if err != nil {
		r.logf("the proposal is saved; retry publishing with: -publish %s", r.out)
		r.fail(err)
	}
	r.say(link)
}

// say prints the run's result on stdout, or with -events ends the stream with it.
func (r *Run) say(result string) {
	if events != nil {
		events.done(true, result)
		return
	}
	fmt.Println(result)
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func parseFlags() config {
	var c config
	var ctxFiles listFlag
	var brain, panel, judges string
	flag.StringVar(&c.subject, "subject", "", "proposal subject (or pass it as the positional argument)")
	flag.Var(&ctxFiles, "context", "file with extra notes, e.g. professor feedback (repeatable)")
	flag.StringVar(&c.author, "author", "Student Name", "author line of the proposal")
	flag.StringVar(&c.out, "out", "", "output directory (default runs/<time>-<subject>)")
	flag.StringVar(&c.guidePath, "guide", "", "override the embedded course guide with this file")
	flag.StringVar(&c.ideaPath, "idea", "", "file with your own idea: the panel develops it instead of exploring unrelated ones")
	flag.IntVar(&c.rounds, "rounds", 3, "maximum brainstorm/evaluate/discuss rounds")
	flag.IntVar(&c.minRounds, "min-rounds", 2, "rounds before the panel may vote to write")
	flag.IntVar(&c.ideas, "ideas", 3, "ideas per brainstormer per round")
	flag.IntVar(&c.board, "board", 5, "ideas shown on the leaderboard during discussion")
	flag.IntVar(&c.discuss, "discuss", 1, "discussion passes per decision (each panelist speaks once per pass)")
	flag.IntVar(&c.revisions, "revisions", 2, "maximum revisions of the written proposal")
	flag.StringVar(&c.format, "format", formatNewsViews, "what to write: news-views (the course's midterm article), two-page (a grant-style proposal) or "+formatCS264+" (a CS 264 final-paper outline, never prose)")
	flag.BoolVar(&c.convert, "convert", false, "with -from: first rewrite that text in -format, for example a two-page proposal as a News & Views article")
	flag.IntVar(&c.words, "words", 0, "body word budget (default: the format's, 2000 for news-views and 950 for two-page)")
	flag.StringVar(&c.writer, "writer", "opus", "panelist who writes the proposal: astra, opus or fable")
	flag.StringVar(&brain, "brainstormers", "astra,opus", "panelists who brainstorm (all three always judge and discuss)")
	flag.StringVar(&c.effort, "effort", "high", "reasoning effort for all models")
	flag.StringVar(&c.claudeBin, "claude", "", "path to the claude CLI (default: ~/.local/bin/claude, then PATH)")
	flag.StringVar(&c.codexBin, "codex", "", "path to the codex CLI (default: PATH, then ~/.t3/tools/codex)")
	flag.StringVar(&c.antigravityBin, "antigravity", "", "path to the antigravity/agy CLI (default: PATH, ~/.local/bin/agy, then ~/.t3/tools/antigravity-acp)")
	flag.StringVar(&c.opusModel, "opus-model", "claude-opus-5-5", "model id for Opus")
	flag.StringVar(&c.fableModel, "fable-model", "claude-fable-5-1", "model id for Fable")
	flag.StringVar(&c.astraModel, "astra-model", "gpt-6-astra", "model id for Astra")
	flag.StringVar(&c.neonModel, "neon-model", "gemini-4-neon", "model id for Neon (Antigravity)")
	flag.DurationVar(&c.timeout, "timeout", 20*time.Minute, "timeout per model call")
	flag.IntVar(&c.retries, "retries", 2, "retries per failed model call")
	flag.BoolVar(&c.web, "web", true, "allow web search while writing and reviewing (reference checks)")
	flag.BoolVar(&c.dryRun, "dry-run", false, "use canned offline responses to test the loop")
	flag.StringVar(&c.boloCourse, "bolo-course", "course:k85cb5abe95114883920a5193ff5e3db7", "TalkToBolo course that receives the final LaTeX document")
	flag.StringVar(&c.boloURL, "bolo-url", defaultBoloURL, "TalkToBolo MCP server")
	flag.StringVar(&c.boloKeyFile, "bolo-key-file", defaultBoloKeyFile(), "file with your TalkToBolo API key (or set TALKTOBOLO_API_KEY)")
	flag.BoolVar(&c.boloOverwrite, "bolo-overwrite", false, "replace the document even if it was edited in the app")
	flag.BoolVar(&c.noBolo, "no-bolo", false, "stop at proposal.tex instead of publishing to TalkToBolo")
	flag.StringVar(&c.publishDir, "publish", "", "skip the panel: publish the proposal in this run directory to TalkToBolo")
	flag.DurationVar(&c.duration, "duration", 0, "keep improving the proposal for this long, for example 4h or 6h")
	flag.BoolVar(&c.noRefine, "no-refine", false, "in long runs, skip the panel's review and revision: each iteration is skeptic, referee, repair and judges")
	flag.IntVar(&c.maxIterations, "iterations", 0, "stop improving after this many iterations (0: only -duration decides)")
	flag.StringVar(&c.fromDir, "from", "", "start from the proposal in this run directory instead of from a new idea")
	flag.StringVar(&c.titleSuffix, "title-suffix", "", "added to the document title in TalkToBolo, for example \" (v2)\"")
	flag.Float64Var(&c.usageCeiling, "usage-ceiling", 90, "wait when a provider's usage window is at this percentage, until it resets")
	flag.StringVar(&c.changePath, "change", "", "with -figures: first have the writer make the change this file asks for, and the judges check it")
	flag.StringVar(&c.figuresDir, "figures", "", "skip the panel: draw and validate the figures of this run, then publish it")
	flag.BoolVar(&c.noFigures, "no-figures", false, "leave figure placeholders undrawn")
	flag.StringVar(&c.drawer, "drawer", "opus", "panelist who draws figures: astra, opus or fable (the other two validate)")
	flag.IntVar(&c.figureAttempts, "figure-attempts", 4, "attempts per figure before it stays a placeholder")
	var results listFlag
	flag.StringVar(&c.seedTex, "seed-tex", "", "start from this LaTeX outline (e.g. the CS 264 midterm outline) instead of brainstorming; its BibTeX is read from -seed-bib, its \\bibliography or references.bib beside it")
	flag.StringVar(&c.seedBib, "seed-bib", "", "BibTeX file for -seed-tex")
	flag.Var(&results, "results", "with -format "+formatCS264+": a results file or directory (repeatable); the only source of result numbers and plots")
	flag.IntVar(&c.paperPages, "paper-pages", defaultPaperPages, "with -format "+formatCS264+": page limit of the final paper the outline plans, excluding references (assumed: the real one is on bCourses)")
	flag.BoolVar(&c.ping, "ping", false, "ask each panelist for one short sentence, to check that the CLIs and models work, and exit")
	flag.StringVar(&c.paperDir, "paper", "", "paper mode, for Oyl: improve the LaTeX paper in this folder in place (implies -no-bolo and -no-figures; needs -duration or -iterations)")
	flag.StringVar(&c.mainFile, "main", "", "with -paper: the main .tex file, relative to -paper or absolute (default main.tex, else the only .tex with \\documentclass)")
	flag.StringVar(&c.template, "template", "keep", "with -paper: the document class: "+strings.Join(templateNames, ", ")+" (keep: the paper's own preamble)")
	flag.IntVar(&c.pages, "pages", -1, "with -paper: page limit excluding references, 0 for none (default: the format's, 10 for cs264-paper)")
	flag.StringVar(&c.requirementsPath, "requirements", "", "file with the student's requirements (venue, form, focus, ...): binding in every writing, review and judging prompt")
	flag.StringVar(&c.resumeDir, "resume", "", "with -paper: seed ledger, lens rotation and unfixed holes from a previous run directory")
	flag.StringVar(&panel, "panel", "astra,opus,fable", "panelists who take part, at least two")
	flag.StringVar(&judges, "judges", "", "panelists who compare versions, 1 to 3 (default: the panel without the writer)")
	flag.BoolVar(&c.events, "events", false, "machine-readable JSON lines on stdout (log, note, progress, file_changed, done, failed); the human log stays on stderr")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: panel-loop [flags] \"subject\"\n       panel-loop -paper DIR -duration 2h [flags]\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "bolo-course" {
			c.boloCourseSet = true
		}
	})
	if c.subject == "" {
		c.subject = strings.TrimSpace(strings.Join(flag.Args(), " "))
	}
	if c.publishDir != "" {
		c.out = c.publishDir
	} else if c.figuresDir != "" {
		c.out = c.figuresDir
	} else if c.ping {
		if c.out == "" {
			c.out = filepath.Join(os.TempDir(), "proposal-loop-ping")
		}
	} else if c.subject == "" && c.fromDir == "" && c.seedTex == "" && c.paperDir == "" {
		flag.Usage()
		os.Exit(2)
	}
	c.contextFiles = ctxFiles
	c.results = results
	c.panel, c.judges = splitList(panel), splitList(judges)
	if c.paperDir != "" {
		c.noBolo, c.noFigures = true, true
	}
	for _, b := range strings.Split(brain, ",") {
		if b = strings.TrimSpace(b); b != "" {
			c.brainstormers = append(c.brainstormers, b)
		}
	}
	if c.claudeBin == "" {
		c.claudeBin = findClaude()
	}
	if c.codexBin == "" {
		c.codexBin = findCodex()
	}
	if c.antigravityBin == "" {
		c.antigravityBin = findAntigravity()
	}
	if c.minRounds > c.rounds {
		c.minRounds = c.rounds
	}
	return c
}

// splitList reads a comma-separated flag.
func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func newRun(cfg config) (*Run, error) {
	// A CS 264 outline on disk stays one, whatever -format says.
	if !cfg.convert {
		for _, dir := range []string{cfg.publishDir, cfg.figuresDir, cfg.fromDir} {
			if dir != "" && savedFormat(dir) == formatCS264 {
				cfg.format = formatCS264
			}
		}
	}
	article, ok := formats[cfg.format]
	if !ok {
		return nil, fmt.Errorf("unknown format %q (use news-views, two-page, %s, %s or %s)", cfg.format, formatCS264, formatPaper, formatCS264Paper)
	}
	if err := checkPaperMode(&cfg, article); err != nil {
		return nil, err
	}
	// A copy, so paper mode can set its page limit and line metrics.
	own := *article
	article = &own
	if article.Paper && cfg.pages >= 0 {
		article.Pages = cfg.pages
	}
	if article.Paper {
		if article.Pages > 0 {
			article.Length = fmt.Sprintf("at most %d pages excluding references", article.Pages)
			article.PageLimit = fmt.Sprintf("%d pages excluding references", article.Pages)
		} else {
			article.Length, article.PageLimit = "a length that suits the venue", "a length that suits the venue"
		}
	}
	if cfg.seedTex != "" && !article.Outline {
		return nil, fmt.Errorf("-seed-tex starts from an outline: use it with -format %s", formatCS264)
	}
	if article.Outline && !cfg.boloCourseSet {
		// The default course is the BioE one: an outline goes to TalkToBolo only when asked.
		cfg.noBolo = true
	}
	if cfg.words == 0 {
		cfg.words = article.Words
	}
	rubric, maxFigureWidthCM, maxFigureHeightCM = article.Rubric, article.FigureWidthCM, article.FigureHeightCM
	r := &Run{cfg: cfg, article: article, order: cfg.panel, written: map[string]bool{}}
	if article.Outline || article.Paper {
		r.results = loadResults(cfg.results)
		outlineGraphicsPaths = r.results.Roots
	}
	if cfg.guidePath != "" {
		b, err := os.ReadFile(cfg.guidePath)
		if err != nil {
			return nil, err
		}
		r.guide = string(b)
	} else {
		guide, err := article.guideText()
		if err != nil {
			return nil, err
		}
		r.guide = guide
	}
	var notes []string
	for _, f := range cfg.contextFiles {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		notes = append(notes, fmt.Sprintf("--- %s ---\n%s", filepath.Base(f), strings.TrimSpace(string(b))))
	}
	r.studentContext = strings.Join(notes, "\n\n")
	if cfg.requirementsPath != "" {
		b, err := os.ReadFile(cfg.requirementsPath)
		if err != nil {
			return nil, err
		}
		r.requirements = strings.TrimSpace(string(b))
	}
	if cfg.ideaPath != "" {
		b, err := os.ReadFile(cfg.ideaPath)
		if err != nil {
			return nil, err
		}
		r.idea = strings.TrimSpace(string(b))
	}

	if cfg.dryRun {
		r.agents = map[string]Agent{
			"astra": &FakeAgent{key: "astra", display: "Astra"},
			"opus":  &FakeAgent{key: "opus", display: "Opus"},
			"fable": &FakeAgent{key: "fable", display: "Fable"},
			"neon":  &FakeAgent{key: "neon", display: "Neon"},
		}
	} else {
		limits := newLimitTracker(cfg.usageCeiling, r.logf)
		limits.freeRead[providerOpenAI] = true
		limits.onWait = func(p provider, until time.Time, _ string) {
			if until.IsZero() {
				r.setWaiting("")
			} else {
				r.setWaiting(fmt.Sprintf("%s until %s", p, until.Format("15:04")))
			}
		}
		r.limits = limits
		r.agents = map[string]Agent{
			"astra": &CodexAgent{key: "astra", display: "Astra", bin: cfg.codexBin, model: cfg.astraModel, effort: cfg.effort, system: article.System, limits: limits},
			"opus":  &ClaudeAgent{key: "opus", display: "Opus", bin: cfg.claudeBin, model: cfg.opusModel, effort: cfg.effort, system: article.System, limits: limits},
			"fable": &ClaudeAgent{key: "fable", display: "Fable", bin: cfg.claudeBin, model: cfg.fableModel, effort: cfg.effort, system: article.System, limits: limits},
			"neon":  &AntigravityAgent{key: "neon", display: "Neon", bin: cfg.antigravityBin, model: cfg.neonModel, effort: cfg.effort, system: article.System, limits: limits},
		}
		// Codex answers for free. Claude only reports with a call, so a reading costs a word from the smallest model.
		limits.read[providerOpenAI] = func(ctx context.Context) error {
			c, err := readCodexLimits(ctx, cfg.codexBin)
			if err != nil {
				return err
			}
			windows, refused := codexWindows(c)
			limits.observe(providerOpenAI, windows)
			if !refused.IsZero() {
				limits.markLimited(providerOpenAI, refused)
			}
			return nil
		}
		probe := &ClaudeAgent{key: "probe", display: "Probe", bin: cfg.claudeBin, model: "claude-haiku-5-5", effort: "low", limits: limits}
		limits.read[providerAnthropic] = func(ctx context.Context) error {
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			_, err := probe.Ask(cctx, "Reply with exactly: OK", false)
			return err
		}
	}
	r.render = retryRender(r.renderTikz)
	if cfg.dryRun {
		r.render = fakeRender
	}
	for _, k := range append([]string{cfg.writer, cfg.drawer}, cfg.brainstormers...) {
		if _, ok := r.agents[k]; !ok {
			return nil, fmt.Errorf("unknown panelist %q (use astra, opus, fable or neon)", k)
		}
	}
	if err := r.checkPanel(); err != nil {
		return nil, err
	}

	r.out = cfg.out
	if r.out == "" && cfg.paperDir != "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			cache = os.TempDir()
		}
		r.out = filepath.Join(cache, "panel-loop", "runs", time.Now().Format("20060102-150405")+"-"+slug(filepath.Base(cfg.paperDir)))
	}
	if cfg.paperDir != "" {
		if inside(r.out, cfg.paperDir) {
			return nil, fmt.Errorf("-out %s is inside the paper folder: run files go elsewhere", r.out)
		}
	}
	if r.out == "" {
		name := cfg.subject
		if name == "" && cfg.seedTex != "" {
			name = strings.TrimSuffix(filepath.Base(cfg.seedTex), filepath.Ext(cfg.seedTex))
		}
		r.out = filepath.Join("runs", time.Now().Format("20060102-150405")+"-"+slug(name))
	}
	if article.Outline || article.Key == formatCS264Paper {
		r.logf("format: %s; results: %d files (%d figures); publishing: %v", article.Name, len(r.results.Files), len(r.results.figures()), map[bool]string{true: "no (TalkToBolo only with an explicit -bolo-course)", false: cfg.boloCourse}[cfg.noBolo])
		for _, m := range r.results.Missing {
			r.logf("    results path %s does not exist yet: every result stays a \\todo{}", m)
		}
	}
	for _, d := range []string{"log", "rounds", "drafts"} {
		if err := os.MkdirAll(filepath.Join(r.out, d), 0o755); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// ---------- ideation loop ----------

func (r *Run) ideate(ctx context.Context) error {
	for round := 1; round <= r.cfg.rounds; round++ {
		r.logf("round %d/%d: brainstorm (%s)", round, r.cfg.rounds, strings.Join(r.cfg.brainstormers, ", "))
		batch, err := r.brainstorm(ctx, round)
		if err != nil {
			return err
		}
		r.logf("round %d: %d ideas -> evaluate (astra, opus, fable)", round, len(batch))
		if err := r.evaluate(ctx, round, batch); err != nil {
			return err
		}
		r.saveIdeas()
		for k, i := range r.ranked(3) {
			r.logf("    #%d %.2f [%s] %s", k+1, i.Mean, i.ID, i.Title)
		}

		r.logf("round %d: panel discussion", round)
		transcript, err := r.discussion(ctx, func(a Agent, t string) string { return r.discussPrompt(a, round, t) })
		if err != nil {
			return err
		}
		r.lastTranscript = transcript

		votes, err := r.collectVotes(ctx, "decide", func(a Agent) string { return r.decidePrompt(a, round, transcript) })
		if err != nil {
			return err
		}
		action, focus, direction := r.tally(votes, round)
		r.saveRound(round, transcript, votes, action)
		r.history = append(r.history, fmt.Sprintf("Round %d: %d new ideas; panel voted %s (focus: %s).", round, len(batch), action, strings.Join(focus, ", ")))
		r.logf("round %d: decision = %s, focus = %s", round, action, strings.Join(focus, ", "))

		r.lastAction, r.direction = action, direction
		if action == "write" {
			r.pick(focus)
			return nil
		}
	}
	return fmt.Errorf("ideation ended without a decision") // unreachable: tally forces write on the last round
}

func (r *Run) brainstorm(ctx context.Context, round int) ([]*Idea, error) {
	type res struct {
		key   string
		ideas []*Idea
		err   error
	}
	results := make([]res, len(r.cfg.brainstormers))
	var wg sync.WaitGroup
	for n, key := range r.cfg.brainstormers {
		wg.Add(1)
		go func(n int, a Agent) {
			defer wg.Done()
			var parsed struct {
				Ideas []*Idea `json:"ideas"`
			}
			err := r.askJSON(ctx, a, "brainstorm", r.brainstormPrompt(a, round), false, &parsed)
			results[n] = res{a.Name(), parsed.Ideas, err}
		}(n, r.agents[key])
	}
	wg.Wait()

	var batch []*Idea
	for _, rs := range results {
		if rs.err != nil {
			r.logf("    warning: %s brainstorm failed: %v", rs.key, firstLine(rs.err.Error()))
			continue
		}
		for k, i := range rs.ideas {
			if strings.TrimSpace(i.Title) == "" {
				continue
			}
			i.ID = fmt.Sprintf("R%d-%c%d", round, strings.ToUpper(rs.key)[0], k+1)
			i.Author, i.Round, i.Judges = rs.key, round, map[string]*JudgeEval{}
			batch = append(batch, i)
		}
	}
	if len(batch) == 0 {
		return nil, fmt.Errorf("round %d: no brainstormer produced ideas", round)
	}
	r.ideas = append(r.ideas, batch...)
	return batch, nil
}

func (r *Run) evaluate(ctx context.Context, round int, batch []*Idea) error {
	byID := map[string]*Idea{}
	for _, i := range batch {
		byID[i.ID] = i
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for _, key := range r.order {
		wg.Add(1)
		go func(a Agent) {
			defer wg.Done()
			var parsed struct {
				Evaluations []struct {
					ID string `json:"id"`
					JudgeEval
				} `json:"evaluations"`
			}
			if err := r.askJSON(ctx, a, "evaluate", r.evaluatePrompt(a, round, batch), false, &parsed); err != nil {
				r.logf("    warning: %s evaluation failed: %v", a.Name(), firstLine(err.Error()))
				return
			}
			mu.Lock()
			defer mu.Unlock()
			ok++
			for _, e := range parsed.Evaluations {
				idea := byID[strings.TrimSpace(e.ID)]
				if idea == nil {
					continue
				}
				ev := e.JudgeEval
				ev.Total = weighted(ev.Scores)
				idea.Judges[a.Name()] = &ev
			}
		}(r.agents[key])
	}
	wg.Wait()
	if ok == 0 {
		return fmt.Errorf("round %d: every evaluation failed", round)
	}
	for _, i := range batch {
		i.Mean = meanExcludingSelf(i)
	}
	return nil
}

func weighted(scores map[string]float64) float64 {
	total, wsum := 0.0, 0.0
	for _, c := range rubric {
		if v, ok := scores[c.Key]; ok {
			total += c.Weight * clamp(v, 0, 10)
			wsum += c.Weight
		}
	}
	if wsum == 0 {
		return 0
	}
	return total / wsum
}

// meanExcludingSelf drops the author's score on its own idea to avoid self-preference.
func meanExcludingSelf(i *Idea) float64 {
	sum, n := 0.0, 0
	for judge, e := range i.Judges {
		if judge == i.Author && len(i.Judges) > 1 {
			continue
		}
		sum += e.Total
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// isStopError reports whether an error should halt the loop immediately (out of time or cancelled).
func isStopError(err error) bool {
	return err != nil && (errors.Is(err, errOutOfTime) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

// discussion runs r.cfg.discuss passes; each panelist sees everything said before.
func (r *Run) discussion(ctx context.Context, prompt func(Agent, string) string) (string, error) {
	var transcript strings.Builder
	for pass := 0; pass < r.cfg.discuss; pass++ {
		for _, key := range r.order {
			if err := ctx.Err(); err != nil {
				return strings.TrimSpace(transcript.String()), err
			}
			a := r.agents[key]
			out, err := r.ask(ctx, a, "discuss", prompt(a, transcript.String()), false)
			if err != nil {
				if isStopError(err) {
					return strings.TrimSpace(transcript.String()), err
				}
				r.logf("    warning: %s skipped the discussion: %v", key, firstLine(err.Error()))
				continue
			}
			fmt.Fprintf(&transcript, "%s: %s\n\n", a.Label(), strings.TrimSpace(out))
		}
	}
	return strings.TrimSpace(transcript.String()), nil
}

func (r *Run) collectVotes(ctx context.Context, task string, prompt func(Agent) string) (map[string]*Vote, error) {
	if err := ctx.Err(); err != nil {
		return map[string]*Vote{}, err
	}
	votes := map[string]*Vote{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var stopErr error
	for _, key := range r.order {
		wg.Add(1)
		go func(a Agent) {
			defer wg.Done()
			var v Vote
			if err := r.askJSON(ctx, a, task, prompt(a), false, &v); err != nil {
				if isStopError(err) {
					mu.Lock()
					if stopErr == nil {
						stopErr = err
					}
					mu.Unlock()
					return
				}
				r.logf("    warning: %s did not vote: %v", a.Name(), firstLine(err.Error()))
				return
			}
			v.Action = strings.ToLower(strings.TrimSpace(v.Action))
			mu.Lock()
			votes[a.Name()] = &v
			mu.Unlock()
		}(r.agents[key])
	}
	wg.Wait()
	if stopErr != nil {
		return votes, stopErr
	}
	return votes, ctx.Err()
}

// tally picks the majority action (ties -> refine), forcing "write" on the last round
// and forbidding it before min-rounds. Focus ids are ranked by votes, then by score.
func (r *Run) tally(votes map[string]*Vote, round int) (string, []string, string) {
	counts := map[string]int{}
	points := map[string]float64{}
	for _, v := range votes {
		counts[v.Action]++
		for k, id := range v.FocusIDs {
			if r.find(id) != nil {
				points[strings.TrimSpace(id)] += 1 / float64(k+1)
			}
		}
	}
	action := "refine"
	for _, a := range []string{"write", "explore", "refine"} {
		if counts[a]*2 > len(votes) {
			action = a
		}
	}
	if action == "write" && round < r.cfg.minRounds {
		action = "refine"
	}
	if round == r.cfg.rounds {
		action = "write"
	}

	focus := make([]string, 0, len(points))
	for id := range points {
		focus = append(focus, id)
	}
	sort.Slice(focus, func(a, b int) bool {
		if points[focus[a]] != points[focus[b]] {
			return points[focus[a]] > points[focus[b]]
		}
		return r.find(focus[a]).Mean > r.find(focus[b]).Mean
	})
	if len(focus) == 0 {
		for _, i := range r.ranked(2) {
			focus = append(focus, i.ID)
		}
	}

	var dir strings.Builder
	fmt.Fprintf(&dir, "Focus ideas (by votes): %s.\n", strings.Join(focus, ", "))
	for _, key := range r.order {
		if v := votes[key]; v != nil {
			fmt.Fprintf(&dir, "%s (voted %s): %s\n", r.agents[key].Label(), v.Action, strings.TrimSpace(v.Direction))
		}
	}
	return action, focus, dir.String()
}

func (r *Run) pick(focus []string) {
	for _, id := range focus {
		if i := r.find(id); i != nil {
			if r.chosen == nil {
				r.chosen = i
			} else if len(r.merge) < 2 {
				r.merge = append(r.merge, i)
			}
		}
	}
	if r.chosen == nil {
		r.chosen = r.ranked(1)[0]
	}
	r.logf("chosen idea: [%s] %s (%.2f)", r.chosen.ID, r.chosen.Title, r.chosen.Mean)
}

// ---------- writing loop ----------

func (r *Run) writeAndRevise(ctx context.Context) (*Draft, error) {
	writer := r.agents[r.cfg.writer]
	r.logf("writing: %s drafts the proposal", writer.Label())
	first, err := r.askDraft(ctx, writer, "write", r.writePrompt(writer), r.cfg.web)
	if err != nil {
		return nil, err
	}
	draft, _, err := r.reviewLoop(ctx, writer, r.prepare(ctx, writer, first))
	if errors.Is(err, errOutOfTime) {
		return draft, nil
	}
	return draft, err
}

// reviewLoop has the panel review and revise a draft until it accepts or the
// revisions run out. It returns the last draft and whether the panel accepted it.
func (r *Run) reviewLoop(ctx context.Context, writer Agent, draft *Draft) (*Draft, bool, error) {
	for rev := 0; ; rev++ {
		if err := ctx.Err(); err != nil {
			return draft, false, err
		}
		words := texWords(draft.Body)
		r.draftCount++
		number := r.draftCount
		r.saveDraft(number, draft)
		// In the improve loop, compareDrafts judges the final revised draft directly,
		// so running a full review/discuss/vote cycle after the last revision is wasted work.
		if r.improving && rev >= r.cfg.revisions && rev > 0 {
			r.logf("draft %d: %d body words -> revision limit reached, sending to judges", number, words)
			return draft, false, nil
		}
		r.logf("draft %d: %d body words (budget %d) -> review", number, words, r.cfg.words)
		r.phase("Review")

		reviews, err := r.reviews(ctx, draft.text(), words)
		if err != nil {
			return draft, false, err
		}
		transcript, err := r.discussion(ctx, func(a Agent, t string) string {
			return r.draftDiscussPrompt(a, draft.text(), words, reviews, t, rev)
		})
		if err != nil {
			return draft, false, err
		}
		votes, err := r.collectVotes(ctx, "decide-draft", func(a Agent) string {
			return r.draftDecidePrompt(a, words, reviews, transcript)
		})
		if err != nil {
			return draft, false, err
		}

		accepts := 0
		var mustFix []string
		for _, key := range r.order {
			if v := votes[key]; v != nil {
				if v.Action == "accept" {
					accepts++
				}
				mustFix = append(mustFix, v.MustFix...)
			}
		}
		tooLong := r.cfg.words > 0 && float64(words) > float64(r.cfg.words)*1.1
		tooShort := r.cfg.words > 0 && float64(words) < float64(r.cfg.words)*r.format().MinWords
		if tooLong {
			mustFix = append(mustFix, fmt.Sprintf("Cut the body from %d to about %d words; it must fit %s.", words, r.cfg.words, r.format().PageLimit))
		}
		if tooShort {
			mustFix = append(mustFix, fmt.Sprintf("Expand the body from %d to about %d words; %s", words, r.cfg.words, r.format().Expand))
		}
		wrongKind := r.formatProblems(draft)
		mustFix = append(mustFix, wrongKind...)
		accepted := accepts*2 > len(votes) && !tooLong && !tooShort && len(wrongKind) == 0
		r.saveDraftRound(number, reviews, transcript, votes, accepted)
		r.history = append(r.history, fmt.Sprintf("Draft %d: %d words; %d/%d panelists accepted.", number, words, accepts, len(votes)))
		lengthNote := ""
		if tooLong || tooShort {
			lengthNote = " (length out of range)"
		}
		r.logf("draft %d: %d/%d accept%s", number, accepts, len(votes), lengthNote)

		if accepted || rev >= r.cfg.revisions {
			if !accepted {
				r.logf("revision limit reached; keeping draft %d", number)
			}
			return draft, accepted, nil
		}
		mustFix = dedupe(mustFix)
		r.logf("revision %d: %s applies %d required changes", rev+1, writer.Name(), len(mustFix))
		revised, err := r.askDraft(ctx, writer, "revise", r.revisePrompt(writer, draft.text(), words, reviews, mustFix, transcript), r.cfg.web)
		if err != nil {
			r.logf("    warning: revision failed, keeping previous draft: %v", firstLine(err.Error()))
			return draft, false, err
		}
		if revised.Bib != "" {
			r.workingBib = revised.Bib
		}
		draft = r.prepare(ctx, writer, revised)
	}
}

// askDraft asks for a draft, and once more if the reply cannot be read as one.
func (r *Run) askDraft(ctx context.Context, a Agent, task, prompt string, web bool) (*Draft, error) {
	out, err := r.ask(ctx, a, task, prompt, web)
	if err != nil {
		return nil, err
	}
	d, err := r.parseReply(out)
	if err == nil {
		d.Author = r.cfg.author
		return d, nil
	}
	r.logf("    %s %s: %v, asking again", a.Name(), task, err)
	out, err = r.ask(ctx, a, task+"-retry", prompt+"\n\nIMPORTANT: your previous reply could not be read. Follow the reply format exactly.", web)
	if err != nil {
		return nil, err
	}
	if d, err = r.parseReply(out); err != nil {
		return nil, err
	}
	d.Author = r.cfg.author
	return d, nil
}

// convert rewrites a text of another kind in this run's format. Its pictures don't carry over.
func (r *Run) convert(ctx context.Context, from *Draft) (*Draft, error) {
	writer := r.agents[r.cfg.writer]
	source := *from
	source.Body = figureBlockRe.ReplaceAllString(from.Body, "[a figure stood here]")
	r.logf("convert: %s rewrites it as a %s", writer.Name(), r.format().Name)
	d, err := r.askDraft(ctx, writer, "convert", r.convertPrompt(writer, &source), r.cfg.web)
	if err != nil {
		return nil, fmt.Errorf("converting: %w", err)
	}
	d = r.prepare(ctx, writer, d)
	r.logf("convert: %d body words, %.0f%% on the extension, %d figures: %s", texWords(d.Body), extensionShare(d.Body)*100, len(findFigures(d.Body)), d.Title)
	for _, problem := range r.formatProblems(d) {
		r.logf("    still wrong: %s", problem)
	}
	return d, d.save(r.out)
}

// prepare gets a fresh draft ready before review calls are spent on it: it cuts
// an overlong one and repairs LaTeX that would render wrongly.
func (r *Run) prepare(ctx context.Context, writer Agent, d *Draft) *Draft {
	for pass := 1; pass <= 3; pass++ {
		if ctx.Err() != nil {
			break
		}
		words := texWords(d.Body)
		issues := append(r.draftIssues(d), r.formatProblems(d)...)
		tooLong := r.cfg.words > 0 && float64(words) > float64(r.cfg.words)*1.1
		if !tooLong && len(issues) == 0 {
			break
		}
		var task, prompt string
		if len(issues) > 0 {
			r.logf("repair %d: %d LaTeX problems", pass, len(issues))
			task, prompt = "repair", r.repairPrompt(writer, d.text(), issues)
		} else {
			r.logf("condense %d: %d body words, budget %d", pass, words, r.cfg.words)
			task, prompt = "condense", r.condensePrompt(writer, d.text(), words)
		}
		next, err := r.askDraft(ctx, writer, task, prompt, false)
		if err != nil {
			r.logf("    warning: %s failed: %v", task, firstLine(err.Error()))
			break
		}
		if next.Bib != "" {
			r.workingBib = next.Bib
		}
		d = next
	}
	return d
}

const fitPasses = 4

// reservedFigures stands a blank box in for each figure still to draw, at the height the drawer may use.
func reservedFigures(d *Draft, cm float64) *Draft {
	out := d
	figs := findFigures(d.Body)
	for i := len(figs) - 1; i >= 0; i-- {
		out = placeFigure(out, figs[i], fmt.Sprintf(`\rule{0pt}{%.1fcm}`, cm))
	}
	return out
}

var appendixRe = regexp.MustCompile(`(?s)\\appendix\b.*`)

// measureDraft compiles the draft with room for its figures, and for the reference list if that counts.
func (r *Run) measureDraft(d *Draft) (pageFill, error) {
	f := r.format()
	roomy := *reservedFigures(d, f.ReserveCM)
	if f.ReferenceLines > 0 {
		roomy.Body += fmt.Sprintf("\n\n\\par\\noindent\\rule{0pt}{%.0fpt}\n", float64(len(d.Papers)*f.ReferenceLines)*f.PointsPerLine)
	}
	if f.Paper {
		// The page limit excludes the references and any appendix.
		roomy.Body = appendixRe.ReplaceAllString(roomy.Body, "")
		roomy.Body = referencesRe.ReplaceAllString(roomy.Body, "")
	}
	if r.measure != nil {
		return r.measure(roomy.source())
	}
	if f.Paper && strings.TrimSpace(d.Bib) != "" {
		return measureTeXWithBib(roomy.source(), d.Bib)
	}
	return measureTeX(roomy.source())
}

func sameFigures(a, b *Draft) bool {
	x, y := findFigures(a.Body), findFigures(b.Body)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i].Spec != y[i].Spec || x[i].Caption != y[i].Caption {
			return false
		}
	}
	return true
}

// fitPages has the writer cut until the proposal, with room for its figures, fits its pages
// in pdflatex. A word budget can't promise that: tables, equations and the figure take room too.
func (r *Run) fitPages(ctx context.Context, d *Draft) *Draft {
	writer := r.agents[r.cfg.writer]
	f := r.format()
	if f.Pages == 0 { // an outline has no page limit of its own
		return d
	}
	var fill pageFill
	for pass := 1; pass <= fitPasses; pass++ {
		if ctx.Err() != nil {
			return d
		}
		var err error
		fill, err = r.measureDraft(d)
		if err != nil || fill.Pages == 0 {
			r.logf("fit: could not measure the pages: %v", err)
			return d
		}
		if fill.Pages <= f.Pages {
			r.logf("fit: %d pages with room for the figures, %d body words", fill.Pages, texWords(d.Body))
			return d
		}
		over := fill.Used + float64(fill.Pages-f.Pages-1)*fill.Height
		lines := int(over/f.PointsPerLine) + 2
		cut := lines * f.WordsPerLine
		if f.Paper && fill.Height > 0 {
			// A paper's pages hold tables, figures and two columns: cut its words in proportion.
			total := float64(fill.Pages-1) + fill.Used/fill.Height
			if share := (total - float64(f.Pages)) / total; share > 0 {
				cut = int(float64(texWords(d.Body))*share) + 2*f.WordsPerLine
				lines = cut / f.WordsPerLine
			}
		}
		r.logf("fit %d: %d pages, %d lines too long, cutting %d of %d body words", pass, fill.Pages, lines, cut, texWords(d.Body))
		next, err := r.askDraft(ctx, writer, "fit", r.fitPrompt(writer, d.text(), lines, cut), false)
		if err != nil {
			r.logf("    warning: fit failed: %v", firstLine(err.Error()))
			return d
		}
		next = r.prepare(ctx, writer, next)
		if !sameFigures(d, next) {
			r.logf("    the cut changed a figure placeholder or caption, so it is refused")
			continue
		}
		if texWords(next.Body) >= texWords(d.Body) {
			r.logf("    the cut removed nothing, so it is refused")
			continue
		}
		d = next
	}
	if fill, err := r.measureDraft(d); err == nil && fill.Pages > f.Pages {
		r.logf("warning: still %d pages after %d cuts", fill.Pages, fitPasses)
		r.history = append(r.history, fmt.Sprintf("Warning: the proposal is still %d pages in pdflatex after %d cuts.", fill.Pages, fitPasses))
	}
	return d
}

// fitAndKeep is fitPages for the finished proposal, keeping the uncut text.
func (r *Run) fitAndKeep(ctx context.Context, d *Draft) *Draft {
	fitted := r.fitPages(ctx, d)
	if fitted != d {
		_ = os.WriteFile(filepath.Join(r.out, "proposal-before-fit.tex"), []byte(d.source()), 0o644)
		_ = fitted.save(r.out)
	}
	return fitted
}

// draftIssues is checkDraft plus a real compile when pdflatex is installed.
func (r *Run) draftIssues(d *Draft) []string {
	issues := checkDraft(d)
	if len(issues) == 0 {
		if _, err := compileTeX(d.source()); err != nil {
			issues = append(issues, err.Error())
		}
	}
	return issues
}

func (r *Run) reviews(ctx context.Context, draft string, words int) (map[string]*Review, error) {
	if err := ctx.Err(); err != nil {
		return map[string]*Review{}, err
	}
	reviews := map[string]*Review{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var stopErr error
	for _, key := range r.order {
		if key == r.cfg.writer {
			continue
		}
		wg.Add(1)
		go func(a Agent) {
			defer wg.Done()
			var rv Review
			if err := r.askJSON(ctx, a, "review", r.reviewPrompt(a, draft, words), r.cfg.web, &rv); err != nil {
				if isStopError(err) {
					mu.Lock()
					if stopErr == nil {
						stopErr = err
					}
					mu.Unlock()
					return
				}
				r.logf("    warning: %s review failed: %v", a.Name(), firstLine(err.Error()))
				return
			}
			mu.Lock()
			reviews[a.Label()] = &rv
			mu.Unlock()
		}(r.agents[key])
	}
	wg.Wait()
	if stopErr != nil {
		return reviews, stopErr
	}
	return reviews, ctx.Err()
}

// ---------- helpers ----------

// askJSON asks once, and once more with a stricter reminder if the reply is not valid JSON.
func (r *Run) askJSON(ctx context.Context, a Agent, task, prompt string, web bool, v any) error {
	out, err := r.ask(ctx, a, task, prompt, web)
	if err != nil {
		return err
	}
	if err = decodeJSON(out, v); err == nil {
		return nil
	}
	r.logf("    %s %s: invalid JSON (%v), asking again", a.Name(), task, err)
	out, err2 := r.ask(ctx, a, task+"-retry", prompt+"\n\nIMPORTANT: your previous reply was not valid JSON. Reply with ONLY the JSON object, nothing else.", web)
	if err2 != nil {
		return err2
	}
	return decodeJSON(out, v)
}

var fenceRe = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*?\\})\\s*```")

func decodeJSON(s string, v any) error {
	candidates := []string{}
	if m := fenceRe.FindStringSubmatch(s); m != nil {
		candidates = append(candidates, m[1])
	}
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		candidates = append(candidates, s[i:j+1])
	}
	var err error = fmt.Errorf("no JSON object found")
	for _, c := range candidates {
		if err = json.Unmarshal([]byte(c), v); err == nil {
			return nil
		}
	}
	return err
}

func (r *Run) ranked(n int) []*Idea {
	s := append([]*Idea(nil), r.ideas...)
	sort.SliceStable(s, func(a, b int) bool { return s[a].Mean > s[b].Mean })
	if n > 0 && len(s) > n {
		s = s[:n]
	}
	return s
}

func (r *Run) rankedBefore(round, n int) []*Idea {
	var s []*Idea
	for _, i := range r.ranked(0) {
		if i.Round < round {
			s = append(s, i)
		}
	}
	if len(s) > n {
		s = s[:n]
	}
	return s
}

func (r *Run) find(id string) *Idea {
	id = strings.TrimSpace(id)
	for _, i := range r.ideas {
		if strings.EqualFold(i.ID, id) {
			return i
		}
	}
	return nil
}

func (r *Run) others(a Agent) string {
	var o []string
	for _, k := range r.order {
		if k != a.Name() {
			o = append(o, r.agents[k].Label())
		}
	}
	return strings.Join(o, " and ")
}

func (r *Run) panelLabels() string {
	var o []string
	for _, k := range r.order {
		o = append(o, r.agents[k].Label())
	}
	return strings.Join(o, ", ")
}

// startLimits begins reading usage for the providers this run calls.
func (r *Run) startLimits(ctx context.Context, start time.Time) {
	if r.limits == nil {
		return
	}
	if r.cfg.duration > 0 {
		r.limits.deadline = start.Add(r.cfg.duration)
	}
	used := map[provider]bool{}
	for _, k := range r.order {
		used[r.agents[k].Provider()] = true
	}
	for _, p := range []provider{providerAnthropic, providerOpenAI} {
		if used[p] {
			r.limits.refresh(ctx, p, true)
		}
	}
	r.logf("usage at the start: %s (waits at %.0f%%)", r.limits.summary(), r.cfg.usageCeiling)
}

func (r *Run) nextCall() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.calls
}

func (r *Run) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintf(os.Stderr, "[%s] %s\n", time.Now().Format("15:04:05"), msg)
	events.log(msg)
}

func (r *Run) fail(err error) {
	r.logf("error: %v", err)
	r.saveIdeas()
	events.failed(err.Error())
	os.Exit(1)
}

func (r *Run) saveIdeas() {
	if len(r.ideas) == 0 {
		return // nothing yet, or -publish on an existing run: keep the file
	}
	b, _ := json.MarshalIndent(r.ranked(0), "", "  ")
	_ = os.WriteFile(filepath.Join(r.out, "ideas.json"), b, 0o644)
}

func (r *Run) saveRound(round int, transcript string, votes map[string]*Vote, action string) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Round %d\n\n## Leaderboard\n\n```\n%s```\n\n## Discussion\n\n%s\n\n## Votes\n\n", round, r.leaderboard(r.cfg.board), transcript)
	for _, k := range r.order {
		if v := votes[k]; v != nil {
			fmt.Fprintf(&b, "- **%s**: %s, focus %v. %s\n  Direction: %s\n", r.agents[k].Label(), v.Action, v.FocusIDs, v.Reason, v.Direction)
		}
	}
	fmt.Fprintf(&b, "\n**Decision: %s**\n", action)
	_ = os.WriteFile(filepath.Join(r.out, "rounds", fmt.Sprintf("round-%d.md", round)), []byte(b.String()), 0o644)
}

func (r *Run) saveDraft(number int, draft *Draft) {
	_ = os.WriteFile(filepath.Join(r.out, "drafts", fmt.Sprintf("draft-%d.tex", number)), []byte(draft.source()), 0o644)
	if !r.improving {
		_ = draft.save(r.out)
	}
}

func (r *Run) saveDraftRound(number int, reviews map[string]*Review, transcript string, votes map[string]*Vote, accepted bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Draft %d review\n\n## Reviews\n\n%s\n## Discussion\n\n%s\n\n## Votes\n\n", number, reviewsText(reviews), transcript)
	for _, k := range r.order {
		if v := votes[k]; v != nil {
			fmt.Fprintf(&b, "- **%s**: %s. %s\n", r.agents[k].Label(), v.Action, v.Reason)
			for _, m := range v.MustFix {
				fmt.Fprintf(&b, "  - %s\n", m)
			}
		}
	}
	fmt.Fprintf(&b, "\n**Accepted: %v**\n", accepted)
	_ = os.WriteFile(filepath.Join(r.out, "drafts", fmt.Sprintf("draft-%d-review.md", number)), []byte(b.String()), 0o644)
}

func (r *Run) writeSummary(final *Draft) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Run summary\n\nSubject: %s\n\nPanel: %s. Writer: %s.\n\n## Decisions\n\n", r.cfg.subject, r.panelLabels(), r.cfg.writer)
	for _, h := range r.history {
		fmt.Fprintf(&b, "- %s\n", h)
	}
	if r.chosen != nil {
		fmt.Fprintf(&b, "\n## Chosen idea\n\n[%s] %s (%.2f/10)\n", r.chosen.ID, r.chosen.Title, r.chosen.Mean)
	}
	b.WriteString("\n## Top ideas\n\n")
	for k, i := range r.ranked(10) {
		fmt.Fprintf(&b, "%d. %.2f [%s] %s (by %s)\n", k+1, i.Mean, i.ID, i.Title, i.Author)
	}
	fmt.Fprintf(&b, "\nFinal body length: %d words (budget %d).\n", texWords(final.Body), r.cfg.words)
	_ = os.WriteFile(filepath.Join(r.out, "summary.md"), []byte(b.String()), 0o644)
	_ = final.save(r.out)
}

func slug(s string) string {
	s = strings.ToLower(s)
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	return s
}

func dedupe(items []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range items {
		k := strings.ToLower(strings.TrimSpace(s))
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
