package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// The figure drawer turns each \placeholder{Figure N ...} into TikZ. A figure
// replaces its placeholder only after passing every gate:
//
//	lint      forbidden commands, wrong structure
//	compile   real pdflatex, when installed
//	render    TalkToBolo's own TeX engine, with labels measured in the result
//	validate  the two other panelists look at the rendered image
//
// When all figures are drawn, a final check validates them again inside the
// finished document. A figure that does not pass stays a placeholder.

const figureLibraries = "arrows.meta,calc,decorations.pathmorphing,fit,patterns,positioning,shapes.geometric"

const tikzRules = `TikZ rules (the picture is drawn by TikZJax, TeX compiled to WebAssembly, in the student's app):
- Exactly one tikzpicture. No \usepackage, \input, \includegraphics, \documentclass or \begin{figure}.
- {{SIZE}}
- Put font=\sffamily\fontsize{8}{9.5}\selectfont in the tikzpicture options, with text black or dark on white. Never \tiny, \scriptsize, \footnotesize or \small: the app's engine runs at 10 pt and the document at 11 pt, so those sizes differ between them. Leave room so labels touch neither each other nor lines.
- Available libraries, already loaded: arrows.meta, calc, decorations.pathmorphing, fit, patterns, positioning, shapes.geometric.
- Colors from xcolor names and mixes, like blue!60!black. No \definecolor.
- ASCII only. Every symbol is math in the same notation as the proposal: $\mu_s'$, $\hat{R}$, $\Delta\theta$.
- Draw the mechanism or workflow the text describes, in the same names and order. Label panels (A), (B), (C) when there are several.
- No data: no invented numbers, measurements or axis values. A schematic curve is labelled schematic, and any plot has unit-free axes unless the text gives the value.
- Reply with ONLY the picture, between these marker lines:
<<<TIKZ
\begin{tikzpicture}
...
\end{tikzpicture}
TIKZ>>>`

var (
	figureNumberRe = regexp.MustCompile(`Figure\s*(\d+)`)
	tikzBlockRe    = regexp.MustCompile(`(?s)<<<TIKZ\s*(.*?)\s*TIKZ>>>`)
	tikzPictureRe  = regexp.MustCompile(`(?s)\\begin\{tikzpicture\}.*?\\end\{tikzpicture\}`)
	tikzForbidden  = regexp.MustCompile(`\\(usepackage|input|include|includegraphics|documentclass|write|immediate|openout|special|directlua|definecolor|tiny)(?:[^A-Za-z]|$)|\\begin\{(figure|document|axis)\}`)
)

// figureSpec is one placeholder in the body.
type figureSpec struct {
	N          int
	Spec       string
	Caption    string
	start, end int
}

// findFigures locates \placeholder{Figure N ...} and the caption after it.
func findFigures(body string) []figureSpec {
	const open = `\placeholder{`
	var figures []figureSpec
	for from := 0; ; {
		i := strings.Index(body[from:], open)
		if i < 0 {
			break
		}
		start := from + i
		depth, end := 1, -1
		for k := start + len(open); k < len(body); k++ {
			switch body[k] {
			case '\\':
				k++
			case '{':
				depth++
			case '}':
				depth--
			}
			if depth == 0 {
				end = k
				break
			}
		}
		if end < 0 {
			break
		}
		spec := body[start+len(open) : end]
		from = end + 1
		m := figureNumberRe.FindStringSubmatch(spec)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		caption := captionFor(body, n)
		if caption == "" {
			caption = figureEnvCaption(body[end+1:])
		}
		figures = append(figures, figureSpec{N: n, Spec: spec, Caption: caption, start: start, end: end + 1})
	}
	return figures
}

// captionFor returns the paragraph holding \emph{Figure N.}, if any.
func captionFor(body string, n int) string {
	marker := fmt.Sprintf(`\emph{Figure %d.}`, n)
	i := strings.Index(body, marker)
	if i < 0 {
		return ""
	}
	rest := body[i:]
	if j := strings.Index(rest, "\n\n"); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

// figureEnvCaption is the \caption that follows a placeholder inside its figure
// environment, as an outline writes it. Text without \end{figure} has none.
func figureEnvCaption(rest string) string {
	end := strings.Index(rest, `\end{figure`)
	if end < 0 {
		return ""
	}
	rest = rest[:end]
	i := strings.Index(rest, `\caption`)
	if i < 0 {
		return ""
	}
	text, _, ok := braceArg(rest, skipOptions(rest, i+len(`\caption`)))
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

// lintTikz lists what the app's engine cannot or must not run.
var tikzClassSize = regexp.MustCompile(`\\(scriptsize|footnotesize|small|normalsize|large|Large|LARGE|huge|Huge)\b`)

func lintTikz(pic string) []string {
	var issues []string
	if !strings.HasPrefix(pic, `\begin{tikzpicture}`) || !strings.HasSuffix(pic, `\end{tikzpicture}`) {
		issues = append(issues, "Reply with exactly one tikzpicture and nothing around it.")
	}
	if n := strings.Count(pic, `\begin{tikzpicture}`); n > 1 {
		issues = append(issues, fmt.Sprintf("Draw one tikzpicture, not %d.", n))
	}
	if m := tikzForbidden.FindString(pic); m != "" {
		issues = append(issues, fmt.Sprintf("%s is not allowed in the picture.", m))
	}
	if m := tikzClassSize.FindString(pic); m != "" {
		issues = append(issues, fmt.Sprintf("%s depends on the document class, so the app and the PDF would set it at different sizes. Use \\fontsize{8}{9.5}\\selectfont.", m))
	}
	for _, r := range pic {
		if r > 126 {
			issues = append(issues, fmt.Sprintf("The character %q is not ASCII: write it as a LaTeX command in math.", string(r)))
			break
		}
	}
	if strings.Count(pic, "$")%2 != 0 {
		issues = append(issues, "A formula is never closed: the number of $ is odd.")
	}
	if !strings.Contains(pic, `\node`) && !strings.Contains(pic, " node") {
		issues = append(issues, "The picture has no labels.")
	}
	return issues
}

// figureSource is the picture as the app hands it to its engine.
func figureSource(pic string) string {
	return `\usetikzlibrary{` + figureLibraries + "}\n" + pic
}

// stripPlaceholders removes what is asked of the drawer: it isn't text a reader sees.
func stripPlaceholders(body string) string {
	const open = `\placeholder{`
	var b strings.Builder
	for {
		i := strings.Index(body, open)
		if i < 0 {
			b.WriteString(body)
			return b.String()
		}
		b.WriteString(body[:i])
		depth, k := 1, i+len(open)
		for ; k < len(body) && depth > 0; k++ {
			switch body[k] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		body = body[k:]
	}
}

// stripTikz removes pictures: TikZ syntax is not running text.
func stripTikz(body string) string { return tikzPictureRe.ReplaceAllString(body, " ") }

// figureVerdict is one validator's judgement.
type figureVerdict struct {
	Verdict  string          `json:"verdict"`
	Checks   map[string]bool `json:"checks"`
	Problems []string        `json:"problems"`
}

func (v *figureVerdict) passed() bool {
	if v == nil || v.Verdict != "pass" || len(v.Checks) == 0 {
		return false
	}
	for _, ok := range v.Checks {
		if !ok {
			return false
		}
	}
	return true
}

// failures lists what the validator objects to, including failed checks it did not explain.
func (v *figureVerdict) failures() []string {
	out := append([]string(nil), v.Problems...)
	if len(out) == 0 {
		for name, ok := range v.Checks {
			if !ok {
				out = append(out, "Check failed: "+name)
			}
		}
	}
	if len(out) == 0 && v.Verdict != "pass" {
		out = append(out, "The validator did not accept the figure.")
	}
	return out
}

// figureResult is the outcome for one figure.
type figureResult struct {
	Spec     figureSpec
	Picture  string
	Rendered *renderedFigure
	Passed   bool
	Attempts int
	Problems []string
}

func (r *Run) drawPrompt(a Agent, d *Draft, fig figureSpec, previous string, problems []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "TASK: draw-figure\nYou are %s, the panel's figure drawer. Draw Figure %d of this proposal as TikZ.\n\n", a.Label(), fig.N)
	b.WriteString(r.contextBlock(false))
	b.WriteString("THE PROPOSAL (LaTeX):\n<proposal>\n" + d.Body + "\n</proposal>\n\n")
	b.WriteString("WHAT THE FIGURE MUST SHOW:\n" + fig.Spec + "\n\n")
	if fig.Caption != "" {
		b.WriteString("ITS CAPTION, which stays as it is:\n" + fig.Caption + "\n\n")
	}
	if previous != "" && len(problems) > 0 {
		b.WriteString("YOUR PREVIOUS PICTURE:\n" + previous + "\n\nIT DID NOT PASS. FIX EXACTLY THESE PROBLEMS, keeping what works:\n")
		for _, p := range problems {
			b.WriteString("- " + p + "\n")
		}
		b.WriteString("\n")
	} else if previous != "" {
		b.WriteString("A VALIDATED PICTURE OF AN EARLIER VERSION OF THE TEXT:\n" + previous + "\n\nThe text may have changed since. Keep what still matches, and change what the text now says differently.\n\n")
	}
	b.WriteString(strings.Replace(tikzRules, "{{SIZE}}", r.format().FigureSize, 1) + "\n")
	return b.String()
}

const figureChecks = `Reply with ONLY one JSON object, no prose:
{"verdict": "pass or fix",
 "checks": {"matches_the_text": true, "complete": true, "legible": true, "no_overlaps": true, "nothing_clipped": true, "scientifically_correct": true, "no_invented_data": true},
 "problems": ["a specific problem, saying where in the figure and how to fix it"]}
Set a check to false when it fails. Use "pass" only if every check is true and the figure is ready for a professor to read. Name only real problems.`

func (r *Run) validatePrompt(a Agent, d *Draft, fig figureSpec, rendered *renderedFigure) string {
	var b strings.Builder
	fmt.Fprintf(&b, "TASK: validate-figure\nYou are %s, a strict reviewer. The attached image is Figure %d of a research proposal, exactly as the student's app draws it. Look at the image itself, not at any description of it.\n\n", a.Label(), fig.N)
	b.WriteString("THE PROPOSAL (LaTeX):\n<proposal>\n" + d.Body + "\n</proposal>\n\n")
	b.WriteString("WHAT THE FIGURE MUST SHOW:\n" + fig.Spec + "\n\n")
	if fig.Caption != "" {
		b.WriteString("ITS CAPTION:\n" + fig.Caption + "\n\n")
	}
	fmt.Fprintf(&b, "Size on the page: %.1f x %.1f cm.%s\n\n", rendered.WidthCM, rendered.HeightCM, measuredText(rendered))
	b.WriteString(`Check: does it show what the text and caption say, with the same names, symbols and order? Is every required element there? Is all text readable at this size? Do labels collide with each other, with lines or with shapes? Is anything cut off? Is the science right, for example does an arrow claim something the text rules out? Does it invent numbers or data?

` + figureChecks + "\n")
	return b.String()
}

// measuredText tells the validators a size they would otherwise guess from pixels.
func measuredText(f *renderedFigure) string {
	if f == nil || f.TextPt == 0 {
		return ""
	}
	return fmt.Sprintf(" Its text is measured at %.0f pt, in the app and the PDF alike; judge crowding, but don't estimate the size.", f.TextPt)
}

func (r *Run) finalCheckPrompt(a Agent, d *Draft, figs []*figureResult, withPDF bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "TASK: final-figure-check\nYou are %s. This is the last check before the proposal goes to the student: the attached images are its figures, rendered again from the finished document by the app's own engine.", a.Label())
	if withPDF {
		b.WriteString(" The attached PDF shows them in the page layout. Its line and page breaks differ a little from the app's.")
	}
	b.WriteString("\n\nTHE FINISHED PROPOSAL (LaTeX, figures included):\n<proposal>\n" + stripTikz(d.Body) + "\n</proposal>\n\nFIGURES IN THE ATTACHED ORDER:\n")
	for _, f := range figs {
		fmt.Fprintf(&b, "- Figure %d.%s Caption: %s\n", f.Spec.N, measuredText(f.Rendered), f.Spec.Caption)
	}
	b.WriteString(`
Judge the figures as a reader of the finished proposal. Does the text say anything the figures contradict? Does each caption describe its figure? Is each figure readable? Start each problem with "Figure N:".

` + figureChecks + "\n")
	return b.String()
}

// figureValidators is everyone on the panel but the drawer.
func (r *Run) figureValidators() []Agent {
	var out []Agent
	for _, key := range r.order {
		if key != r.cfg.drawer {
			out = append(out, r.agents[key])
		}
	}
	return out
}

// askVerdict asks a validator, once more if its reply is not valid JSON. A reply
// that cannot be read counts as not passing.
func (r *Run) askVerdict(ctx context.Context, a Agent, task, prompt string, files []string) *figureVerdict {
	var v figureVerdict
	out, err := r.askFiles(ctx, a, task, prompt, files)
	if err == nil {
		if err = decodeJSON(out, &v); err != nil {
			out, err = r.askFiles(ctx, a, task+"-retry", prompt+"\n\nIMPORTANT: your previous reply was not valid JSON. Reply with ONLY the JSON object.", files)
			if err == nil {
				err = decodeJSON(out, &v)
			}
		}
	}
	if err != nil {
		return &figureVerdict{Verdict: "fix", Problems: []string{a.Name() + " could not validate the figure: " + firstLine(err.Error())}}
	}
	return &v
}

// validate asks every validator at once and returns who objected to what.
func (r *Run) validate(ctx context.Context, validators []Agent, task string, prompt func(Agent) string, files func(Agent) []string) (bool, []string, map[string]*figureVerdict) {
	verdicts := map[string]*figureVerdict{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, a := range validators {
		wg.Add(1)
		go func(a Agent) {
			defer wg.Done()
			v := r.askVerdict(ctx, a, task, prompt(a), files(a))
			mu.Lock()
			verdicts[a.Name()] = v
			mu.Unlock()
		}(a)
	}
	wg.Wait()
	passed := len(validators) > 0
	var problems []string
	for _, a := range validators {
		v := verdicts[a.Name()]
		if !v.passed() {
			passed = false
			problems = append(problems, v.failures()...)
		}
	}
	return passed, dedupe(problems), verdicts
}

// drawFigure runs one figure through the gates until it passes or attempts run out.
func (r *Run) drawFigure(ctx context.Context, d *Draft, fig figureSpec, previous string, problems []string) *figureResult {
	drawer := r.agents[r.cfg.drawer]
	validators := r.figureValidators()
	dir := filepath.Join(r.out, "figures")
	name := fmt.Sprintf("figure-%d", fig.N)
	result := &figureResult{Spec: fig, Problems: problems}

	for attempt := 1; attempt <= r.cfg.figureAttempts; attempt++ {
		result.Attempts = attempt
		pic := previous
		if attempt == 1 && previous != "" && len(problems) == 0 {
			// A picture nobody has objected to goes through the gates as it is.
			r.logf("figure %d, attempt 1: checking the existing picture", fig.N)
		} else {
			r.logf("figure %d, attempt %d: %s draws", fig.N, attempt, drawer.Name())
			out, err := r.ask(ctx, drawer, "draw-figure", r.drawPrompt(drawer, d, fig, previous, problems), false)
			if err != nil {
				result.Problems = []string{"The drawer failed: " + firstLine(err.Error())}
				return result
			}
			m := tikzBlockRe.FindStringSubmatch(out)
			if m == nil {
				problems = []string{"The reply had no picture between <<<TIKZ and TIKZ>>>."}
				result.Problems = problems
				continue
			}
			pic = m[1]
			previous = pic
		}
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, name+".tex"), []byte(pic+"\n"), 0o644)

		// Gate 1 and 2: the source itself.
		problems = append(lintTikz(pic), r.formatTikzLint(pic)...)
		if len(problems) == 0 {
			if _, err := compileTeX(placeFigure(d, fig, pic).source()); err != nil {
				problems = []string{err.Error()}
			}
		}
		if len(problems) > 0 {
			r.logf("    rejected before rendering: %s", firstLine(problems[0]))
			result.Problems = problems
			continue
		}

		// Gate 3: the app's own engine, with the labels measured.
		rendered, err := r.render(ctx, figureSource(pic), dir, name)
		if err != nil {
			problems = []string{err.Error()}
			r.logf("    the app's engine refused it: %s", firstLine(err.Error()))
			result.Problems = problems
			continue
		}
		result.Rendered = rendered
		if len(rendered.Issues) > 0 {
			problems = rendered.Issues
			r.logf("    measured %d layout problems: %s", len(problems), firstLine(problems[0]))
			result.Problems = problems
			continue
		}

		// Gate 4: the other panelists look at the rendered image.
		r.logf("    %.1f x %.1f cm in the app's engine, validators look", rendered.WidthCM, rendered.HeightCM)
		passed, objections, verdicts := r.validate(ctx, validators, "validate-figure",
			func(a Agent) string { return r.validatePrompt(a, d, fig, rendered) },
			func(Agent) []string { return []string{rendered.PNG} })
		saveVerdicts(filepath.Join(dir, fmt.Sprintf("%s-attempt-%d.json", name, attempt)), verdicts)
		if passed {
			r.logf("figure %d passed on attempt %d", fig.N, attempt)
			result.Picture, result.Passed, result.Problems = pic, true, nil
			return result
		}
		problems = objections
		result.Problems = problems
		r.logf("    %d problems from the validators: %s", len(problems), firstLine(problems[0]))
	}
	return result
}

// placeFigure returns the draft with one placeholder replaced by the picture.
func placeFigure(d *Draft, fig figureSpec, pic string) *Draft {
	next := *d
	block := "\\begin{center}\n" + pic + "\n\\end{center}"
	next.Body = d.Body[:fig.start] + block + d.Body[fig.end:]
	return &next
}

// assemble places every passed figure, last first so earlier offsets stay right.
func assemble(d *Draft, results []*figureResult) *Draft {
	out := d
	for i := len(results) - 1; i >= 0; i-- {
		if results[i].Passed {
			out = placeFigure(out, results[i].Spec, results[i].Picture)
		}
	}
	return out
}

// drawFigures is the whole figure stage: draw and validate each figure, then the
// final check on the finished document. It returns the draft to publish.
func (r *Run) drawFigures(ctx context.Context, d *Draft) *Draft {
	specs := findFigures(d.Body)
	if len(specs) == 0 {
		r.logf("figures: no placeholders to draw")
		return d
	}
	r.logf("figures: %d to draw, %s draws, %s validate", len(specs), r.cfg.drawer, validatorNames(r.figureValidators()))
	var results []*figureResult
	for _, fig := range specs {
		_ = os.MkdirAll(filepath.Join(r.out, "figures"), 0o755)
		_ = os.WriteFile(filepath.Join(r.out, "figures", fmt.Sprintf("figure-%d.spec.txt", fig.N)), []byte(fig.Spec+"\n"), 0o644)
		// A figure that failed in an earlier run continues from its last picture and objections.
		var problems []string
		if b, err := os.ReadFile(filepath.Join(r.out, "figures", fmt.Sprintf("figure-%d.problems.txt", fig.N))); err == nil {
			problems = strings.Split(strings.TrimSpace(string(b)), "\n")
		}
		results = append(results, r.drawFigure(ctx, d, fig, r.figureSeeds[fig.N], problems))
	}

	// The final check, with one more round for figures it sends back.
	final := assemble(d, results)
	for round := 1; round <= 2; round++ {
		objections := r.finalFigureCheck(ctx, final, results)
		if len(objections) == 0 {
			break
		}
		for _, f := range results {
			mine := objectionsFor(objections, f.Spec.N, len(results))
			if !f.Passed || len(mine) == 0 {
				continue
			}
			if round == 1 {
				r.logf("figure %d: the final check sends it back: %s", f.Spec.N, firstLine(mine[0]))
				*f = *r.drawFigure(ctx, d, f.Spec, f.Picture, mine)
			} else {
				r.logf("figure %d: still objected to, it stays a placeholder", f.Spec.N)
				f.Passed, f.Problems = false, mine
			}
		}
		final = assemble(d, results)
	}

	r.reportFigures(results, final)
	return final
}

// finalFigureCheck validates the finished document: every picture in it must be
// byte for byte the validated one, the document must compile, each picture is
// drawn again from the document, and the validators look once more.
func (r *Run) finalFigureCheck(ctx context.Context, d *Draft, results []*figureResult) []string {
	var passed []*figureResult
	for _, f := range results {
		if f.Passed {
			passed = append(passed, f)
		}
	}
	if len(passed) == 0 {
		return nil
	}
	r.logf("final check: %d figures in the finished document", len(passed))
	source := d.source()
	var objections []string
	var images []string
	for _, f := range passed {
		if !strings.Contains(source, f.Picture) {
			objections = append(objections, fmt.Sprintf("Figure %d: the document does not hold the validated picture.", f.Spec.N))
			continue
		}
		rendered, err := r.render(ctx, figureSource(f.Picture), filepath.Join(r.out, "figures"), fmt.Sprintf("figure-%d-final", f.Spec.N))
		if err != nil {
			objections = append(objections, fmt.Sprintf("Figure %d: %s", f.Spec.N, err))
			continue
		}
		for _, issue := range rendered.Issues {
			objections = append(objections, fmt.Sprintf("Figure %d: %s", f.Spec.N, issue))
		}
		f.Rendered = rendered
		images = append(images, rendered.PNG)
	}
	if issues := checkDraft(d); len(issues) > 0 {
		for _, issue := range issues {
			r.logf("    document problem: %s", firstLine(issue))
		}
		objections = append(objections, "The finished document has LaTeX problems: "+strings.Join(issues, " "))
	}
	pdf := filepath.Join(r.out, "figures", "proposal-check.pdf")
	pages, err := compileTeXTo(source, pdf)
	if err != nil {
		objections = append(objections, "The finished document does not compile: "+err.Error())
	} else if pages > 0 {
		r.logf("    the document compiles to %d pages without its reference list", pages)
		if r.format().Pages > 0 && pages > r.format().Pages {
			r.logf("    warning: over %s in pdflatex; the app's layout differs", r.format().PageLimit)
			r.history = append(r.history, fmt.Sprintf("Warning: with its figures the document is %d pages in pdflatex, without the reference list.", pages))
		}
	}
	if len(objections) > 0 {
		return dedupe(objections)
	}

	ok, problems, verdicts := r.validate(ctx, r.figureValidators(), "final-figure-check",
		func(a Agent) string { return r.finalCheckPrompt(a, d, passed, wantsPDF(a) && pages > 0) },
		func(a Agent) []string {
			if wantsPDF(a) && pages > 0 {
				return append(append([]string(nil), images...), pdf)
			}
			return images
		})
	saveVerdicts(filepath.Join(r.out, "figures", "final-check.json"), verdicts)
	if ok {
		r.logf("final check passed")
		return nil
	}
	return problems
}

// wantsPDF: the claude CLI reads PDFs; codex only attaches images.
func wantsPDF(a Agent) bool {
	_, isClaude := a.(*ClaudeAgent)
	return isClaude
}

// objectionsFor keeps problems naming this figure. With one figure, all are its.
func objectionsFor(objections []string, n, total int) []string {
	if total == 1 {
		return objections
	}
	var mine []string
	prefix := fmt.Sprintf("Figure %d", n)
	for _, o := range objections {
		if strings.Contains(o, prefix) {
			mine = append(mine, o)
		}
	}
	return mine
}

func (r *Run) reportFigures(results []*figureResult, final *Draft) {
	var report strings.Builder
	report.WriteString("# Figures\n\n")
	dir := filepath.Join(r.out, "figures")
	for _, f := range results {
		problemsFile := filepath.Join(dir, fmt.Sprintf("figure-%d.problems.txt", f.Spec.N))
		if f.Passed {
			_ = os.Remove(problemsFile)
			line := fmt.Sprintf("Figure %d: passed every gate on attempt %d (%.1f x %.1f cm).", f.Spec.N, f.Attempts, f.Rendered.WidthCM, f.Rendered.HeightCM)
			r.logf("%s", line)
			r.history = append(r.history, line)
			fmt.Fprintf(&report, "- %s\n", line)
			continue
		}
		// Kept so that another -figures run can pick up here.
		if b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("figure-%d.tex", f.Spec.N))); err == nil {
			_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("figure-%d.seed.tex", f.Spec.N)), b, 0o644)
			_ = os.WriteFile(problemsFile, []byte(strings.Join(f.Problems, "\n")+"\n"), 0o644)
		}
		line := fmt.Sprintf("Figure %d: did NOT pass after %d attempts, so it stays a placeholder.", f.Spec.N, f.Attempts)
		r.logf("warning: %s", line)
		r.history = append(r.history, line)
		fmt.Fprintf(&report, "- %s\n", line)
		for _, p := range f.Problems {
			fmt.Fprintf(&report, "  - %s\n", p)
			r.logf("    %s", firstLine(p))
		}
	}
	_ = os.MkdirAll(filepath.Join(r.out, "figures"), 0o755)
	_ = os.WriteFile(filepath.Join(r.out, "figures", "report.md"), []byte(report.String()), 0o644)
	_ = final.save(r.out)
}

func saveVerdicts(path string, verdicts map[string]*figureVerdict) {
	if b, err := json.MarshalIndent(verdicts, "", "  "); err == nil {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, b, 0o644)
	}
}

func validatorNames(agents []Agent) string {
	names := make([]string, len(agents))
	for i, a := range agents {
		names[i] = a.Name()
	}
	return strings.Join(names, " and ")
}
