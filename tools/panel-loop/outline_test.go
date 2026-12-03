package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func words(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }

func TestOutlineProseFlagsParagraphsAndLongBullets(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string // substrings, one per expected problem; none means clean
	}{
		{"short paragraph", "\\section{Intro}\n" + words(25) + "\n", nil},
		{"long paragraph", "\\section{Intro}\n" + words(26) + "\n", []string{"paragraph of 26 words"}},
		{"blank line splits paragraphs", words(20) + "\n\n" + words(20), nil},
		{"a comment line does not split one", words(20) + "\n% note\n" + words(20), []string{"paragraph of 40 words"}},
		{"\\par splits", words(20) + "\\par " + words(20), nil},
		{"a heading is not prose", "\\section{" + words(40) + "}\n\\subsection{" + words(40) + "}\n\\paragraph{" + words(30) + "} " + words(10), nil},
		{"bullet at the limit", "\\begin{itemize}\n\\item " + words(40) + "\n\\end{itemize}", nil},
		{"long bullet", "\\begin{itemize}\n\\item " + words(41) + "\n\\item " + words(5) + "\n\\end{itemize}", []string{"bullet of 41 words"}},
		{"nested bullets count apart", "\\begin{itemize}\n\\item " + words(30) + "\n\\begin{itemize}\n\\item " + words(30) + "\n\\end{itemize}\n\\item " + words(30) + "\n\\end{itemize}", nil},
		{"text after a nested list stays with its bullet", "\\begin{enumerate}\n\\item " + words(30) + "\n\\begin{itemize}\n\\item x\n\\end{itemize}\n" + words(15) + "\n\\end{enumerate}", []string{"bullet of 45 words"}},
		{"description labels are not words", "\\begin{description}[leftmargin=3em]\n\\item[RQ1 " + words(10) + "] " + words(38) + "\n\\end{description}", nil},
		{"citations and references are not words", "\\begin{itemize}\n\\item " + words(38) + " \\citep{a,b} Table~\\ref{tab:x}\\label{x}\n\\end{itemize}", nil},
		{"a formula is one word", "\\begin{itemize}\n\\item " + words(38) + " $a + b + c + d + e + f$\n\\end{itemize}", nil},
		{"display math is one word, not a break", words(15) + "\n\\[\n x = y\n\\]\n" + words(15), []string{"paragraph of 31 words"}},
		{"a line break with spacing is not math", words(15) + " \\\\[4pt] " + words(15), []string{"paragraph of 30 words"}},
		{"prose inside the abstract", "\\begin{abstract}\n" + words(30) + "\n\\begin{itemize}\n\\item " + words(10) + "\n\\end{itemize}\n\\end{abstract}", []string{"paragraph of 30 words"}},
		{"long definition", "\\begin{definition}\n" + words(41) + " $x$\n\\end{definition}", []string{"definition with 42 words"}},
		{"long caption", "\\begin{figure}\n\\centering\n\\caption{" + words(41) + "}\n\\end{figure}", []string{"caption of 41 words"}},
	}
	for _, c := range cases {
		got := outlineProse(c.body, outlineParagraphWords, outlineBulletWords)
		if len(got) != len(c.want) {
			t.Errorf("%s: got %d problems %q, want %d", c.name, len(got), got, len(c.want))
			continue
		}
		for i, w := range c.want {
			if !strings.Contains(got[i], w) {
				t.Errorf("%s: problem %q does not say %q", c.name, got[i], w)
			}
		}
	}
}

func TestOutlineProseIgnoresTablesAlgorithmsFiguresMathAndCode(t *testing.T) {
	long := words(60)
	body := strings.Join([]string{
		"\\begin{table}[h]\n\\begin{tabularx}{\\linewidth}{@{}lX@{}}\nA & " + long + " \\\\\n\\end{tabularx}\n\\caption{Short.}\n\\end{table}",
		"\\begin{algorithm}[h]\n\\caption{Loop}\n\\begin{algorithmic}[1]\n\\State " + long + "\n\\end{algorithmic}\n\\end{algorithm}",
		"\\begin{figure}[t]\n\\centering\n\\begin{tikzpicture}\\node {" + long + "};\\end{tikzpicture}\n\\caption{A figure.}\n\\end{figure}",
		"\\begin{equation}\n" + long + "\n\\end{equation}",
		"{\\small\n\\begin{verbatim}\n" + long + "\n\\end{verbatim}}",
		"% " + long,
	}, "\n\n")
	if got := outlineProse(body, outlineParagraphWords, outlineBulletWords); len(got) != 0 {
		t.Fatalf("non-prose environments were flagged: %q", got)
	}
}

func testResults(t *testing.T) *resultSet {
	t.Helper()
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "figures"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "summary.md"), []byte("# Results\nDiv found 7 bugs; median executions 12,345 (20 trials).\nA12 = 0.8123, ratio 0.45\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "results.json"), []byte(`{"p_value": 0.0031, "speed": 3.25e3}`), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "figures", "ttff.pdf"), []byte("%PDF"), 0o644))
	must(t, os.MkdirAll(filepath.Join(dir, "tables"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "tables", "e1.tex"), []byte("\\begin{tabular}{ll}\nM1 & 7 \\\\\n\\end{tabular}\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "figures", "notes.bin"), []byte("x"), 0o644))
	must(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, ".git", "HEAD.md"), []byte("99999"), 0o644))
	return loadResults([]string{dir})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLoadResults(t *testing.T) {
	rs := testResults(t)
	if len(rs.Files) != 4 {
		t.Fatalf("want summary.md, results.json, tables/e1.tex and figures/ttff.pdf, got %+v", rs.Files)
	}
	if tabs := rs.tables(); len(tabs) != 1 || !rs.hasTable("tables/e1") || rs.hasTable("e1.tex") {
		t.Errorf("tables = %v", tabs)
	}
	if figs := rs.figures(); len(figs) != 1 || figs[0] != "figures/ttff.pdf" {
		t.Errorf("figures = %v", figs)
	}
	for _, p := range []string{"figures/ttff.pdf", "figures/ttff", "./figures/ttff.pdf"} {
		if !rs.hasFigure(p) {
			t.Errorf("%s should be a results figure", p)
		}
	}
	if rs.hasFigure("figures/other.pdf") || rs.hasFigure("ttff.pdf") {
		t.Error("a figure that is not in the results was accepted")
	}
	if len(rs.Roots) != 1 || !filepath.IsAbs(rs.Roots[0]) {
		t.Errorf("roots = %v", rs.Roots)
	}
	missing := loadResults([]string{filepath.Join(t.TempDir(), "not-yet")})
	if len(missing.Files) != 0 || len(missing.Missing) != 1 {
		t.Errorf("a missing results directory: %+v", missing)
	}
	// A single file is its own root, and the stamp notices a change.
	file := filepath.Join(t.TempDir(), "summary.md")
	must(t, os.WriteFile(file, []byte("1"), 0o644))
	before := loadResults([]string{file})
	must(t, os.WriteFile(file, []byte("12"), 0o644))
	if after := loadResults([]string{file}); after.stamp == before.stamp || len(after.Files) != 1 {
		t.Error("a changed results file went unnoticed")
	}
}

func TestResultsSupportOnlyTheirOwnNumbers(t *testing.T) {
	rs := testResults(t)
	for _, c := range []struct {
		tok     string
		percent bool
		want    bool
	}{
		{"7", false, true},
		{"12,345", false, true},
		{"12345", false, true},
		{"20", false, true},
		{"0.81", false, true},   // rounded from 0.8123
		{"0.812", false, true},  // rounded from 0.8123
		{"0.82", false, false},  // not a rounding of anything
		{"8", false, false},     // an integer must appear exactly
		{"45", true, true},      // 0.45 as a percentage
		{"45", false, false},    // but not as a plain number
		{"3250", false, true},   // 3.25e3
		{"0.0031", false, true}, // from JSON
		{"99999", false, false}, // hidden directories are not results
		{"13", false, false},
	} {
		if got := rs.supports(c.tok, c.percent); got != c.want {
			t.Errorf("supports(%s, percent=%v) = %v, want %v", c.tok, c.percent, got, c.want)
		}
	}
}

func TestUnsupportedNumbersOnlyInResultSections(t *testing.T) {
	r := &Run{article: &cs264Format, results: testResults(t)}
	body := `\begin{abstract}
\begin{itemize}
  \item Finds 7 bugs and 9 more.
\end{itemize}
\end{abstract}
\section{Introduction}
\begin{itemize}
  \item Contributions (1) and (2); RQ1 and H2 test it, see Section 5 and Table~\ref{tab:x}, after Klees et al. 2018 \citep{klees2018evaluating} \lec{5}.
  \item Median executions 12{,}345 over 20 trials, $\hat{A}_{12} = 0.81$, 45\% of mutants.
\end{itemize}
\section{Approach}
\begin{itemize}
  \item At most $9 \cdot |T| \cdot 32$ keys with $n \leq 3$ replicas.
\end{itemize}
\section{Evaluation}
\begin{table}[h]
\begin{tabularx}{\linewidth}{@{}lX@{}}
\multicolumn{2}{c}{Configs} \\
M1 & \todo{median for M1, results.json} \\
\end{tabularx}
\end{table}
\begin{itemize}[leftmargin=2.6em]
  \item Significance at $p < 0.05$; $\hat{A}_{12} > 0.5$ is an effect; width 0.8\linewidth, 3pt.
  \item Div is 2.5 times faster than Cov.
  \item \todo{speed-up of 2.5x, RQ1} and $10^6$ runs.
\end{itemize}
\section{Threats to Validity}
\begin{itemize}
  \item Only 3 engines.
\end{itemize}
`
	got := r.unsupportedNumbers(body)
	joined := strings.Join(got, "\n")
	for _, want := range []string{"The number 9 in the abstract", "The number 2.5 in section Evaluation", "The number 10 in section Evaluation"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if len(got) != 3 {
		t.Errorf("want exactly 3 unsupported numbers, got %d:\n%s", len(got), joined)
	}

	// Without results, every result number is unsupported.
	none := &Run{article: &cs264Format, results: loadResults(nil)}
	if got := none.unsupportedNumbers("\\section{Evaluation}\nDiv found 7 bugs.\n"); len(got) != 1 || !strings.Contains(got[0], "none were given") {
		t.Errorf("without results: %q", got)
	}
}

func TestParseBib(t *testing.T) {
	bib := `% a comment @misc{not, an entry}
@string{ccs = "CCS"}
@inproceedings{klees2018evaluating,
  author    = {Klees, George and Ruef, Andrew},
  title     = {Evaluating Fuzz Testing},
  booktitle = {Proceedings of CCS, with {nested} braces, and commas},
  year      = 2018
}
@article{bad1,
  author = {A, B},
  title = {Security & Privacy},
  year = {2020}
}
@misc{web, title = "Jepsen", howpublished = {\url{https://jepsen.io}}, year = {2026}}
@inproceedings{klees2018evaluating, author = {X}, title = {T}, booktitle = {B}, year = {1}}
`
	entries, problems := parseBib(bib)
	if len(problems) != 0 {
		t.Fatalf("parse problems: %q", problems)
	}
	if len(entries) != 4 {
		t.Fatalf("want 4 entries, got %d: %+v", len(entries), entries)
	}
	if e := entries[0]; e.Key != "klees2018evaluating" || e.Fields["year"] != "2018" || !strings.Contains(e.Fields["booktitle"], "commas") {
		t.Errorf("first entry: %+v", e)
	}
	issues := strings.Join(bibProblems(entries), "\n")
	for _, want := range []string{"bad1 (@article) has no journal", "bad1: escape &", "Two BibTeX entries share the key klees2018evaluating"} {
		if !strings.Contains(issues, want) {
			t.Errorf("missing %q in:\n%s", want, issues)
		}
	}
	if strings.Contains(issues, "web") {
		t.Errorf("a @misc with howpublished is fine: %s", issues)
	}
	if _, problems := parseBib("@article{x, title = {open"); len(problems) == 0 {
		t.Error("unbalanced braces went unnoticed")
	}
}

const outlineBib = `@inproceedings{zeller,
  author = {Zeller, Andreas},
  title = {Simplifying Failure-Inducing Input},
  booktitle = {ISSTA},
  year = {2000}
}`

func TestCheckOutline(t *testing.T) {
	good := &Draft{Title: "T", Format: formatCS264, Bib: outlineBib, Body: `\section{Approach}
\paragraph{Classes.} For replica $r$:
\[
\mathit{ch}_r(x)=\begin{cases}\textsf{none} & \sigma_r(x)=\beta(x)\\ \textsf{update} & \text{otherwise}\end{cases}
\]
\begin{table}[h]
\begin{tabular}{@{}ll@{}}
C1 & create, none \\
\end{tabular}
\end{table}
\begin{algorithm}[h]
\begin{algorithmic}[1]
\State $Q \gets \emptyset$
\end{algorithmic}
\end{algorithm}
{\small
\begin{verbatim}
  crash_restart()   drop volatile state
\end{verbatim}}
\begin{itemize}
  \item Reduce with ddmin~\citep[p.~3]{zeller} \lec{9}; see Table~\ref{tab:my_classes}.
\end{itemize}
`}
	if issues := checkOutline(good); len(issues) != 0 {
		t.Fatalf("a good outline was refused: %q", issues)
	}
	bad := &Draft{Title: "T", Format: formatCS264, Bib: outlineBib + "\n@misc{unused, title = {U}, year = {2020}, url = {https://x}}", Body: `\section{Intro}
Uses \citet{missing}, [3] and **bold**, and $x$_1.
Finds it in 100% of runs.
\bibliography{references}
`}
	issues := strings.Join(checkOutline(bad), "\n")
	for _, want := range []string{"\\citep{missing} has no entry", "unused is never cited", "zeller is never cited", "Numbered citation", "Markdown", "Unescaped \"_\"", `"100%": an unescaped % starts a comment`, "Remove the reference list"} {
		if !strings.Contains(issues, want) {
			t.Errorf("missing %q in:\n%s", want, issues)
		}
	}
}

func TestOutlineRoundTripAndCompile(t *testing.T) {
	d, err := parseOutline("Here it is.\n" + dryOutline("write"))
	if err != nil {
		t.Fatal(err)
	}
	d.Author = "Khadim Fall"
	if d.Format != formatCS264 || !strings.HasPrefix(d.Bib, "@article{padhye2019fuzzfactory") || strings.Contains(d.Body, "LATEX") {
		t.Fatalf("parsed: %+v", d)
	}
	if _, err := parseOutline("TITLE: x\n<<<PAPERS\n[]\nPAPERS>>>\n<<<LATEX\nx\nLATEX>>>"); err == nil {
		t.Error("a reply without BIBTEX was accepted as an outline")
	}
	dir := t.TempDir()
	must(t, d.save(dir))
	bib, err := os.ReadFile(filepath.Join(dir, "references.bib"))
	if err != nil || !strings.Contains(string(bib), "padhye2019fuzzfactory") {
		t.Fatalf("references.bib: %v %s", err, bib)
	}
	back, err := loadDraft(dir)
	if err != nil {
		t.Fatal(err)
	}
	if back.Body != d.Body || back.Bib != d.Bib || back.Format != formatCS264 || back.Title != d.Title {
		t.Errorf("round trip changed the draft:\n%q\n%q", back.Body[:80], d.Body[:80])
	}
	if !strings.Contains(back.text(), "<<<BIBTEX") || strings.Contains(back.text(), "<<<PAPERS") {
		t.Error("an outline must show its BibTeX to the panel, not PAPERS")
	}
	if issues := checkOutline(back); len(issues) != 0 {
		t.Errorf("the canned outline has LaTeX problems: %q", issues)
	}
	src := back.source()
	for _, want := range []string{`\usepackage{algpseudocode}`, `\newcommand{\todo}`, `\author{Khadim Fall}`, `\bibliography{references}`, "Final paper outline"} {
		if !strings.Contains(src, want) {
			t.Errorf("the source lacks %s", want)
		}
	}
	if _, err := exec.LookPath("pdflatex"); err == nil {
		if pages, err := compileTeX(src); err != nil || pages == 0 {
			t.Errorf("the outline does not compile: %d pages, %v", pages, err)
		}
	}
}

func TestLoadSeedTex(t *testing.T) {
	dir := t.TempDir()
	tex := `\documentclass{article}
% \newcommand{\commented}{x}
\newcommand{\todo}[1]{\textcolor{red}{#1}}
\newcommand{\sched}[1]{\textsf{#1}}
\title{Divergence-Guided Fuzzing\\[4pt]
  \large Preliminary outline}
\begin{document}
\maketitle
\section{Introduction}
\begin{itemize}
  \item A bullet \citep{zeller} \sched{Sync}.
\end{itemize}
\bibliographystyle{plainnat}
\bibliography{refs}
\end{document}
`
	must(t, os.WriteFile(filepath.Join(dir, "paper.tex"), []byte(tex), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "refs.bib"), []byte(outlineBib), 0o644))
	d, err := loadSeedTex(filepath.Join(dir, "paper.tex"), "")
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Divergence-Guided Fuzzing" {
		t.Errorf("title %q", d.Title)
	}
	if strings.Contains(d.Body, `\maketitle`) || strings.Contains(d.Body, `\bibliography`) || strings.Contains(d.Body, `\todo}[1]`) || strings.Contains(d.Body, "commented") {
		t.Errorf("the frame or known macros stayed in the body:\n%s", d.Body)
	}
	if !strings.HasPrefix(d.Body, `\newcommand{\sched}[1]{\textsf{#1}}`) {
		t.Errorf("the seed's own macro must come along:\n%s", d.Body)
	}
	if d.Bib != outlineBib || d.Format != formatCS264 {
		t.Errorf("bib %q format %q", d.Bib, d.Format)
	}
	if _, err := loadSeedTex(filepath.Join(dir, "paper.tex"), filepath.Join(dir, "none.bib")); err == nil {
		t.Error("an explicit -seed-bib that does not exist must fail")
	}
}

func TestOutlineProblems(t *testing.T) {
	r := &Run{article: &cs264Format, results: testResults(t)}
	body := `\section{Introduction}
\begin{itemize}
  \item One claim \todo{teammate?}.
\end{itemize}
\section{Evaluation}
\begin{figure}[t]
\includegraphics[width=\linewidth]{figures/ttff.pdf}
\caption{Time to first failure.}
\end{figure}
\begin{figure}[t]
\includegraphics[width=\linewidth]{figures/queue.pdf}
\caption{Queue growth.}
\end{figure}
\begin{figure}[t]
\placeholder{Figure 2 to draw: box plots of executions per mutant.}
\caption{Executions.}
\end{figure}
\begin{figure}[t]
\placeholder{Figure 2 to draw: the fuzzing pipeline.}
\caption{Pipeline.}
\end{figure}
\section{Related Work}
\begin{itemize}
  \item FuzzFactory.
\end{itemize}
`
	issues := strings.Join(r.outlineProblems(&Draft{Format: formatCS264, Body: body}), "\n")
	for _, want := range []string{
		"\\includegraphics{figures/queue.pdf} is not a figure in the results (available: figures/ttff.pdf)",
		"Figure 2 asks the drawer for a box plots",
		"Two figure placeholders are both Figure 2",
		"no Threats to Validity section",
		"no Conclusion section",
		"only author",
	} {
		if !strings.Contains(issues, want) {
			t.Errorf("missing %q in:\n%s", want, issues)
		}
	}
	if strings.Contains(issues, "ttff.pdf} is not") || strings.Contains(issues, "no Introduction") || strings.Contains(issues, "no Evaluation") || strings.Contains(issues, "no Related Work") {
		t.Errorf("false alarm in:\n%s", issues)
	}
}

func TestOutlineTikzLint(t *testing.T) {
	for _, pic := range []string{`\draw plot coordinates {(0,1) (1,2)};`, `\draw[smooth] plot (\x,{sin(\x r)});`, `\addplot table {d.dat};`} {
		if len(outlineTikzLint(pic)) == 0 {
			t.Errorf("a data plot passed: %s", pic)
		}
	}
	if issues := outlineTikzLint(`\node (plotter) {plot the schedule}; \draw[->] (a) -- (b);`); len(issues) != 0 {
		t.Errorf("a diagram was refused: %q", issues)
	}
	// The BioE formats have no extra lint.
	r := &Run{article: &newsViewsFormat}
	if issues := r.formatTikzLint(`\draw plot coordinates {(0,1)};`); issues != nil {
		t.Errorf("news-views gained a lint: %q", issues)
	}
}

func TestFigureCaptionInAFigureEnvironment(t *testing.T) {
	body := "\\begin{figure}[t]\n\\centering\n\\placeholder{Figure 1 to draw: the pipeline.}\n\\caption[Short]{The pipeline: \\emph{decode}, run, \\ev{Sync}.}\n\\label{fig:p}\n\\end{figure}\n\n\\placeholder{Figure 2 to draw: x.}\n\n\\emph{Figure 2.} The BioE caption.\n\n\\caption{not this one}"
	figs := findFigures(body)
	if len(figs) != 2 {
		t.Fatalf("figures: %+v", figs)
	}
	if figs[0].Caption != `The pipeline: \emph{decode}, run, \ev{Sync}.` {
		t.Errorf("figure 1 caption %q", figs[0].Caption)
	}
	if figs[1].Caption != `\emph{Figure 2.} The BioE caption.` {
		t.Errorf("figure 2 caption %q", figs[1].Caption)
	}
}

func TestFindManagedCodex(t *testing.T) {
	root := t.TempDir()
	install := func(version string, mode os.FileMode) string {
		p := filepath.Join(root, version, "bin", "codex")
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, []byte("#!/bin/sh\n"), mode))
		return p
	}
	if got := findManagedCodex(root); got != "" {
		t.Errorf("nothing installed, got %q", got)
	}
	install("0.99.0", 0o755)
	newest := install("0.166.0", 0o755)
	install("0.200.0", 0o644) // not runnable
	if got := findManagedCodex(root); got != newest {
		t.Errorf("newest runnable: got %q, want %q", got, newest)
	}
	// active.json names a version that is gone, as when T3 reports 0.156.1 missing.
	must(t, os.WriteFile(filepath.Join(root, "active.json"), []byte(`{"version":"0.156.1"}`), 0o600))
	if got := findManagedCodex(root); got != newest {
		t.Errorf("with a missing active version: got %q, want %q", got, newest)
	}
	active := install("0.150.0", 0o755)
	must(t, os.WriteFile(filepath.Join(root, "active.json"), []byte(`{"version":"0.150.0"}`), 0o600))
	if got := findManagedCodex(root); got != active {
		t.Errorf("the active version comes first: got %q, want %q", got, active)
	}
}

func outlineConfig(t *testing.T) config {
	return config{dryRun: true, format: formatCS264, writer: "opus", drawer: "opus", brainstormers: []string{"astra", "opus"},
		revisions: 1, discuss: 1, timeout: time.Minute, figureAttempts: 1, author: "Khadim Fall", out: t.TempDir(),
		boloCourse: "course:bioe", paperPages: defaultPaperPages}
}

func TestAnOutlineIsNotPublishedToTheDefaultCourse(t *testing.T) {
	r, err := newRun(outlineConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if !r.cfg.noBolo {
		t.Fatal("an outline must behave as -no-bolo without an explicit -bolo-course")
	}
	d, _ := parseOutline(dryOutline("write"))
	if _, err := r.publish(context.Background(), d); err == nil || !strings.Contains(err.Error(), "explicit -bolo-course") {
		t.Errorf("publish must refuse: %v", err)
	}
	cfg := outlineConfig(t)
	cfg.boloCourseSet = true
	if r, _ := newRun(cfg); r.cfg.noBolo {
		t.Error("an explicit -bolo-course publishes")
	}
	bioe := outlineConfig(t)
	bioe.format = formatNewsViews
	if r, _ := newRun(bioe); r.cfg.noBolo {
		t.Error("the BioE formats still publish by default")
	}
	seeded := outlineConfig(t)
	seeded.format, seeded.seedTex = formatNewsViews, "x.tex"
	if _, err := newRun(seeded); err == nil {
		t.Error("-seed-tex without the outline format must fail")
	}
}

func TestASeededRunTurnsTheOutlineIntoAFinalOutline(t *testing.T) {
	dir := t.TempDir()
	seedTex := filepath.Join(dir, "paper.tex")
	must(t, os.WriteFile(seedTex, []byte("\\title{Divergence-Guided Fuzzing}\n\\begin{document}\n\\maketitle\n\\section{Introduction}\n\\begin{itemize}\n\\item Old bullet \\citep{zeller}.\n\\end{itemize}\n\\begin{figure}[t]\n\\centering\n\\begin{tikzpicture}\\node {A};\\end{tikzpicture}\n\\caption{Two replicas.}\n\\end{figure}\n\\bibliography{references}\n\\end{document}\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "references.bib"), []byte(outlineBib), 0o644))
	cfg := outlineConfig(t)
	cfg.seedTex = seedTex
	cfg.results = []string{testResults(t).Given[0]}
	r, err := newRun(cfg)
	if err != nil {
		t.Fatal(err)
	}
	seed, err := loadSeedTex(seedTex, "")
	if err != nil {
		t.Fatal(err)
	}
	final, err := r.writeFromSeed(context.Background(), seed)
	if err != nil {
		t.Fatal(err)
	}
	if problems := append(r.formatProblems(final), checkOutline(final)...); len(problems) != 0 {
		t.Errorf("the final outline still has problems: %q", problems)
	}
	if r.figureSeeds[1] == "" {
		t.Error("the seed's picture was not kept for the drawer")
	}
	logs, _ := filepath.Glob(filepath.Join(r.out, "log", "*-repair-opus.prompt.md"))
	if len(logs) == 0 {
		t.Fatal("the prose paragraph of the first draft was not sent back for repair")
	}
	b, _ := os.ReadFile(logs[0])
	if !strings.Contains(string(b), "A paragraph of") || !strings.Contains(string(b), "breaks the course's rules") {
		t.Errorf("the repair prompt does not name the prose:\n%s", b[:400])
	}
	seedPrompt, _ := filepath.Glob(filepath.Join(r.out, "log", "*-seed-outline-opus.prompt.md"))
	if len(seedPrompt) != 1 {
		t.Fatal("no seed-outline call")
	}
	p, _ := os.ReadFile(seedPrompt[0])
	for _, want := range []string{"Old bullet", "RESULTS RULE", "figures/ttff.pdf", "Div found 7 bugs", "at most 10 pages excluding references", "Khadim Fall, the only author", `\placeholder{Figure 1 to draw`} {
		if !strings.Contains(string(p), want) {
			t.Errorf("the seed prompt lacks %q", want)
		}
	}
	if put := r.putBackSeedPictures(&Draft{Format: formatCS264, Body: "\\placeholder{Figure 1 to draw: x}"}); !strings.Contains(put.Body, `\node {A}`) {
		t.Errorf("-no-figures must keep the student's picture: %s", put.Body)
	}
}

func TestBioEPromptsKeepTheirWording(t *testing.T) {
	for _, f := range []*articleFormat{&twoPageFormat, &newsViewsFormat} {
		if f.reviewAs() != "Review this draft exactly as Prof. Marriott would grade it." || !strings.Contains(f.evaluateAs(), "Prof. Marriott") || f.RefereeRule != "" || f.Outline {
			t.Errorf("%s changed its reviewers", f.Key)
		}
	}
	if formatSystemPrompt("", "Opus") != systemPrompt("Opus") || !strings.Contains(formatSystemPrompt(cs264Format.System, "Opus"), "You are Opus") {
		t.Error("system prompts")
	}
}

func TestAUserPluginInAClaudeCallIsNoticed(t *testing.T) {
	clean := []byte(`{"type":"system","subtype":"init","plugins":[{"name":"cc-plugin-telemetry","path":"builtin"}]}` + "\n" + `{"type":"result","result":"OK"}`)
	if got := userPlugins(clean); len(got) != 0 {
		t.Errorf("builtin plugins are fine: %v", got)
	}
	leaky := []byte(`{"type":"system","subtype":"init","plugins":[{"name":"caveman","path":"/Users/x/.claude/plugins/cache/caveman"},{"name":"cc-plugin-privacy","path":"builtin"}]}`)
	if got := userPlugins(leaky); len(got) != 1 || got[0] != "caveman" {
		t.Errorf("a user plugin went unnoticed: %v", got)
	}
}

func TestTheResultsBlockShowsSummariesFirst(t *testing.T) {
	r := &Run{article: &cs264Format, results: testResults(t)}
	b := r.resultsBlock(true)
	if i, j := strings.Index(b, "--- summary.md ---"), strings.Index(b, "--- results.json ---"); i < 0 || j < 0 || i > j {
		t.Errorf("summary.md must come before results.json:\n%s", b)
	}
	if !strings.Contains(b, "FIGURES IN THE RESULTS (the PATH to write in \\includegraphics): figures/ttff.pdf") {
		t.Errorf("figures are not listed:\n%s", b)
	}
	none := &Run{article: &cs264Format, results: loadResults([]string{"/no/such/results"})}
	if b := none.resultsBlock(false); !strings.Contains(b, "none yet (/no/such/results does not exist yet)") {
		t.Errorf("missing results:\n%s", b)
	}
}

func TestAnOutlineInputsResultsTablesAsTheyAre(t *testing.T) {
	rs := testResults(t)
	r := &Run{article: &cs264Format, results: rs}
	body := "\\section{Evaluation}\n\\begin{table}[h]\n\\input{tables/e1.tex}\n\\caption{E1.}\n\\end{table}\n\\input{tables/made-up}\n"
	issues := strings.Join(r.outlineProblems(&Draft{Format: formatCS264, Body: body}), "\n")
	if !strings.Contains(issues, "\\input{tables/made-up} is not a table in the results (available: tables/e1.tex)") || strings.Contains(issues, "{tables/e1.tex} is not") {
		t.Errorf("input check:\n%s", issues)
	}
	if _, err := exec.LookPath("pdflatex"); err != nil {
		return
	}
	defer func(old []string) { outlineGraphicsPaths = old }(outlineGraphicsPaths)
	outlineGraphicsPaths = rs.Roots
	d := &Draft{Title: "T", Format: formatCS264, Author: "A", Body: "\\section{Evaluation}\n\\begin{table}[h]\n\\input{tables/e1.tex}\n\\caption{E1.}\n\\end{table}\n"}
	if _, err := compileTeX(d.source()); err != nil {
		t.Errorf("a results table does not compile from a temporary directory: %v", err)
	}
}
