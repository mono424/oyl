package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// The panel writes LaTeX directly: no Markdown in between, so formulas reach
// TalkToBolo exactly as the writer typed them.

// Uses only the packages and commands of the student's existing TalkToBolo
// documents. The app prints the title, the author and the cited papers.
const texPreamble = `\documentclass[11pt,letterpaper]{article}
\usepackage[T1]{fontenc}
\usepackage[utf8]{inputenc}
\usepackage[margin=1in]{geometry}
\usepackage{mathptmx}
\usepackage{microtype}
\usepackage[hidelinks]{hyperref}
\usepackage{xcolor}
%s\newcommand{\placeholder}[1]{\textcolor{red}{\textit{#1}}}

\begin{document}
`

// texFormat is the output contract for every prompt that writes the proposal.
const texFormat = `Reply with ONLY these three parts, in this order:

TITLE: the specific proposal title, as plain text
<<<PAPERS
[{"cite_key": "stark2019", "authors": "Stark, Christian; Muller, Stefan", "title": "...", "year": "2019", "venue": "Biomedical Optics Express 10(12), 6340-6350", "url": "https://doi.org/..."}]
PAPERS>>>
<<<LATEX
\section{Specific Aims}
...
LATEX>>>

LaTeX rules:
- Write only the document body: no \documentclass, \title, \author or reference list. The app prints the title, the author and the cited papers.
- Use \section, \subsection, \textbf, \emph, itemize, enumerate, \href{url}{text}, \cite{key} and \placeholder{...}. Never Markdown.
- Every symbol and formula is LaTeX math. Never Unicode symbols: write $\mu_s'$, not a Greek letter typed directly.
- Keep a whole expression in ONE math span, with its number and unit: $\Delta\theta \geq 20\,\sigma_\theta$, $p_0 = \Gamma \mu_a F$, $0.7~\mathrm{mm}^{-1}$, $0.0004^\circ$, $\pm 20\%$. Never split one up ($\mu$s, 0.5$^\circ$, 5$\,\mu$m).
- Subscripts are real subscripts: $\mu_s'$, $\mu_a$, $p_0$, $K_D$, $\sigma_\theta$.
- Outside math, escape \%, \&, \#, \_.
- Cite only with \cite{key}, using keys from PAPERS. Cite every paper at least once.
- A paper with details you could not confirm carries "[verify]" in its venue.`

// newsViewsPreamble is the student's own two-column setup. The head prints the
// masthead, title and author, so the file stands alone and the app can print it as it is.
const newsViewsPreamble = `\documentclass[10pt,letterpaper,twocolumn]{article}
\usepackage[T1]{fontenc}
\usepackage[utf8]{inputenc}
\usepackage[margin=0.75in]{geometry}
\usepackage{mathptmx}
\usepackage{microtype}
\usepackage[hidelinks]{hyperref}
\usepackage{xcolor}
%s\newcommand{\placeholder}[1]{\textcolor{red}{\textit{#1}}}
\setlength{\columnsep}{0.25in}
\linespread{1.03}
\setcounter{secnumdepth}{0}

\begin{document}
`

const (
	headStart = "% head"
	headEnd   = "% end head"
	// The masthead's course and date line.
	mastheadLine = "BioE 163 | November 2026"
)

var headRe = regexp.MustCompile(`(?s)^\s*% head\n.*?\n% end head\s*`)

// newsViewsReply is the output contract for a News & Views article.
const newsViewsReply = `Reply with ONLY these parts, in this order:

TITLE: a short, catchy magazine headline, as plain text
KICKER: the field in capitals, two or three words, like BIOSENSORS, as plain text
STANDFIRST: two or three sentences, on this one line, with the promise, the catch and the proposed way forward
<<<PAPERS
[{"cite_key": "stark2019", "authors": "Stark, Christian; Muller, Stefan", "title": "...", "year": "2019", "venue": "Biomedical Optics Express 10(12), 6340-6350", "url": "https://doi.org/..."}]
PAPERS>>>
<<<LATEX
\section{Introduction}
...
%EXTENSION-START
\section{...}
...
%EXTENSION-END
\section{Conclusion}
...
LATEX>>>

LaTeX rules:
- Write only the document body: no \documentclass, \title, \author, masthead, standfirst or reference list. The tool and the app print those.
- Use \section, \textbf, \emph, itemize, enumerate, \href{url}{text}, \cite{key} and \placeholder{...}. Never Markdown.
- Every symbol and formula is LaTeX math. Never Unicode symbols: write $\mu_s'$, not a Greek letter typed directly.
- Keep a whole expression in ONE math span, with its number and unit: $\Delta\theta \geq 20\,\sigma_\theta$, $p_0 = \Gamma \mu_a F$, $0.7~\mathrm{mm}^{-1}$, $0.0004^\circ$, $\pm 20\%$. Never split one up ($\mu$s, 0.5$^\circ$, 5$\,\mu$m).
- Subscripts are real subscripts: $\mu_s'$, $\mu_a$, $p_0$, $K_D$, $\sigma_\theta$.
- Outside math, escape \%, \&, \#, \_. The lines %EXTENSION-START and %EXTENSION-END are the only exception.
- Cite only with \cite{key}, using keys from PAPERS. Cite every paper at least once.
- A paper with details you could not confirm carries "[verify]" in its venue.`

// Draft is one version of the proposal: its LaTeX body and the papers it cites.
// A News & Views article also has a kicker and a standfirst, which is how a draft says it is one.
// A CS 264 outline says so in Format, and keeps its references as BibTeX instead of Papers.
type Draft struct {
	Title      string  `json:"title"`
	Kicker     string  `json:"kicker,omitempty"`
	Standfirst string  `json:"standfirst,omitempty"`
	Author     string  `json:"author,omitempty"`
	Format     string  `json:"format,omitempty"`
	Papers     []Paper `json:"papers"`
	Bib        string  `json:"bibtex,omitempty"`
	Body       string  `json:"-"`
	// A paper in its own folder (-paper) keeps its preamble, and the whole .bib in Bib.
	Preamble   string   `json:"preamble,omitempty"`
	BibUpdate  string   `json:"-"` // the BibTeX the writer returned
	BibChanged []string `json:"-"` // keys it added or changed
}

// Paper is one reference, added to the document so the text can \cite it.
type Paper struct {
	CiteKey string `json:"cite_key"`
	Authors string `json:"authors"`
	Title   string `json:"title"`
	Year    string `json:"year"`
	Venue   string `json:"venue"`
	URL     string `json:"url"`
}

// source is the complete LaTeX document, as stored in TalkToBolo.
func (d *Draft) source() string {
	if d.Format == formatCS264 {
		return outlineSource(d)
	}
	if isPaperFormat(d.Format) {
		return paperSource(d)
	}
	tikz := ""
	if strings.Contains(d.Body, `\begin{tikzpicture}`) {
		tikz = "\\usepackage{tikz}\n\\usetikzlibrary{" + figureLibraries + "}\n"
	}
	if d.Kicker != "" {
		return fmt.Sprintf(newsViewsPreamble, tikz) + "\n" + d.head() + "\n\n" + strings.TrimSpace(d.Body) + "\n\n\\end{document}\n"
	}
	return fmt.Sprintf(texPreamble, tikz) + "\n" + strings.TrimSpace(d.Body) + "\n\n\\end{document}\n"
}

// head is the masthead, kicker, headline, author and standfirst, across both columns.
func (d *Draft) head() string {
	return strings.Join([]string{
		headStart,
		`\twocolumn[{%`,
		`\noindent\textcolor{red!70!black}{\textbf{NEWS \& VIEWS}}\hfill ` + mastheadLine + `\par\vspace{2pt}`,
		`\hrule\vspace{10pt}`,
		`\noindent ` + texEscape(strings.ToUpper(d.Kicker)) + `\par`,
		`\section*{` + texEscape(d.Title) + `}`,
		`\noindent ` + texEscape(d.Author) + `\par\vspace{6pt}`,
		`\noindent\textbf{` + d.Standfirst + `}\par\vspace{12pt}`,
		`}]`,
		headEnd,
	}, "\n")
}

var texSpecialRe = regexp.MustCompile(`(^|[^\\])([&%#_])`)

// texEscape makes plain text safe in LaTeX, leaving what is escaped already.
func texEscape(s string) string {
	return texSpecialRe.ReplaceAllString(s, `$1\$2`)
}

// text is the draft as the panel reads it, in the same form the writer replies in.
func (d *Draft) text() string {
	if isPaperFormat(d.Format) {
		return paperText(d)
	}
	if d.Format == formatCS264 {
		return fmt.Sprintf("TITLE: %s\n<<<BIBTEX\n%s\nBIBTEX>>>\n<<<LATEX\n%s\nLATEX>>>\n", d.Title, strings.TrimSpace(d.Bib), strings.TrimSpace(d.Body))
	}
	papers, _ := json.MarshalIndent(d.Papers, "", "  ")
	head := "TITLE: " + d.Title + "\n"
	if d.Kicker != "" || d.Standfirst != "" {
		head += "KICKER: " + d.Kicker + "\nSTANDFIRST: " + d.Standfirst + "\n"
	}
	return fmt.Sprintf("%s<<<PAPERS\n%s\nPAPERS>>>\n<<<LATEX\n%s\nLATEX>>>\n", head, papers, strings.TrimSpace(d.Body))
}

var (
	titleRe  = regexp.MustCompile(`(?m)^\s*TITLE:\s*(.+?)\s*$`)
	kickerRe = regexp.MustCompile(`(?m)^\s*KICKER:\s*(.+?)\s*$`)
	standRe  = regexp.MustCompile(`(?m)^\s*STANDFIRST:\s*(.+?)\s*$`)
	papersRe = regexp.MustCompile(`(?s)<<<PAPERS\s*(.*?)\s*PAPERS>>>`)
	latexRe  = regexp.MustCompile(`(?s)<<<LATEX\s*(.*?)\s*LATEX>>>`)
	bodyRe   = regexp.MustCompile(`(?s)\\begin\{document\}\s*(.*?)\s*\\end\{document\}`)
)

// parseDraft reads a model's reply.
func parseDraft(reply string) (*Draft, error) {
	title := titleRe.FindStringSubmatch(reply)
	papers := papersRe.FindStringSubmatch(reply)
	latex := latexRe.FindStringSubmatch(reply)
	if title == nil || papers == nil || latex == nil {
		return nil, errors.New("the reply lacks TITLE, PAPERS or LATEX")
	}
	d := &Draft{Title: title[1], Body: latex[1]}
	if m := kickerRe.FindStringSubmatch(reply); m != nil {
		d.Kicker = m[1]
	}
	if m := standRe.FindStringSubmatch(reply); m != nil {
		d.Standfirst = m[1]
	}
	if m := bodyRe.FindStringSubmatch(d.Body); m != nil {
		d.Body = m[1]
	}
	if err := json.Unmarshal([]byte(papers[1]), &d.Papers); err != nil {
		return nil, fmt.Errorf("PAPERS is not valid JSON: %w", err)
	}
	// Papers are plain text in the app, where a LaTeX en dash would print as two hyphens.
	for i := range d.Papers {
		d.Papers[i].Venue = strings.ReplaceAll(d.Papers[i].Venue, "--", "-")
	}
	return d, nil
}

// loadDraft reads a saved draft from a run directory.
func loadDraft(dir string) (*Draft, error) {
	meta, err := os.ReadFile(filepath.Join(dir, "proposal.json"))
	if err != nil {
		return nil, err
	}
	d := &Draft{}
	if err := json.Unmarshal(meta, d); err != nil {
		return nil, err
	}
	tex, err := os.ReadFile(filepath.Join(dir, "proposal.tex"))
	if err != nil {
		return nil, err
	}
	m := bodyRe.FindStringSubmatch(string(tex))
	if m == nil {
		return nil, errors.New("proposal.tex has no document body")
	}
	d.Body = headRe.ReplaceAllString(m[1], "")
	if isPaperFormat(d.Format) {
		d.Body = m[1]
		if b, err := os.ReadFile(filepath.Join(dir, "references.bib")); err == nil {
			d.Bib = string(b)
		}
	}
	if d.Format == formatCS264 {
		d.Body = stripOutlineFrame(d.Body)
		if d.Bib == "" {
			if b, err := os.ReadFile(filepath.Join(dir, "references.bib")); err == nil {
				d.Bib = strings.TrimSpace(strings.TrimPrefix(string(b), bibHeader))
			}
		}
	}
	return d, nil
}

func (d *Draft) save(dir string) error {
	meta, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "proposal.json"), meta, 0o644); err != nil {
		return err
	}
	if isPaperFormat(d.Format) {
		if err := os.WriteFile(filepath.Join(dir, "references.bib"), []byte(d.Bib), 0o644); err != nil {
			return err
		}
	}
	if d.Format == formatCS264 {
		// proposal.tex reads its references from here, so the run directory builds with latexmk.
		if err := os.WriteFile(filepath.Join(dir, "references.bib"), []byte(bibHeader+strings.TrimSpace(d.Bib)+"\n"), 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, "proposal.tex"), []byte(d.source()), 0o644)
}

var (
	texCiteRe    = regexp.MustCompile(`\\cite(?:\[[^\]]*\])?\{([^}]*)\}`)
	texHrefRe    = regexp.MustCompile(`\\href\{[^}]*\}`)
	texCommandRe = regexp.MustCompile(`\\[A-Za-z]+\*?`)
	texEnvRe     = regexp.MustCompile(`\\(begin|end)\{[^}]*\}`)
)

// texWords counts words in a body: a formula is one word, commands are none.
func texWords(body string) int {
	body = stripPlaceholders(extensionMarkRe.ReplaceAllString(stripTikz(body), ""))
	body = texEnvRe.ReplaceAllString(body, " ")
	body = texCiteRe.ReplaceAllString(body, " ")
	body = texHrefRe.ReplaceAllString(body, " ")
	var b strings.Builder
	inMath := false
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c == '\\' && i+1 < len(body) && !isLetter(body[i+1]):
			i++
			if !inMath {
				b.WriteByte(' ')
			}
		case c == '$':
			if !inMath {
				b.WriteString(" formula ")
			}
			inMath = !inMath
		case !inMath:
			b.WriteByte(c)
		}
	}
	plain := texCommandRe.ReplaceAllString(b.String(), " ")
	words := 0
	for _, f := range strings.Fields(strings.NewReplacer("{", " ", "}", " ", "~", " ").Replace(plain)) {
		// Punctuation left behind by a closing brace is not a word.
		if strings.IndexFunc(f, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 {
			words++
		}
	}
	return words
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

var (
	mdBoldRe    = regexp.MustCompile(`\*\*[^*\n]+\*\*`)
	mdHeadingRe = regexp.MustCompile(`(?m)^#{1,6}\s`)
	mdListRe    = regexp.MustCompile(`(?m)^\s*[-*]\s`)
	mdCiteRe    = regexp.MustCompile(`\[@[^\]]+\]`)
	numberCite  = regexp.MustCompile(`\[\d+(?:\s*[,-]\s*\d+)*\]`)
	refListRe   = regexp.MustCompile(`\\begin\{thebibliography\}|\\bibliography\{|\\section\*?\{(References|Bibliography)\}`)
	wholeDocRe  = regexp.MustCompile(`\\documentclass|\\begin\{document\}|\\maketitle`)
)

// checkDraft lists what would render wrongly or fail. An empty list means the
// LaTeX is safe to publish.
func checkDraft(d *Draft) []string {
	if d.Format == formatCS264 {
		return checkOutline(d)
	}
	if isPaperFormat(d.Format) {
		return checkPaper(d)
	}
	var issues []string
	add := func(format string, args ...any) { issues = append(issues, fmt.Sprintf(format, args...)) }

	if strings.TrimSpace(d.Title) == "" {
		add("The title is empty.")
	}
	// Pictures have their own checks (lintTikz): their syntax is not running text.
	body := extensionMarkRe.ReplaceAllString(stripTikz(d.Body), "")
	if strings.TrimSpace(body) == "" {
		add("The LaTeX body is empty.")
	}
	if wholeDocRe.MatchString(body) {
		add("Write only the document body, without \\documentclass, \\begin{document} or \\maketitle.")
	}
	if refListRe.MatchString(body) {
		add("Remove the reference list: list the papers in PAPERS, and the app prints them.")
	}
	for name, re := range map[string]*regexp.Regexp{"**bold**": mdBoldRe, "# headings": mdHeadingRe, "- lists": mdListRe, "[@key] citations": mdCiteRe} {
		if m := re.FindString(body); m != "" {
			add("Markdown %s found (%q): write LaTeX.", name, strings.TrimSpace(m))
		}
	}
	if m := numberCite.FindString(body); m != "" {
		add("Numbered citation %q: cite with \\cite{key}.", m)
	}

	// The reference keys.
	keys := map[string]bool{}
	for _, p := range d.Papers {
		if p.CiteKey == "" || strings.ContainsAny(p.CiteKey, " ,{}") {
			add("Paper %q has an unusable cite_key %q.", p.Title, p.CiteKey)
		}
		if keys[p.CiteKey] {
			add("Two papers share the cite_key %q.", p.CiteKey)
		}
		keys[p.CiteKey] = true
	}
	cited := map[string]bool{}
	for _, m := range texCiteRe.FindAllStringSubmatch(body, -1) {
		for _, k := range strings.Split(m[1], ",") {
			k = strings.TrimSpace(k)
			cited[k] = true
			if !keys[k] {
				add("\\cite{%s} has no paper in PAPERS.", k)
			}
		}
	}
	for _, p := range d.Papers {
		if !cited[p.CiteKey] {
			add("Paper %s is never cited: cite it or remove it from PAPERS.", p.CiteKey)
		}
	}

	issues = append(issues, checkMath(body)...)
	issues = append(issues, checkMath(d.Standfirst)...)
	return issues
}

// checkMath walks the body once, tracking whether it is inside a formula.
func checkMath(body string) []string {
	var issues []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			issues = append(issues, s)
		}
	}
	// Keys and URLs may hold characters that are special in running text.
	body = texCiteRe.ReplaceAllStringFunc(body, func(m string) string { return strings.Repeat(" ", len(m)) })
	body = texHrefRe.ReplaceAllStringFunc(body, func(m string) string { return strings.Repeat(" ", len(m)) })

	runes := []rune(body)
	context := func(i int) string {
		lo, hi := i-18, i+18
		if lo < 0 {
			lo = 0
		}
		if hi > len(runes) {
			hi = len(runes)
		}
		return strings.TrimSpace(strings.ReplaceAll(string(runes[lo:hi]), "\n", " "))
	}
	wordRune := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	inMath := false
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\':
			i++
		case r == '$':
			touching := false
			if !inMath && i > 0 && wordRune(runes[i-1]) {
				touching = true
			}
			if inMath && i+1 < len(runes) && wordRune(runes[i+1]) {
				touching = true
			}
			if touching {
				add(fmt.Sprintf("A formula touches a letter or digit near %q: put the whole expression, with its number and unit, in one math span.", context(i)))
			}
			inMath = !inMath
		case isMathSymbol(r):
			add(fmt.Sprintf("The character %q near %q must be written as a LaTeX command in math mode.", string(r), context(i)))
		case !inMath && strings.ContainsRune("_^&#%", r):
			add(fmt.Sprintf("Unescaped %q outside a formula near %q: escape it or put it in math mode.", string(r), context(i)))
		}
	}
	if inMath {
		add("A formula is never closed: the number of $ is odd.")
	}
	return issues
}

// isMathSymbol reports characters that belong in LaTeX commands, not in the source.
func isMathSymbol(r rune) bool {
	switch {
	case r >= 0x0370 && r <= 0x03FF, // Greek
		r >= 0x0300 && r <= 0x036F, // combining marks, as in a hat over R
		r >= 0x2070 && r <= 0x209F, // superscripts and subscripts
		r >= 0x2190 && r <= 0x21FF, // arrows
		r >= 0x2200 && r <= 0x22FF: // math operators
		return true
	}
	return strings.ContainsRune("µ°±×÷·¹²³′″‰", r)
}

// compileTeX runs pdflatex when it is installed, as a last check on the syntax.
// It returns the page count without the reference list, or 0 when not checked.
func compileTeX(source string) (int, error) { return compileTeXTo(source, "") }

// compileTeXTo is compileTeX that also keeps the PDF, when pdf is not empty.
func compileTeXTo(source, pdf string) (int, error) {
	out, err := runPDFLatex(source, pdf)
	if err != nil {
		return 0, err
	}
	return outputPages(out), nil
}

// pageFill is how far a compiled document runs.
type pageFill struct {
	Pages        int
	Used, Height float64 // points used on the last page, and a page's text height
}

var pageFillRe = regexp.MustCompile(`PAGEFILL ([\d.]+)pt ([\d.]+)pt`)

// measureTeX compiles the document and measures it. Zero pages means pdflatex could not tell.
func measureTeX(source string) (pageFill, error) {
	return measureTeXWithBib(source, "")
}

// measureTeXWithBib compiles the document (running bibtex and a second pdflatex pass when
// bib is non-empty and bibtex is installed) and measures its page count and last-page fill.
func measureTeXWithBib(source, bib string) (pageFill, error) {
	marked := strings.Replace(source, `\end{document}`, `\par\typeout{PAGEFILL \the\pagetotal\space\the\textheight}\end{document}`, 1)
	out, err := runPDFLatexWithBib(marked, bib, "")
	if err != nil {
		return pageFill{}, err
	}
	fill := pageFill{Pages: outputPages(out)}
	if m := pageFillRe.FindSubmatch(out); m != nil {
		fmt.Sscan(string(m[1]), &fill.Used)
		fmt.Sscan(string(m[2]), &fill.Height)
	}
	return fill, nil
}

// texSearchDirs are folders pdflatex also searches: the paper's own, in paper mode.
var texSearchDirs []string

// texExtraAssets are embedded template support files (.sty, .bst) copied into the
// temporary compile directory when a template requires them (e.g. ICLR).
var texExtraAssets map[string]string

// runPDFLatex returns pdflatex's output. No output and no error means it could not run,
// which is not the draft's fault.
func runPDFLatex(source, pdf string) ([]byte, error) {
	return runPDFLatexWithBib(source, "", pdf)
}

func runPDFLatexWithBib(source, bib, pdf string) ([]byte, error) {
	bin, err := exec.LookPath("pdflatex")
	if err != nil {
		return nil, nil
	}
	dir, err := mkdirTemp("proposal-tex-")
	if err != nil {
		return nil, nil
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "p.tex"), []byte(compileView(source)), 0o644); err != nil {
		return nil, nil
	}
	for name, content := range texExtraAssets {
		_ = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	}
	if strings.TrimSpace(bib) != "" {
		bibName := "references.bib"
		if m := bibliographyRe.FindStringSubmatch(stripComments(source)); m != nil {
			first, _, _ := strings.Cut(m[1], ",")
			if first = strings.TrimSpace(first); first != "" {
				if !strings.HasSuffix(first, ".bib") {
					first += ".bib"
				}
				bibName = filepath.Base(first)
			}
		}
		_ = os.WriteFile(filepath.Join(dir, bibName), []byte(bib), 0o644)
	}
	runOne := func() ([]byte, error) {
		cmd := exec.Command(bin, "-interaction=nonstopmode", "-halt-on-error", "p.tex")
		cmd.Dir = dir
		if len(texSearchDirs) > 0 {
			// A paper's own files (\input, figures, classes) are found where the paper is.
			cmd.Env = append(os.Environ(), "TEXINPUTS="+strings.Join(texSearchDirs, string(os.PathListSeparator))+string(os.PathListSeparator))
		}
		return cmd.CombinedOutput()
	}
	out, runErr := runOne()
	if runErr != nil {
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "!") {
				return nil, fmt.Errorf("pdflatex: %s", strings.TrimSpace(line))
			}
		}
		// A broken or partial TeX install is not the draft's fault.
		return nil, nil
	}
	// Resolve citations and cross-references when a .bib was provided.
	if strings.TrimSpace(bib) != "" {
		if bibtexBin, err := exec.LookPath("bibtex"); err == nil {
			if aux, err := os.ReadFile(filepath.Join(dir, "p.aux")); err == nil && strings.Contains(string(aux), `\bibdata`) {
				bcmd := exec.Command(bibtexBin, "p")
				bcmd.Dir = dir
				_ = bcmd.Run()
				if out2, err2 := runOne(); err2 == nil {
					out = out2
				}
				if out3, err3 := runOne(); err3 == nil {
					out = out3
				}
			}
		}
	}
	if pdf != "" {
		if b, err := os.ReadFile(filepath.Join(dir, "p.pdf")); err == nil {
			_ = os.MkdirAll(filepath.Dir(pdf), 0o755)
			_ = os.WriteFile(pdf, b, 0o644)
		}
	}
	return out, nil
}

func outputPages(out []byte) int {
	pages := 0
	if m := regexp.MustCompile(`Output written on .*\((\d+) pages?`).FindSubmatch(out); m != nil {
		fmt.Sscan(string(m[1]), &pages)
	}
	return pages
}
