package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

const tinyPaper = `\documentclass{article}
\usepackage[numbers]{natbib}
\title{A Tiny Paper}
\author{Ada Lovelace}
\begin{document}
\maketitle
\begin{abstract}
We study tiny papers.
\end{abstract}
\section{Introduction}
Tiny papers are short \citep{knuth1984}.
\section{Conclusion}
They stay short.
\bibliographystyle{plainnat}
\bibliography{refs}
\end{document}
`

const tinyBib = `% my refs
@book{knuth1984,
  author = {Knuth, Donald E.},
  title = {The {\TeX}book},
  publisher = {Addison-Wesley},
  year = {1984}
}

@misc{unused2020,
  title = {Unused},
  year = {2020}
}
`

// paperGlobals puts back what paper mode sets for the whole process.
func paperGlobals(t *testing.T) {
	ev, base, search, roots, graphics, rub := events, texBaseDirs, texSearchDirs, texResultRoots, outlineGraphicsPaths, rubric
	t.Cleanup(func() {
		events, texBaseDirs, texSearchDirs, texResultRoots, outlineGraphicsPaths, rubric = ev, base, search, roots, graphics, rub
	})
}

func tinyPaperDir(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "paper")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "main.tex"), []byte(tinyPaper), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "refs.bib"), []byte(tinyBib), 0o644))
	return dir
}

func paperConfig(t *testing.T, dir string) config {
	req := filepath.Join(t.TempDir(), "requirements.txt")
	must(t, os.WriteFile(req, []byte("Target venue: ICSE 2027. Keep the tiny tone."), 0o644))
	return config{
		paperDir: dir, format: formatPaper, template: "keep", pages: -1, maxIterations: 2,
		requirementsPath: req, writer: "opus", drawer: "opus", brainstormers: []string{"astra", "opus"},
		rounds: 3, minRounds: 2, ideas: 3, board: 5, discuss: 1, revisions: 2, retries: 0,
		timeout: time.Minute, dryRun: true, noBolo: true, noFigures: true, author: "Ada Lovelace",
		out: filepath.Join(t.TempDir(), "run"),
	}
}

// runPaperEvents runs paper mode and returns the events it sent.
func runPaperEvents(t *testing.T, cfg config) (*Run, []map[string]any) {
	t.Helper()
	paperGlobals(t)
	var buf bytes.Buffer
	events = &emitter{w: &buf}
	r, err := newRun(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.paperMain(context.Background(), time.Now())
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("not JSON: %q (%v)", line, err)
		}
		out = append(out, e)
	}
	return r, out
}

func TestPaperModeImprovesThePaperInPlace(t *testing.T) {
	dir := tinyPaperDir(t)
	cfg := paperConfig(t, dir)
	r, evs := runPaperEvents(t, cfg)

	main, _ := os.ReadFile(filepath.Join(dir, "main.tex"))
	if !strings.Contains(string(main), "% dry-run revise") || !strings.HasPrefix(string(main), "\\documentclass{article}\n\\usepackage[numbers]{natbib}\n\\title{A Tiny Paper}") {
		t.Errorf("the best version was not written back with the student's preamble:\n%s", main)
	}
	bib, _ := os.ReadFile(filepath.Join(dir, "refs.bib"))
	if string(bib) != tinyBib {
		t.Errorf("an unchanged .bib must stay byte for byte, unused entries included:\n%s", bib)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "main.tex,refs.bib" {
		t.Errorf("run files landed in the paper folder: %v", names)
	}
	if !fileExists(filepath.Join(cfg.out, "comparison.md")) || !fileExists(filepath.Join(cfg.out, "summary.md")) {
		t.Error("the run files are not in -out")
	}

	allowed := map[string]bool{"log": true, "note": true, "progress": true, "file_changed": true, "done": true, "failed": true}
	phases := map[string]bool{}
	for _, p := range paperPhases {
		phases[p] = true
	}
	terminal, changed := 0, 0
	for i, e := range evs {
		typ, _ := e["type"].(string)
		if !allowed[typ] {
			t.Errorf("unknown event type %q", typ)
		}
		switch typ {
		case "done", "failed":
			terminal++
			if i != len(evs)-1 {
				t.Error("the terminal event is not the last")
			}
		case "progress":
			if !phases[e["phase"].(string)] || len(e["phases"].([]any)) != len(paperPhases) || e["state_dir"] != cfg.out {
				t.Errorf("bad progress event: %v", e)
			}
			if f, ok := e["fraction"].(float64); !ok || f < 0 || f > 1 {
				t.Errorf("fraction out of range: %v", e)
			}
		case "file_changed":
			changed++
			if p := e["path"].(string); p != filepath.Join(dir, "main.tex") {
				t.Errorf("file_changed for %s", p)
			}
		}
	}
	if terminal != 1 || evs[len(evs)-1]["type"] != "done" {
		t.Fatalf("want exactly one done event at the end, got %d terminal events", terminal)
	}
	if changed == 0 {
		t.Error("no file_changed event")
	}
	if s := evs[len(evs)-1]["summary"].(string); !strings.Contains(s, "Written to `main.tex`") || !strings.Contains(s, cfg.out) {
		t.Errorf("summary: %s", s)
	}

	// The student's requirements reach the reviewers and the judges.
	for _, task := range []string{"review", "compare-drafts", "skeptic", "triage", "revise"} {
		logs, _ := filepath.Glob(filepath.Join(r.out, "log", "*-"+task+"-*.prompt.md"))
		if len(logs) == 0 {
			t.Errorf("no %s prompt", task)
			continue
		}
		b, _ := os.ReadFile(logs[0])
		if !strings.Contains(string(b), "Target venue: ICSE 2027") || !strings.Contains(string(b), "THE STUDENT'S REQUIREMENTS") {
			t.Errorf("the %s prompt lacks the requirements", task)
		}
	}
}

func TestPaperModeStopsWithTheBestSoFar(t *testing.T) {
	dir := tinyPaperDir(t)
	paperGlobals(t)
	var buf bytes.Buffer
	events = &emitter{w: &buf}
	r, err := newRun(paperConfig(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.paperMain(ctx, time.Now())
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var last map[string]any
	must(t, json.Unmarshal([]byte(lines[len(lines)-1]), &last))
	if last["type"] != "done" || !strings.Contains(last["summary"].(string), "stopped") {
		t.Errorf("a cancelled run ends with done, saying it stopped: %v", last)
	}
}

func TestPanelAndJudgesFlags(t *testing.T) {
	paperGlobals(t)
	dir := tinyPaperDir(t)
	bad := map[string]func(*config){
		"one panelist":              func(c *config) { c.panel = []string{"opus"} },
		"a panelist twice":          func(c *config) { c.panel = []string{"opus", "opus", "fable"} },
		"unknown panelist":          func(c *config) { c.panel = []string{"opus", "gemini"} },
		"writer outside the panel":  func(c *config) { c.panel = []string{"astra", "fable"} },
		"judge outside the panel":   func(c *config) { c.panel = []string{"opus", "fable"}; c.judges = []string{"astra"} },
		"four judges":               func(c *config) { c.judges = []string{"astra", "opus", "fable", "opus"} },
		"no duration or iterations": func(c *config) { c.maxIterations = 0 },
		"a BioE format":             func(c *config) { c.format = formatNewsViews },
		"unknown template":          func(c *config) { c.template = "nature" },
		"out inside the paper":      func(c *config) { c.out = filepath.Join(dir, ".runs") },
	}
	for name, change := range bad {
		cfg := paperConfig(t, dir)
		change(&cfg)
		if _, err := newRun(cfg); err == nil {
			t.Errorf("%s: newRun must fail", name)
		}
	}
	cfg := paperConfig(t, dir)
	cfg.format, cfg.paperDir = formatPaper, ""
	if _, err := newRun(cfg); err == nil || !strings.Contains(err.Error(), "-paper DIR") {
		t.Errorf("-format paper needs -paper: %v", err)
	}

	cfg = paperConfig(t, dir)
	cfg.panel, cfg.judges = []string{"fable", "opus"}, []string{"fable"}
	r, err := newRun(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.order, ",") != "opus,fable" {
		t.Errorf("panel order: %v", r.order)
	}
	if j := r.judges(); len(j) != 1 || j[0].Name() != "fable" {
		t.Errorf("judges: %v", j)
	}
	cfg = paperConfig(t, dir)
	cfg.panel = []string{"opus", "fable"}
	r, err = newRun(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if j := r.judges(); len(j) != 1 || j[0].Name() != "fable" {
		t.Errorf("default judges are the panel without the writer: %v", j)
	}
	cfg = paperConfig(t, dir)
	cfg.judges = []string{"opus", "astra"}
	if r, err = newRun(cfg); err != nil || len(r.judges()) != 2 {
		t.Errorf("the writer may judge when listed: %v", err)
	}
}

func TestPaperModeUsesOnlyThePanel(t *testing.T) {
	dir := tinyPaperDir(t)
	cfg := paperConfig(t, dir)
	cfg.panel, cfg.maxIterations = []string{"opus", "fable"}, 1
	r, _ := runPaperEvents(t, cfg)
	logs, _ := filepath.Glob(filepath.Join(r.out, "log", "*-astra.prompt.md"))
	if len(logs) > 0 {
		t.Errorf("astra is not on the panel but was called: %v", logs)
	}
}

func TestTemplateReplacesThePreamble(t *testing.T) {
	dir := tinyPaperDir(t)
	cfg := paperConfig(t, dir)
	cfg.template, cfg.maxIterations = "twocolumn", 1
	_, evs := runPaperEvents(t, cfg)
	main, _ := os.ReadFile(filepath.Join(dir, "main.tex"))
	src := string(main)
	if !strings.Contains(src, `\documentclass[10pt,letterpaper,twocolumn]{article}`) || strings.Contains(src, `\documentclass{article}`) {
		t.Fatalf("the template's class did not replace the student's:\n%s\nevents: %v", src, evs[len(evs)-1])
	}
	pre, body, _ := strings.Cut(src, `\begin{document}`)
	if !strings.Contains(pre, `\usepackage[numbers]{natbib}`) || strings.Contains(pre, `\title`) {
		t.Errorf("the template keeps the packages and moves the front matter:\n%s", pre)
	}
	if !strings.Contains(body, `\title{A Tiny Paper}`) || !strings.Contains(body, `\author{Ada Lovelace}`) {
		t.Errorf("the title and author must move into the body:\n%s", body)
	}
}

func TestTemplatePreambleKeepsWhatCompiles(t *testing.T) {
	student := "\\documentclass[11pt]{article}\n\\usepackage[margin=1in]{geometry}\n\\usepackage{amsmath,amssymb}\n\\usepackage[numbers,sort&compress]{natbib}\n\\newcommand{\\agg}{\\mathbin{\\triangleright}}\n\\makeatletter\n\\def\\input@path{{../results/}}\n\\makeatother\n\\title{T}\n"
	got := templatePreamble("acmart-sigplan", student, nil)
	for _, want := range []string{`\documentclass[sigplan,screen,nonacm]{acmart}`, `\usepackage{amsmath}`, `\newcommand{\agg}`, `\def\input@path{{../results/}}`} {
		if !strings.Contains(got, want) {
			t.Errorf("the acmart preamble lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"geometry", "amssymb", "natbib", `\title`} {
		if strings.Contains(got, gone) {
			t.Errorf("the acmart preamble keeps %q:\n%s", gone, got)
		}
	}
	if got := templatePreamble("ieee", student, nil); !strings.Contains(got, `\usepackage[numbers]{natbib}`) && !strings.Contains(got, `\usepackage[numbers,sort&compress]{natbib}`) {
		t.Errorf("natbib must be numeric under IEEEtran:\n%s", got)
	}
	body := "\\maketitle\n\\begin{abstract}\nA.\n\\end{abstract}\n\\section{X}\n"
	if got := abstractFirst(body); !strings.HasPrefix(got, "\\begin{abstract}\nA.\n\\end{abstract}\n\\maketitle") {
		t.Errorf("acmart needs the abstract first:\n%s", got)
	}
}

func TestMergeBibKeepsTheStudentsEntries(t *testing.T) {
	update := "@book{knuth1984,\n  author = {Knuth, Donald E.},\n  title = {The {\\TeX}book},\n  publisher = {Addison-Wesley},\n  year = {1986}\n}\n@article{new2024,\n  author = {New, A.},\n  title = {New},\n  journal = {J},\n  year = {2024}\n}"
	merged, changed := mergeBib(tinyBib, update)
	sort.Strings(changed)
	if strings.Join(changed, ",") != "knuth1984,new2024" {
		t.Errorf("changed: %v", changed)
	}
	if !strings.HasPrefix(merged, "% my refs\n@book{knuth1984") || !strings.Contains(merged, "year = {1986}") || !strings.Contains(merged, "@misc{unused2020") || !strings.HasSuffix(merged, "year = {2024}\n}\n") {
		t.Errorf("merged:\n%s", merged)
	}
	if same, changed := mergeBib(tinyBib, "@misc{unused2020,\n title = {Unused},\n year = {2020}\n}"); same != tinyBib || len(changed) != 0 {
		t.Errorf("an entry copied as it is changes nothing: %v\n%s", changed, same)
	}
	if got := citedBib(tinyBib, "x \\citep{knuth1984}"); strings.Contains(got, "unused2020") || !strings.Contains(got, "knuth1984") {
		t.Errorf("the panel sees only cited entries: %s", got)
	}
}

func TestCheckPaper(t *testing.T) {
	d := &Draft{Format: formatPaper, Bib: tinyBib, Body: "\\maketitle\n\\section{A}\nSee \\citep{knuth1984} and \\citet{missing}. We got 50% here.\n% a comment with 50% in it\n\\usepackage{x}\n"}
	issues := strings.Join(checkPaper(d), "\n")
	for _, want := range []string{"\\cite{missing} has no BibTeX entry", "an unescaped %", "\\usepackage belongs to the preamble"} {
		if !strings.Contains(issues, want) {
			t.Errorf("checkPaper misses %q:\n%s", want, issues)
		}
	}
	if strings.Contains(issues, "maketitle") || strings.Count(issues, "unescaped %") != 1 {
		t.Errorf("\\maketitle belongs in a paper's body, and a comment line is no percentage:\n%s", issues)
	}
}

func TestCompileViewResolvesRelativePathsFromTheRealPaper(t *testing.T) {
	paperGlobals(t)
	root := t.TempDir()
	results := filepath.Join(root, "results")
	must(t, os.MkdirAll(filepath.Join(results, "tables"), 0o755))
	must(t, os.WriteFile(filepath.Join(results, "tables", "e1.tex"), []byte("E1"), 0o644))
	paper := filepath.Join(root, "final-paper")
	branch := filepath.Join(paper, ".oyl", "branches", "b1")
	must(t, os.MkdirAll(branch, 0o755))
	must(t, os.WriteFile(filepath.Join(paper, "fig.pdf"), []byte("%PDF"), 0o644))
	r := &Run{}
	r.setTexPaths(branch)
	if len(texBaseDirs) != 2 || texBaseDirs[1] != paper {
		t.Fatalf("the real paper folder above .oyl is not searched: %v", texBaseDirs)
	}
	src := "\\documentclass{article}\n\\graphicspath{{../results/}}\n\\makeatletter\\def\\input@path{{../results/}}\\makeatother\n\\begin{document}\n\\input{tables/e1.tex}\n\\includegraphics{./fig.pdf}\n\\end{document}\n"
	got := compileView(src)
	abs := filepath.ToSlash(results) + "/"
	if !strings.Contains(got, "\\graphicspath{{"+abs+"}") || !strings.Contains(got, "\\def\\input@path{{"+abs+"}") {
		t.Errorf("relative search paths are not made absolute:\n%s", got)
	}
	if !strings.Contains(got, "\\includegraphics{"+filepath.ToSlash(filepath.Join(paper, "fig.pdf"))+"}") {
		t.Errorf("a ./ path is not resolved:\n%s", got)
	}
	if !strings.Contains(got, "\\graphicspath{{../results/}}") {
		t.Error("the student's own lines stay in the compiled copy too")
	}
}

func TestFindMain(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "a.tex"), []byte("\\documentclass{article}"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "sec.tex"), []byte("\\section{x}"), 0o644))
	if m, err := findMain(dir, ""); err != nil || filepath.Base(m) != "a.tex" {
		t.Errorf("the only file with \\documentclass: %s %v", m, err)
	}
	must(t, os.WriteFile(filepath.Join(dir, "b.tex"), []byte("\\documentclass{article}"), 0o644))
	if _, err := findMain(dir, ""); err == nil || !strings.Contains(err.Error(), "a.tex, b.tex") {
		t.Errorf("two main files are ambiguous: %v", err)
	}
	if m, err := findMain(dir, "b.tex"); err != nil || filepath.Base(m) != "b.tex" {
		t.Errorf("-main: %s %v", m, err)
	}
	must(t, os.WriteFile(filepath.Join(dir, "main.tex"), []byte("\\documentclass{article}"), 0o644))
	if m, _ := findMain(dir, ""); filepath.Base(m) != "main.tex" {
		t.Errorf("main.tex first: %s", m)
	}
}

func TestCS264PaperPromptsAskForProse(t *testing.T) {
	if strings.Contains(cs264PaperFormat.Structure, "forbids") || strings.Contains(cs264PaperFormat.System, "forbids") || strings.Contains(cs264PaperFormat.ReviewAs, "Never ask for prose") {
		t.Error("the CS 264 paper must not say that the course forbids AI writing")
	}
	for _, l := range cs264PaperFormat.Lenses {
		if strings.Contains(l.Brief, "bullets") {
			t.Errorf("lens %q still asks for bullets", l.Name)
		}
	}
	guide := realGuide(t, cs264PaperGuideFile)
	if strings.Contains(guide, "never writes the paper") || !strings.Contains(guide, "Klees") {
		t.Error("the CS 264 paper guide")
	}
}
