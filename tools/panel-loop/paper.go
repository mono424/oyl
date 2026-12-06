package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Paper mode (-paper DIR) improves a LaTeX paper in its own folder, for Oyl. The paper's
// main file is the starting draft; its preamble stays as the student wrote it (unless
// -template changes the class), and the panel works on the document body and the BibTeX.
// Every new best version is written back into the main file and its .bib at once, so
// stopping the run at any moment leaves the best so far in the paper.

//go:embed guide/paper_guide.md
var paperGuide string

//go:embed templates/iclr/iclr2027_conference.sty
var iclrSty string

//go:embed templates/iclr/iclr2027_conference.bst
var iclrBst string

const (
	formatPaper      = "paper"
	formatCS264Paper = "cs264-paper"
	// paperReplyMarker tells the dry-run agent that a prompt asks for a paper.
	paperReplyMarker = "the document body, from the line after \\begin{document}"
)

func isPaperFormat(key string) bool { return key == formatPaper || key == formatCS264Paper }

// paperReply is the output contract for every prompt that writes the paper.
const paperReply = `Reply with ONLY these three parts, in this order:

TITLE: the paper's title, as plain text
<<<BIBTEX
@inproceedings{padhye2019zest,
  author    = {Padhye, Rohan and Lemieux, Caroline and Sen, Koushik and Papadakis, Mike and Le Traon, Yves},
  title     = {Semantic Fuzzing with {Zest}},
  booktitle = {Proceedings of the 28th ACM SIGSOFT International Symposium on Software Testing and Analysis (ISSTA)},
  year      = {2019}
}
BIBTEX>>>
<<<LATEX
` + `(` + paperReplyMarker + ` to the line before \end{document})` + `
LATEX>>>

LaTeX rules:
- LATEX is ` + paperReplyMarker + ` to the line before \end{document}, complete: keep \maketitle, the abstract, \bibliographystyle and \bibliography lines where the paper has them. Never write \documentclass, \usepackage or \begin{document}: the preamble is fixed, so use only its packages and macros.
- Every symbol and formula is LaTeX math. Outside math and verbatim, escape \%, \&, \#, \_.
- Cite only with keys from BIBTEX or from the student's .bib file. Never Markdown.
- BIBTEX: every entry the body cites, with author, title, venue (journal or booktitle) and year, plus doi or url when you checked them. Entries you leave out stay in the student's .bib file as they are, so copy existing entries exactly unless you fix them. An entry whose details you could not confirm gets note = {[verify]}. Escape & as \& inside fields.`

var paperLenses = []skepticLens{
	{"claims against evidence", "List the paper's claims, in the abstract, introduction and conclusion first. For each, find the evidence in the paper: a result, a proof, a citation, a figure or a table. Name every claim that is bigger than its evidence, every number that appears without a source, and every statement of planned work written as if it were done."},
	{"methodology and statistics", "Would the method and the experiments convince a careful reviewer? Look for baselines that do not isolate the claimed effect, missing ablations, too few repetitions of random experiments, missing statistics or effect sizes, unstated budgets, settings or seeds, tuning on the evaluation data, and conclusions that do not follow from the numbers."},
	{"related work", "Use web search. Find the closest prior work the paper does not cite or compares unfairly, and check that every cited work exists with the given authors, venue and year and says what the paper claims. Name missing work with a reference you verified, and say what the paper must state to stay new against it."},
	{"clarity for the target reader", "Read as a reviewer of the venue named in the student's requirements, or of a strong venue in the field. Is the problem precise in the first paragraphs, and the insight one sentence? Where does the prose turn vague, padded or hard to follow? Which sentence would a reviewer read twice? Point at filler, hype and repetition to cut."},
	{"logic and consistency", "Do the abstract, introduction, method, results, discussion and conclusion state the same claims with the same numbers? Hunt for terms used before they are defined, notation that changes, numbers that disagree between text, tables and figures, and steps that assume what they should show."},
	{"threats and limitations", "What would make a reader distrust the results? Internal validity (setup, implementation, tuning), external validity (subjects, scale, generality) and construct validity (does the metric measure the claim). Is each threat stated with what was done about it, or honestly left open?"},
}

var paperFormat = articleFormat{
	Key:           formatPaper,
	Name:          "research paper",
	Noun:          "paper",
	Length:        "a length that suits the venue",
	PageLimit:     "a length that suits the venue",
	PointsPerLine: 13.6,
	WordsPerLine:  14,
	Guide:         paperGuide,
	Structure: `- This is the student's research paper: keep its structure, sections, labels, figures, tables, equations, algorithms and citations, and change what a review asks for, not what works.
- Write whole paragraphs of plain, precise, specific prose, in the author's voice and terms. No filler, hedging, hype or throat-clearing ("delve", "crucial", "pivotal", "novel" as praise, "leverage", "seamless"), no em dashes, no rhetorical questions.
- Every claim is backed by evidence in the paper: a result, a proof, a citation, a figure or a table. Claims are no bigger than the evidence, and the abstract, introduction and conclusion state the same claims as the results.
- Never invent data, results or references. A number or fact the paper does not have stays missing: say so plainly, or use \todo{...} when the preamble defines it.
- Existing figures and pictures (TikZ, \includegraphics) stay as they are unless a review asks to change them; draw no new ones.`,
	Budget:       func(int) string { return "" },
	Keep:         "every result, every claim with its evidence, the figures, tables, equations, definitions and algorithms, and the citations",
	CutFirst:     "repetition, filler, background the venue's reader knows and long transitions",
	Expand:       "develop the evaluation and the discussion of the results.",
	ReviewChecks: "is the problem precise and the contribution clear and new against related work; are the claims backed by the evidence in the paper; is the method sound and is the evaluation convincing (baselines, ablations, repeated trials, statistics, threats); is related work complete and fairly compared; is the writing plain, precise and free of filler and hype; do the abstract, introduction and conclusion agree with the results; do the figures and tables support the text; are the references credible; does it meet the student's requirements.",
	ReviewScores: `{"contribution": 0, "soundness": 0, "evidence": 0, "related_work": 0, "clarity": 0, "requirements": 0}`,
	Rubric: []criterion{
		{"contribution", 0.20, "a clear, important problem and a contribution that is new against the closest work"},
		{"soundness", 0.20, "the method is correct and its stated guarantees hold"},
		{"evidence", 0.25, "every claim is backed by the paper's results, proofs or citations; the evaluation has baselines, ablations and statistics where they apply; no claim is bigger than its evidence"},
		{"related_work", 0.10, "complete, fair and precise about the difference"},
		{"clarity", 0.15, "plain, precise prose a reviewer of the venue follows on first reading; no filler or hype"},
		{"requirements", 0.10, "meets the student's requirements: venue, form, length and focus"},
	},
	Lenses:       paperLenses,
	Reply:        paperReply,
	Paper:        true,
	System:       "You are %s, a member of an expert panel (Astra, Opus, Fable) that improves a researcher's paper until a careful program committee would accept it. Be rigorous, specific and honest; never invent data, results or references. Write plain, precise prose with no filler or hype. Follow the output format requested in each message exactly.",
	EvaluateAs:   "acting as a careful program-committee reviewer of the venue in the student's requirements",
	EvaluateHard: "Judge soundness hard: claims without evidence, evaluations without baselines or statistics, and novelty that prior work already covers are fatal flaws.",
	ReviewAs:     "Review this paper as a careful program-committee reviewer of the venue named in the student's requirements would, or as a reviewer of a strong venue in its field when none is named. Judge what it claims, how well the evidence supports it, and how clearly it is written.",
	JudgeFor:     "Say which one a careful reviewer of the venue would rather accept.",
	JudgeExtra:   "- requirements: the version that better meets the student's requirements wins a close call. A version that invents data, results or references has not improved, however well it reads.\n",
	RefereeRule:  "Reject a fix that would invent data, results or references.\n",
	RepairIntro:  "This paper does not compile or breaks one of its rules. Fix exactly these problems and change nothing else.",
	RepairNote:   "Keep the prose plain and precise: when the fixes make a passage dense, simplify it instead of compressing it.",
	ExploreHint:  "",
	IdeaRule:     "",
}

var cs264PaperFormat = articleFormat{
	Key:            formatCS264Paper,
	Name:           "CS 264 final project paper",
	Noun:           "paper",
	Length:         "at most 10 pages excluding references",
	PageLimit:      "10 pages excluding references",
	Pages:          10,
	PointsPerLine:  12,
	WordsPerLine:   8,
	FigureWidthCM:  16,
	FigureHeightCM: 7,
	GuideFile:      cs264PaperGuideFile,
	Structure: `- This is the CS 264 final project PAPER in full prose, a PL/SE research paper a PLDI/ICSE/FSE program committee could accept. Write whole paragraphs, not a bullet outline: lists only where a paper enumerates (contributions, research questions, threats).
- Plain, precise, specific sentences, one idea per sentence. No filler, hedging, hype or throat-clearing ("delve", "crucial", "pivotal", "novel" as praise, "leverage", "seamless", "robust" as filler), no em dashes, no rhetorical questions. Prof. Sen penalises AI slop hard.
- Sections, in this order: abstract, Introduction (context, problem, why existing tools fall short, the insight, numbered contributions the evaluation answers, research questions RQ1...), Background, Motivating Example, Approach (system model, definitions, tables, algorithms), Implementation, Evaluation (setup: subjects, configurations, budgets, trials, statistics; then one subsection per research question), Related Work (grouped; each group ends with how this work differs), Threats to Validity (internal, external, construct), Conclusion.
- When the current text is an outline, every bullet's claim and evidence carries over into the prose: citations, tables, figures, algorithms, definitions and numbers.
- Results: a number about measured behaviour appears only if it is in the results files; anything else is \todo{what number goes here, and which experiment gives it}. Plots of results only as \includegraphics of a results figure; generated tables as \input of a results table, inside table environments.
- Existing figures and TikZ pictures stay as they are; draw no new ones. The student is the only author: no teammate.`,
	Budget:       func(int) string { return "" },
	Keep:         "the worked-out design (definitions, tables, algorithms), every research question with its metric, baseline and statistic, every result number from the results files, and the references",
	CutFirst:     "repetition, filler, sentences that restate a table or a definition, and background a PL/SE reader knows",
	Expand:       "give every research question its setup, metric, baseline, statistic and result, and every threat its mitigation.",
	ReviewChecks: "is it a paper in clear, precise prose (not an outline, no AI slop) that Prof. Sen would grade highly; is the problem precise and does the insight go beyond FuzzFactory, IJON, Mallory, Modulo and ER-pi; is the feedback design sound (rewards the schedules that lead to bugs, aggregation idempotent and order-insensitive, an oracle that cannot raise false alarms, a reducer that keeps the same bug); do the research questions, baselines, ablations, trials, budgets and statistics follow Klees et al. 2018; is every result number in the results files and every missing one a \\todo{}; are the threats to validity honest and mitigated; is related work complete and fairly compared; are the contributions and claims precise, falsifiable and backed by the evaluation; does it fit the page limit; is the BibTeX credible; does it meet the student's requirements.",
	ReviewScores: `{"novelty": 0, "soundness": 0, "evaluation": 0, "related_work": 0, "claims_and_clarity": 0, "writing": 0}`,
	Rubric: []criterion{
		{"novelty", 0.25, "a clear, defensible advance over FuzzFactory, PerfFuzz, Zest, IJON, Mallory, Modulo, ER-pi and model-guided fuzzing, stated as one insight"},
		{"soundness", 0.20, "the feedback, oracles and reducer are designed correctly: they reward the right inputs, cannot raise false alarms, and their stated guarantees hold"},
		{"evaluation", 0.25, "research questions answered by experiments with baselines, ablations, repeated trials, stated budgets and statistics as Klees et al. 2018 ask; no number without a results file"},
		{"course_fit", 0.10, "builds on CS 264 techniques (feedback-directed fuzzing, FuzzFactory waypoints, Zest generators, delta debugging) correctly, toward a publishable result"},
		{"feasibility", 0.05, "what it reports one student built and evaluated"},
		{"writing", 0.15, "plain, precise prose a PL/SE reviewer follows on first reading; claims no bigger than the evidence; no filler, hype or AI slop"},
	},
	Reply:        paperReply,
	Paper:        true,
	System:       "You are %s, a member of an expert panel (Astra, Opus, Fable) that helps a UC Berkeley CS 264 (Program Analysis for Software Engineering) student write the final project paper: a PL/SE research paper in plain, precise prose, with results only from the student's results files and references that were checked. Be rigorous, specific and honest; never invent data, results or references. Follow the output format requested in each message exactly.",
	EvaluateAs:   "acting as a strict reviewer for Prof. Sen (CS 264) and for a PLDI/ICSE/FSE program committee",
	EvaluateHard: "Judge soundness hard: feedback that rewards the wrong inputs, oracles that cannot fail or raise false alarms, evaluations without baselines or repeated trials, and novelty that FuzzFactory, IJON, Mallory, Modulo or ER-pi already cover are fatal flaws.",
	ReviewAs:     "Review this paper twice over: as Prof. Koushik Sen would grade the CS 264 final project paper (he co-wrote FuzzFactory, PerfFuzz and Zest, asks for something new that is publishable, and penalises AI slop), and as a PLDI/ICSE/FSE program-committee reviewer would judge it.",
	JudgeFor:     "Say which one Prof. Sen would grade higher and a PLDI/ICSE/FSE program committee would rather accept.",
	JudgeExtra:   "- writing: plain, precise prose. A version that adds a number the results files do not contain, invents data, turns paragraphs back into bullets or adds filler has not improved.\n- requirements: the version that better meets the student's requirements wins a close call.\n",
	RefereeRule:  "Uphold, without debate, an objection that a result number is in no results file. Reject a fix that would add a result number the results files do not contain or invent data: a missing number becomes a \\todo{} placeholder.\n",
	RepairIntro:  "This paper does not compile or breaks the paper's rules (results only from the results files, the required sections, the student as the only author). Fix exactly these problems and change nothing else.",
	RepairNote:   "Keep it plain, precise prose; a result number only from the results files, otherwise \\todo{}.",
	ExploreHint:  cs264Format.ExploreHint,
	IdeaRule:     cs264Format.IdeaRule,
	IdeaSchema:   cs264Format.IdeaSchema,
}

func init() {
	// The CS 264 lenses, read for a paper instead of an outline.
	repl := strings.NewReplacer("the outline does not cite", "the paper does not cite", "says what the outline claims", "says what the paper claims",
		"Ask for bullets, never for prose.", "Ask for plain, precise prose, and point at filler and hype to cut.", "Is the problem precise in the first bullets of the introduction?", "Is the problem precise in the first paragraphs of the introduction?")
	for _, l := range cs264Format.Lenses {
		cs264PaperFormat.Lenses = append(cs264PaperFormat.Lenses, skepticLens{l.Name, repl.Replace(l.Brief)})
	}
	formats[paperFormat.Key] = &paperFormat
	formats[cs264PaperFormat.Key] = &cs264PaperFormat
}

// ---------- the paper on disk ----------

// paperFiles is the student's paper: where it is and what it started as.
type paperFiles struct {
	Dir, Main, BibPath string
	Preamble           string // the preamble the panel works with (the student's, or a template's)
	OrigPreamble       string
	Bib                string // the .bib file as it was
	Title, Author      string
	Body               string // the starting body
}

var (
	twoColumnRe   = regexp.MustCompile(`\\documentclass\s*\[[^\]]*twocolumn|\{acmart\}|\{IEEEtran\}`)
	bibResourceRe = regexp.MustCompile(`\\addbibresource(?:\[[^\]]*\])?\{([^}]*)\}`)
	docClassRe    = regexp.MustCompile(`(?m)^[^%\n]*\\documentclass`)
)

// findMain is the paper's main file: -main, else main.tex, else the only .tex with \documentclass.
func findMain(dir, main string) (string, error) {
	if main != "" {
		if !filepath.IsAbs(main) {
			main = filepath.Join(dir, main)
		}
		if _, err := os.Stat(main); err != nil {
			return "", fmt.Errorf("-main: %w", err)
		}
		return main, nil
	}
	if p := filepath.Join(dir, "main.tex"); fileExists(p) {
		return p, nil
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.tex"))
	var mains []string
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil && docClassRe.Match(b) {
			mains = append(mains, p)
		}
	}
	switch len(mains) {
	case 0:
		return "", fmt.Errorf("%s has no main.tex and no .tex file with \\documentclass: pass -main", dir)
	case 1:
		return mains[0], nil
	}
	var names []string
	for _, m := range mains {
		names = append(names, filepath.Base(m))
	}
	return "", fmt.Errorf("%s has several main files (%s): pass -main", dir, strings.Join(names, ", "))
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// loadPaper reads the main file and its BibTeX.
func loadPaper(dir, main string) (*paperFiles, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	main, err = findMain(abs, main)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(main)
	if err != nil {
		return nil, err
	}
	src := string(b)
	begin := strings.Index(src, `\begin{document}`)
	end := strings.LastIndex(src, `\end{document}`)
	if begin < 0 || end < begin {
		return nil, fmt.Errorf("%s has no \\begin{document} ... \\end{document}", main)
	}
	p := &paperFiles{Dir: abs, Main: main, Preamble: src[:begin], OrigPreamble: src[:begin]}
	p.Body = strings.Trim(src[begin+len(`\begin{document}`):end], "\n")
	p.Title = plainTitle(texArg(p.Preamble, `\title`))
	if p.Title == "" {
		p.Title = plainTitle(texArg(p.Body, `\title`))
	}
	p.Author = texArg(p.Preamble, `\author`)
	if p.Author == "" {
		p.Author = texArg(p.Body, `\author`)
	}
	name := ""
	if m := bibliographyRe.FindStringSubmatch(stripComments(p.Body)); m != nil {
		name, _, _ = strings.Cut(m[1], ",")
	} else if m := bibliographyRe.FindStringSubmatch(stripComments(p.Preamble)); m != nil {
		name, _, _ = strings.Cut(m[1], ",")
	} else if m := bibResourceRe.FindStringSubmatch(stripComments(p.Preamble)); m != nil {
		name = m[1]
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "references"
	}
	if !strings.HasSuffix(name, ".bib") {
		name += ".bib"
	}
	p.BibPath = filepath.Join(filepath.Dir(main), name)
	if bib, err := os.ReadFile(p.BibPath); err == nil {
		p.Bib = string(bib)
	}
	return p, nil
}

// texArg is the argument of the first command in s, or "".
func texArg(s, command string) string {
	clean := stripComments(s)
	re := regexp.MustCompile(regexp.QuoteMeta(command) + `\*?\s*(?:\[[^\]]*\])?\s*\{`)
	loc := re.FindStringIndex(clean)
	if loc == nil {
		return ""
	}
	arg, _, ok := braceArg(clean, loc[1]-1)
	if !ok {
		return ""
	}
	return arg
}

// plainTitle is a \title argument as text: its first line, without commands.
func plainTitle(arg string) string {
	arg, _, _ = strings.Cut(arg, `\\`)
	return strings.TrimSpace(strings.Join(strings.Fields(strings.NewReplacer("{", "", "}", "", "~", " ").Replace(texCommandRe.ReplaceAllString(arg, " "))), " "))
}

// paperSource is the complete document of a paper-mode draft.
func paperSource(d *Draft) string {
	preamble := d.Preamble
	if d.Title != "" {
		if loc := regexp.MustCompile(`\\title\s*\{`).FindStringIndex(preamble); loc != nil {
			if arg, end, ok := braceArg(preamble, loc[1]-1); ok && plainTitle(arg) != d.Title {
				preamble = preamble[:loc[1]] + d.Title + "}" + preamble[end:]
			}
		}
	}
	return strings.TrimRight(preamble, "\n") + "\n\\begin{document}\n" + strings.Trim(d.Body, "\n") + "\n\\end{document}\n"
}

// paperText is a paper-mode draft as the panel reads it: the entries the body cites.
func paperText(d *Draft) string {
	return fmt.Sprintf("TITLE: %s\n<<<BIBTEX\n%s\nBIBTEX>>>\n<<<LATEX\n%s\nLATEX>>>\n", d.Title, strings.TrimSpace(citedBib(d.Bib, d.Body)), strings.Trim(d.Body, "\n"))
}

var paperCiteRe = regexp.MustCompile(`\\(?:cite|citep|citet|citeauthor|citeyear|citealp|citealt|parencite|textcite|autocite|footcite|nocite)\*?(?:\[[^\]]*\]){0,2}\{([^}]*)\}`)

// citedKeys are the keys the body cites.
func citedKeys(body string) map[string]bool {
	keys := map[string]bool{}
	for _, m := range paperCiteRe.FindAllStringSubmatch(stripComments(body), -1) {
		for _, k := range strings.Split(m[1], ",") {
			if k = strings.TrimSpace(k); k != "" && k != "*" {
				keys[k] = true
			}
		}
	}
	return keys
}

// ---------- BibTeX, entry by entry ----------

// bibChunk is an entry (Key set) or the text between entries.
type bibChunk struct{ Key, Raw string }

// splitBib cuts BibTeX into entries and what lies between them, so it can be put back together.
func splitBib(bib string) []bibChunk {
	var out []bibChunk
	last := 0
	for i := 0; i < len(bib); i++ {
		if bib[i] == '%' {
			for i < len(bib) && bib[i] != '\n' {
				i++
			}
			continue
		}
		if bib[i] != '@' {
			continue
		}
		j := i + 1
		for j < len(bib) && isLetter(bib[j]) {
			j++
		}
		typ := strings.ToLower(bib[i+1 : j])
		for j < len(bib) && strings.ContainsRune(" \t\r\n", rune(bib[j])) {
			j++
		}
		if j >= len(bib) || bib[j] != '{' {
			continue
		}
		inner, end, ok := braceArg(bib, j)
		if !ok {
			break
		}
		if i > last {
			out = append(out, bibChunk{Raw: bib[last:i]})
		}
		key := ""
		if typ != "comment" && typ != "preamble" && typ != "string" {
			k, _, _ := strings.Cut(inner, ",")
			key = strings.TrimSpace(k)
		}
		out = append(out, bibChunk{Key: key, Raw: bib[i:end]})
		last, i = end, end-1
	}
	if last < len(bib) {
		out = append(out, bibChunk{Raw: bib[last:]})
	}
	return out
}

func normalBib(s string) string { return strings.Join(strings.Fields(s), " ") }

// mergeBib puts the entries of update into base: a changed entry replaces its old one in
// place, a new one is added at the end, and every other entry of base stays as it was.
// It returns the merged BibTeX and the keys of the entries update added or changed.
func mergeBib(base, update string) (string, []string) {
	chunks := splitBib(base)
	index := map[string]int{}
	for i, c := range chunks {
		if c.Key != "" {
			index[c.Key] = i
		}
	}
	var changed []string
	var added []string
	for _, c := range splitBib(update) {
		if c.Key == "" {
			continue
		}
		if i, ok := index[c.Key]; ok {
			if normalBib(chunks[i].Raw) != normalBib(c.Raw) {
				chunks[i].Raw = c.Raw
				changed = append(changed, c.Key)
			}
			continue
		}
		index[c.Key] = -1
		added = append(added, c.Raw)
		changed = append(changed, c.Key)
	}
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString(c.Raw)
	}
	out := b.String()
	for _, raw := range added {
		if out != "" && !strings.HasSuffix(out, "\n\n") {
			out = strings.TrimRight(out, "\n") + "\n\n"
		}
		out += strings.TrimSpace(raw) + "\n"
	}
	return out, changed
}

// citedBib is the entries of bib that body cites.
func citedBib(bib, body string) string {
	keys := citedKeys(body)
	var parts []string
	for _, c := range splitBib(bib) {
		if c.Key != "" && keys[c.Key] {
			parts = append(parts, strings.TrimSpace(c.Raw))
		}
	}
	return strings.Join(parts, "\n\n")
}

// ---------- replies ----------

// currentBib returns the active BibTeX base for merging new writer replies so
// entries added in earlier revisions or iterations are never dropped.
func (r *Run) currentBib() string {
	if r.workingBib != "" {
		return r.workingBib
	}
	if r.paper != nil {
		return r.paper.Bib
	}
	return ""
}

// parsePaperReply reads a model's reply in the paper format. The Run fills in the rest.
func (r *Run) parsePaperReply(reply string) (*Draft, error) {
	latex := latexRe.FindStringSubmatch(reply)
	if latex == nil {
		return nil, errors.New("the reply lacks LATEX")
	}
	body := latex[1]
	if m := bodyRe.FindStringSubmatch(body); m != nil {
		body = m[1]
	}
	if strings.Contains(body, paperReplyMarker) {
		return nil, errors.New("LATEX holds the format's example instead of the paper")
	}
	d := &Draft{Format: r.format().Key, Body: strings.Trim(body, "\n"), Preamble: r.paper.Preamble, Title: r.paper.Title}
	if t := titleRe.FindStringSubmatch(reply); t != nil && strings.TrimSpace(t[1]) != "" {
		d.Title = strings.TrimSpace(t[1])
	}
	update := ""
	if m := bibBlockRe.FindStringSubmatch(reply); m != nil {
		update = m[1]
	}
	d.Bib, d.BibChanged = mergeBib(r.currentBib(), update)
	d.BibUpdate = update
	return d, nil
}

// ---------- checks ----------

var paperDocRe = regexp.MustCompile(`\\documentclass|\\begin\{document\}|\\end\{document\}|\\usepackage`)

// checkPaper is checkDraft for a paper: what would fail before a reader sees it. pdflatex is
// the judge of the LaTeX itself (draftIssues compiles), so this only checks what it lets through.
func checkPaper(d *Draft) []string {
	var issues []string
	add := func(format string, args ...any) { issues = append(issues, fmt.Sprintf(format, args...)) }
	body := removeVerbatim(stripComments(d.Body))
	if strings.TrimSpace(body) == "" {
		add("The LaTeX body is empty.")
	}
	if m := paperDocRe.FindString(body); m != "" {
		add("%s belongs to the preamble, which is fixed: write only the document body.", m)
	}
	for name, re := range map[string]*regexp.Regexp{"**bold**": mdBoldRe, "# headings": mdHeadingRe, "[@key] citations": mdCiteRe} {
		if m := re.FindString(body); m != "" {
			add("Markdown %s found (%q): write LaTeX.", name, strings.TrimSpace(m))
		}
	}
	for _, line := range strings.Split(stripTikz(d.Body), "\n") {
		if i := unescapedPercent(line); i > 0 && line[i-1] >= '0' && line[i-1] <= '9' {
			add("%q: an unescaped %% starts a comment and hides the rest of the line. Write \\%% for a percentage.", snippet(line[max(0, i-20):min(len(line), i+10)]))
			break
		}
	}
	// Check for raw Unicode math symbols, em dashes, and unclosed $ outside verbatim/TikZ.
	cleanBody := stripTikz(body)
	inMath := false
	seenMathSym := false
	seenEmDash := false
	runes := []rune(cleanBody)
	for i := 0; i < len(runes); i++ {
		rn := runes[i]
		if rn == '\\' {
			i++
			continue
		}
		if rn == '$' {
			if i+1 < len(runes) && runes[i+1] == '$' {
				i++ // display math $$
			}
			inMath = !inMath
			continue
		}
		if !seenMathSym && isMathSymbol(rn) {
			seenMathSym = true
			lo, hi := max(0, i-18), min(len(runes), i+18)
			add("The character %q near %q must be written as a LaTeX command in math mode.", string(rn), snippet(string(runes[lo:hi])))
		}
		if !seenEmDash && rn == '\u2014' {
			seenEmDash = true
			lo, hi := max(0, i-18), min(len(runes), i+18)
			add("Em dash found near %q: rewrite with commas, colons or parentheses.", snippet(string(runes[lo:hi])))
		}
	}
	if inMath {
		add("A formula is never closed: the number of $ delimiters is odd.")
	}
	entries, _ := parseBib(d.Bib)
	keys := map[string]bool{}
	for _, e := range entries {
		keys[e.Key] = true
	}
	missing := []string{}
	for k := range citedKeys(d.Body) {
		if !keys[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	for _, k := range missing {
		add("\\cite{%s} has no BibTeX entry: add it to BIBTEX or cite another key.", k)
	}
	if len(d.BibChanged) > 0 {
		updated, problems := parseBib(d.BibUpdate)
		issues = append(issues, problems...)
		changed := map[string]bool{}
		for _, k := range d.BibChanged {
			changed[k] = true
		}
		var mine []bibEntry
		for _, e := range updated {
			if changed[e.Key] {
				mine = append(mine, e)
			}
		}
		issues = append(issues, bibProblems(mine)...)
	}
	return issues
}

// unescapedPercent is the index of the first % that starts a comment, or -1.
func unescapedPercent(line string) int {
	for i := 0; i < len(line); i++ {
		if line[i] == '\\' {
			i++
			continue
		}
		if line[i] == '%' {
			return i
		}
	}
	return -1
}

// paperProblems is formatProblems for a paper: results only from the results files, and for
// CS 264 the required sections, the solo author and files only from the results or the paper.
func (r *Run) paperProblems(d *Draft) []string {
	var issues []string
	if r.format().Key == formatCS264Paper || len(r.cfg.results) > 0 {
		issues = append(issues, r.unsupportedNumbers(d.Body)...)
	}
	if r.format().Key != formatCS264Paper {
		return issues
	}
	body := stripComments(d.Body)
	for _, m := range includeGraphics.FindAllStringSubmatch(body, -1) {
		if !r.results.hasFigure(m[1]) && !r.paperHas(m[1], ".pdf", ".png", ".jpg", ".jpeg", ".eps") {
			avail := strings.Join(r.results.figures(), ", ")
			if avail == "" {
				avail = "none"
			}
			issues = append(issues, fmt.Sprintf("\\includegraphics{%s} is neither a figure in the results (available: %s) nor a file of the paper. Use a listed path, or a \\todo{} where the plot will go.", m[1], avail))
		}
	}
	for _, m := range inputRe.FindAllStringSubmatch(body, -1) {
		if !r.results.hasTable(m[1]) && !r.paperHas(m[1], ".tex") {
			avail := strings.Join(r.results.tables(), ", ")
			if avail == "" {
				avail = "none"
			}
			issues = append(issues, fmt.Sprintf("\\input{%s} is neither a table in the results (available: %s) nor a file of the paper. Input only a listed results table, or leave a \\todo{} where it goes.", m[1], avail))
		}
	}
	var titles []string
	for _, loc := range sectionRe.FindAllStringIndex(body, -1) {
		if t, _, ok := braceArg(body, skipOptions(body, loc[1])); ok {
			titles = append(titles, t)
		}
	}
	for _, req := range requiredSection {
		re := regexp.MustCompile(req.pattern)
		found := false
		for _, t := range titles {
			if re.MatchString(t) {
				found = true
			}
		}
		if !found {
			issues = append(issues, fmt.Sprintf("The paper has no %s section: add \\section{%s}.", req.name, req.name))
		}
	}
	if m := teammateRe.FindString(body); m != "" {
		issues = append(issues, fmt.Sprintf("%q: the student is the only author of the final paper. Remove teammates and who-does-what.", m))
	}
	return issues
}

// paperHas reports whether the paper folder holds the file, with one of the extensions when it has none.
func (r *Run) paperHas(path string, exts ...string) bool {
	if r.paper == nil || filepath.IsAbs(path) {
		return filepath.IsAbs(path) && fileExists(path)
	}
	return resolveTexPath(strings.TrimSpace(path), exts...) != ""
}

// ---------- compiling a paper away from its folder ----------

// The paper compiles in a temporary folder, so the copy that is compiled has its relative
// paths made absolute: \graphicspath and \input@path entries, and ../ paths in the body.
// A path that does not resolve from the paper folder is tried from the real paper folder
// when the run works on a copy inside it (Oyl's <paper>/.oyl/branches/<id>/). The paper's
// own file keeps its relative paths.
var (
	texBaseDirs    []string // the paper folder, then the real one above .oyl, if any
	texResultRoots []string // the results folders, also searched
	graphicsPathRe = regexp.MustCompile(`\\graphicspath\s*\{((?:\s*\{[^{}]*\})*)\s*\}`)
	inputPathRe    = regexp.MustCompile(`\\def\s*\\input@path\s*\{((?:\s*\{[^{}]*\})*)\s*\}`)
	pathEntryRe    = regexp.MustCompile(`\{([^{}]*)\}`)
	relPathCmdRe   = regexp.MustCompile(`(\\(?:input|include|includegraphics\*?(?:\[[^\]]*\])?)\s*\{)(\.\.?/[^}]*)\}`)
)

// setTexPaths sets where pdflatex finds the paper's files.
func (r *Run) setTexPaths(dir string) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	texBaseDirs = []string{abs}
	if real := realPaperDir(abs); real != "" && real != abs {
		texBaseDirs = append(texBaseDirs, real)
	}
	texResultRoots = r.resultRoots()
	texSearchDirs = append(append([]string{}, texBaseDirs...), texResultRoots...)
}

// realPaperDir is the folder that holds the .oyl folder dir is inside, or "".
func realPaperDir(dir string) string {
	for d := dir; ; {
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		if filepath.Base(d) == ".oyl" {
			return parent
		}
		d = parent
	}
}

// resolveTexPath finds a relative path from the paper folders, with one of the extensions
// when it has none. It returns the absolute path, or "".
func resolveTexPath(path string, exts ...string) string {
	if filepath.IsAbs(path) {
		if fileExists(path) {
			return path
		}
		return ""
	}
	for _, base := range texBaseDirs {
		p := filepath.Join(base, filepath.FromSlash(path))
		if fileExists(p) {
			return p
		}
		for _, ext := range exts {
			if fileExists(p + ext) {
				return p + ext
			}
		}
	}
	return ""
}

// resolveTexDir is a search-path entry made absolute, with its trailing slash.
func resolveTexDir(entry string) string {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return ""
	}
	if p := resolveTexPath(entry); p != "" {
		return filepath.ToSlash(strings.TrimSuffix(p, "/")) + "/"
	}
	return entry
}

// compileView is the source as pdflatex sees it in a temporary folder.
func compileView(src string) string {
	if len(texBaseDirs) == 0 && len(texResultRoots) == 0 {
		return src
	}
	i := strings.Index(src, `\begin{document}`)
	if i < 0 {
		return src
	}
	pre, rest := src[:i], src[i:]
	clean := stripComments(pre)
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	for _, re := range []*regexp.Regexp{graphicsPathRe, inputPathRe} {
		for _, m := range re.FindAllStringSubmatch(clean, -1) {
			for _, e := range pathEntryRe.FindAllStringSubmatch(m[1], -1) {
				add(resolveTexDir(e[1]))
			}
		}
	}
	for _, d := range append(append([]string{}, texBaseDirs...), texResultRoots...) {
		add(filepath.ToSlash(d) + "/")
	}
	var list strings.Builder
	for _, d := range dirs {
		list.WriteString("{" + d + "}")
	}
	paths := "\\makeatletter\\@ifundefined{graphicspath}{}{\\graphicspath{" + list.String() + "}}\\def\\input@path{" + list.String() + "}\\makeatother\n"
	rest = relPathCmdRe.ReplaceAllStringFunc(rest, func(m string) string {
		sub := relPathCmdRe.FindStringSubmatch(m)
		if p := resolveTexPath(sub[2], ".tex", ".pdf", ".png", ".jpg", ".eps"); p != "" {
			return sub[1] + filepath.ToSlash(p) + "}"
		}
		return m
	})
	return strings.TrimRight(pre, "\n") + "\n" + paths + rest
}

// hardProblems is everything that keeps a version out of the paper.
func (r *Run) hardProblems(d *Draft) []string {
	return append(r.draftIssues(d), r.formatProblems(d)...)
}

// ---------- prompts ----------

// paperModeBlock tells the panel what the paper is, and shows the fixed preamble to the writer.
func (r *Run) paperModeBlock(withPreamble bool) string {
	var b strings.Builder
	f := r.format()
	fmt.Fprintf(&b, "THE PAPER: %s, the main file of the student's paper folder", filepath.Base(r.paper.Main))
	if t := templates[r.cfg.template]; t != nil {
		fmt.Fprintf(&b, ", in the %s template", t.Desc)
	}
	b.WriteString(". ")
	if f.Key == formatCS264Paper {
		b.WriteString("It is the CS 264 final project paper; the student is its only author. The required format, length and deadline are on bCourses, which the panel cannot read: the student's requirements say what is known. ")
	}
	if f.Pages > 0 {
		fmt.Fprintf(&b, "Page limit: %d pages excluding references; the tool compiles every version and has the writer cut until it fits.\n\n", f.Pages)
	} else {
		b.WriteString("No fixed page limit: keep a length that suits the venue.\n\n")
	}
	if withPreamble {
		b.WriteString("THE PREAMBLE (fixed: the tool keeps it, so the body uses only its packages and macros):\n<preamble>\n" + strings.TrimSpace(r.paper.Preamble) + "\n</preamble>\n\n")
	}
	return b.String()
}

// requirementsBlock is the student's own requirements, in every prompt that writes or judges.
func (r *Run) requirementsBlock() string {
	if r.requirements == "" {
		return ""
	}
	return "THE STUDENT'S REQUIREMENTS (binding: every version must meet them, and judges prefer the version that meets them better):\n<requirements>\n" + r.requirements + "\n</requirements>\n\n"
}

// lengthRule is the length instruction of a writing prompt.
func (r *Run) lengthRule() string {
	if r.cfg.words > 0 {
		return fmt.Sprintf("Body must be %d words ±10%% (%s); section budgets: %s.", r.cfg.words, r.format().Length, r.sectionBudget())
	}
	if p := r.format().Pages; p > 0 {
		return fmt.Sprintf("The paper must fit %d pages excluding references: the tool compiles it and has you cut when it runs over, so make room for additions by cutting.", p)
	}
	return "Keep a length that suits the venue; make room for additions by cutting."
}

// lengthNote is the measured length, as reviewers see it.
func (r *Run) lengthNote(words int) string {
	if r.cfg.words > 0 {
		return fmt.Sprintf("%d words (budget %d, %s)", words, r.cfg.words, r.format().Length)
	}
	return fmt.Sprintf("%d words (no word budget; %s)", words, r.format().Length)
}

// paperConvertPrompt has the writer rewrite the paper in this run's format or template.
func (r *Run) paperConvertPrompt(a Agent, d *Draft) string {
	var b strings.Builder
	what := "a " + r.format().Name
	if t := templates[r.cfg.template]; t != nil {
		what += " in the " + t.Desc + " template"
	}
	fmt.Fprintf(&b, "TASK: convert\nYou are %s, the panel's writer. Rewrite the student's paper below as %s. It is the same work: keep its content, claims, numbers, tables, figures, definitions, algorithms and references.\n\n", a.Label(), what)
	b.WriteString(r.contextBlock(true))
	b.WriteString("THE CURRENT TEXT:\n<source>\n" + d.text() + "\n</source>\n\n")
	fmt.Fprintf(&b, "Requirements:\n%s\n", r.format().Structure)
	b.WriteString("- When the current text is an outline (bullets of claims and evidence, red \\todo{} notes), write the paper from it in whole paragraphs: every claim, number, table, figure, definition, algorithm and citation carries over, and a \\todo{} for a missing number stays a \\todo{}. Notes about the outline itself (status boxes, \"write last\") go.\n")
	if t := templates[r.cfg.template]; t != nil {
		fmt.Fprintf(&b, "- The preamble above is the %s template's, and fixed. Put the front matter in the body as the class wants it: %s\n", t.Desc, t.FrontMatter)
	}
	fmt.Fprintf(&b, "- %s\n- No fabricated data. Real references only: copy the student's BibTeX entries exactly, and check every new one.%s\n\n", r.lengthRule(), r.webNote())
	b.WriteString(r.format().Reply + "\n")
	return b.String()
}

// ---------- templates ----------

type paperTemplate struct {
	Desc        string
	Class       string            // the class line and the packages the template brings
	Drop        []string          // packages of the student's preamble that the class replaces or forbids
	BibStyle    string
	FrontMatter string
	TwoColumn   bool
	Assets      map[string]string // extra style files (.sty, .bst) written beside main.tex and into compile dirs
}

var layoutPackages = []string{"geometry", "fullpage", "mathptmx", "times", "newtxtext", "newtxmath", "libertine", "setspace", "titlesec", "fancyhdr", "parskip", "sectsty", "fontenc", "inputenc", "lmodern"}

var templates = map[string]*paperTemplate{
	"article": {
		Desc:        "LaTeX article (one column, 11 pt)",
		Class:       "\\documentclass[11pt,letterpaper]{article}\n\\usepackage[T1]{fontenc}\n\\usepackage[utf8]{inputenc}\n\\usepackage[margin=1in]{geometry}\n\\usepackage{mathptmx}\n",
		Drop:        layoutPackages,
		FrontMatter: "\\title{...}, \\author{...}, \\date{...} if any, \\maketitle, then the abstract environment.",
	},
	"twocolumn": {
		Desc:        "two-column LaTeX article (10 pt)",
		Class:       "\\documentclass[10pt,letterpaper,twocolumn]{article}\n\\usepackage[T1]{fontenc}\n\\usepackage[utf8]{inputenc}\n\\usepackage[margin=0.75in]{geometry}\n\\usepackage{mathptmx}\n\\setlength{\\columnsep}{0.25in}\n",
		Drop:        layoutPackages,
		FrontMatter: "\\title{...}, \\author{...}, \\date{...} if any, \\maketitle, then the abstract environment.",
		TwoColumn:   true,
	},
	"acmart-sigplan": {
		Desc:        "ACM acmart sigplan (two columns)",
		Class:       "\\documentclass[sigplan,screen,nonacm]{acmart}\n",
		Drop:        append(append([]string{}, layoutPackages...), "natbib", "hyperref", "amsthm", "amssymb"),
		BibStyle:    "ACM-Reference-Format",
		FrontMatter: "\\title{...}, then \\author{Name} with \\affiliation{\\institution{...}\\country{...}} (and \\email{...} if known), then the abstract environment, then \\maketitle (the abstract must come before \\maketitle in acmart). End with \\bibliographystyle{ACM-Reference-Format} and \\bibliography{...}.",
		TwoColumn:   true,
	},
	"acmart-sigconf": {
		Desc:        "ACM acmart sigconf (two columns)",
		Class:       "\\documentclass[sigconf,screen,nonacm]{acmart}\n",
		Drop:        append(append([]string{}, layoutPackages...), "natbib", "hyperref", "amsthm", "amssymb"),
		BibStyle:    "ACM-Reference-Format",
		FrontMatter: "\\title{...}, then \\author{Name} with \\affiliation{\\institution{...}\\country{...}} (and \\email{...} if known), then the abstract environment, then \\maketitle (the abstract must come before \\maketitle in acmart). End with \\bibliographystyle{ACM-Reference-Format} and \\bibliography{...}.",
		TwoColumn:   true,
	},
	"ieee": {
		Desc:        "IEEE conference (IEEEtran, two columns)",
		Class:       "\\documentclass[conference]{IEEEtran}\n\\usepackage[T1]{fontenc}\n\\usepackage[utf8]{inputenc}\n",
		Drop:        layoutPackages,
		BibStyle:    "IEEEtran",
		FrontMatter: "\\title{...}, \\author{\\IEEEauthorblockN{Name}\\IEEEauthorblockA{affiliation}}, \\maketitle, then the abstract environment and, if wanted, \\begin{IEEEkeywords}...\\end{IEEEkeywords}. End with \\bibliographystyle{IEEEtran} and \\bibliography{...}.",
		TwoColumn:   true,
	},
	"lncs": {
		Desc:        "Springer LNCS (llncs)",
		Class:       "\\documentclass[runningheads]{llncs}\n\\usepackage[T1]{fontenc}\n\\usepackage[utf8]{inputenc}\n",
		Drop:        append(append([]string{}, layoutPackages...), "amsthm"),
		BibStyle:    "splncs04",
		FrontMatter: "\\title{...}, \\author{Name}, \\institute{affiliation}, \\maketitle, then the abstract environment and \\keywords{...} if wanted. End with \\bibliographystyle{splncs04} and \\bibliography{...}.",
	},
	"iclr": {
		Desc:        "ICLR 2027 conference (single column, 10 pt)",
		Class:       "\\documentclass{article}\n\\usepackage{iclr2027_conference,times}\n\\usepackage{hyperref}\n\\usepackage{url}\n\\iclrfinalcopy\n",
		Drop:        append(append([]string{}, layoutPackages...), "natbib", "hyperref", "url"),
		BibStyle:    "iclr2027_conference",
		FrontMatter: "\\title{...}, \\author{Name \\\\ Affiliation \\\\ \\texttt{email}} (do not use acmart's \\affiliation command; separate co-authors with \\And), \\maketitle, then the abstract environment (single paragraph, after \\maketitle). End with \\bibliographystyle{iclr2027_conference} and \\bibliography{...}.",
		Assets: map[string]string{
			"iclr2027_conference.sty": iclrSty,
			"iclr2027_conference.bst": iclrBst,
		},
	},
}

var templateNames = []string{"keep", "article", "twocolumn", "acmart-sigplan", "acmart-sigconf", "ieee", "lncs", "iclr"}

var usepackageRe = regexp.MustCompile(`^\\(?:usepackage|RequirePackage)\s*(\[[^\]]*\])?\s*\{([^}]*)\}`)

// preambleStatements cuts a preamble into statements: lines, with a line whose braces are
// open joined to the next ones. Comments and blank lines go.
func preambleStatements(preamble string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	for _, line := range strings.Split(stripComments(preamble), "\n") {
		if strings.TrimSpace(line) == "" && depth == 0 {
			continue
		}
		if cur.Len() > 0 {
			cur.WriteString("\n")
		}
		cur.WriteString(line)
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '\\':
				i++
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		if depth <= 0 {
			if s := strings.TrimSpace(cur.String()); s != "" {
				out = append(out, s)
			}
			cur.Reset()
			depth = 0
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

var frontMatterRe = regexp.MustCompile(`^\\(?:title|author|date|affiliation|institute|email|thanks)\b`)

// carriedStatements is what of the student's preamble a new class can keep: packages and
// macros, without the class, the front matter and the layout the class replaces.
func carriedStatements(preamble string, t *paperTemplate) []string {
	drop := map[string]bool{}
	for _, p := range t.Drop {
		drop[p] = true
	}
	var out []string
	for _, s := range preambleStatements(preamble) {
		switch {
		case strings.HasPrefix(s, `\documentclass`), frontMatterRe.MatchString(s),
			strings.HasPrefix(s, `\linespread`), strings.HasPrefix(s, `\setlength{\columnsep}`), strings.HasPrefix(s, `\setcounter{secnumdepth}`):
			continue
		}
		if m := usepackageRe.FindStringSubmatch(s); m != nil {
			var keep []string
			for _, p := range strings.Split(m[2], ",") {
				if p = strings.TrimSpace(p); p != "" && !drop[p] {
					keep = append(keep, p)
				}
			}
			if len(keep) == 0 {
				continue
			}
			if keep[0] == "natbib" && t.BibStyle != "" && t.BibStyle != "ACM-Reference-Format" && !strings.Contains(m[1], "numbers") {
				s = `\usepackage[numbers]{natbib}`
			} else if len(keep) < len(strings.Split(m[2], ",")) {
				s = `\usepackage` + m[1] + `{` + strings.Join(keep, ",") + `}`
			}
		}
		out = append(out, s)
	}
	return out
}

// templatePreamble is the template's class with what of the student's preamble compiles under it.
func templatePreamble(name string, student string, logf func(string, ...any)) string {
	t := templates[name]
	carried := carriedStatements(student, t)
	if len(t.Assets) > 0 {
		texExtraAssets = t.Assets
	}
	compiles := func(lines []string) bool {
		src := t.Class + strings.Join(lines, "\n") + "\n\\begin{document}\nx\n\\end{document}\n"
		_, err := compileTeX(src)
		return err == nil
	}
	if !compiles(carried) {
		var kept []string
		for _, s := range carried {
			if compiles(append(append([]string{}, kept...), s)) {
				kept = append(kept, s)
			} else if logf != nil {
				logf("template: left out of the %s preamble, as it does not compile there: %s", t.Desc, oneLine(s, 120))
			}
		}
		carried = kept
	}
	return "% Preamble of the " + t.Desc + " template, with the packages and macros of the student's preamble.\n" + t.Class + strings.Join(carried, "\n") + "\n"
}

var bibStyleRe = regexp.MustCompile(`\\bibliographystyle\{[^}]*\}`)

// templateBody gives the body the front matter the old preamble held, and the class's bibliography style.
func templateBody(name string, p *paperFiles) string {
	t := templates[name]
	body := p.Body
	if texArg(body, `\title`) == "" {
		var front []string
		if title := texArg(p.OrigPreamble, `\title`); title != "" {
			front = append(front, `\title{`+title+`}`)
		}
		if p.Author != "" {
			front = append(front, `\author{`+p.Author+`}`)
		}
		if date := texArg(p.OrigPreamble, `\date`); date != "" && (name == "article" || name == "twocolumn") {
			front = append(front, `\date{`+date+`}`)
		}
		if len(front) > 0 {
			body = strings.Join(front, "\n") + "\n" + body
		}
	}
	if strings.HasPrefix(name, "acmart") {
		body = abstractFirst(body)
	}
	if t.BibStyle != "" {
		if bibStyleRe.MatchString(body) {
			body = bibStyleRe.ReplaceAllString(body, `\bibliographystyle{`+t.BibStyle+`}`)
		} else if loc := bibliographyRe.FindStringIndex(body); loc != nil {
			body = body[:loc[0]] + `\bibliographystyle{` + t.BibStyle + "}\n" + body[loc[0]:]
		}
	}
	return body
}

// ---------- writing the paper back ----------

// writeFileAtomic replaces a file with new contents through a temporary file in its folder.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".panel-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if info, err := os.Stat(path); err == nil {
		_ = os.Chmod(name, info.Mode().Perm())
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// newBest writes a new best version into the paper, when it passes every hard check.
func (r *Run) newBest(d *Draft) {
	if r.paper == nil || d == nil {
		return
	}
	if problems := r.hardProblems(d); len(problems) > 0 {
		r.logf("paper: the best version is not written to %s yet: %s", filepath.Base(r.paper.Main), firstLine(problems[0]))
		return
	}
	r.writePaper(d)
}

// writePaper writes the main file and the .bib, each only when it changed.
func (r *Run) writePaper(d *Draft) {
	bib := d.Bib
	if d.Format == formatCS264 {
		// The drawer does not run in paper mode: the student's pictures go back in.
		d = r.putBackSeedPictures(d)
		bib = bibHeader + strings.TrimSpace(d.Bib) + "\n"
	}
	files := []struct{ path, data string }{{r.paper.Main, d.source()}}
	if strings.TrimSpace(d.Bib) != "" || fileExists(r.paper.BibPath) {
		files = append(files, struct{ path, data string }{r.paper.BibPath, bib})
	}
	if t := templates[r.cfg.template]; t != nil && len(t.Assets) > 0 {
		names := make([]string, 0, len(t.Assets))
		for name := range t.Assets {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			files = append(files, struct{ path, data string }{filepath.Join(filepath.Dir(r.paper.Main), name), t.Assets[name]})
		}
	}
	if r.paper != nil {
		r.paper.Bib = d.Bib
		r.workingBib = d.Bib
	}
	for _, f := range files {
		if old, err := os.ReadFile(f.path); err == nil && string(old) == f.data {
			continue
		}
		if err := writeFileAtomic(f.path, []byte(f.data)); err != nil {
			r.logf("paper: could not write %s: %v", f.path, err)
			continue
		}
		r.written[f.path] = true
		r.logf("paper: wrote %s", f.path)
		events.fileChanged(f.path)
	}
}

// ---------- the run ----------

// startPaper reads the paper and makes the panel's starting version.
func (r *Run) loadPaperDraft() (*Draft, error) {
	p, err := loadPaper(r.cfg.paperDir, r.cfg.mainFile)
	if err != nil {
		return nil, err
	}
	r.paper = p
	r.workingBib = p.Bib
	if r.cfg.subject == "" {
		r.cfg.subject = p.Title
	}
	if r.format().Key == formatCS264 {
		// An outline prints its own preamble and keeps its references in references.bib.
		seed, err := loadSeedTex(p.Main, "")
		if err != nil {
			return nil, err
		}
		seed.Author = r.cfg.author
		r.cfg.seedTex = p.Main
		p.BibPath = filepath.Join(filepath.Dir(p.Main), "references.bib")
		return r.restoreFigures(seed, filepath.Dir(p.Main)), nil
	}
	if twoColumnRe.MatchString(p.Preamble) || templates[r.cfg.template] != nil && templates[r.cfg.template].TwoColumn {
		r.article.PointsPerLine, r.article.WordsPerLine = 12, 8
	} else {
		r.article.PointsPerLine, r.article.WordsPerLine = 13.6, 14
	}
	body := p.Body
	if templates[r.cfg.template] != nil {
		p.Preamble = templatePreamble(r.cfg.template, p.OrigPreamble, r.logf)
		body = templateBody(r.cfg.template, p)
	}
	if r.format().Key == formatCS264Paper && !strings.Contains(stripComments(p.Preamble), `\todo`) {
		extra := "\\providecommand{\\todo}[1]{\\textcolor{red}{\\textit{[#1]}}}\n"
		if !strings.Contains(p.Preamble, "xcolor") && !strings.Contains(p.Preamble, "{color}") && !strings.Contains(p.Preamble, "acmart") {
			extra = "\\usepackage{xcolor}\n" + extra
		}
		p.Preamble = strings.TrimRight(p.Preamble, "\n") + "\n" + extra
	}
	return &Draft{Title: p.Title, Format: r.format().Key, Preamble: p.Preamble, Bib: p.Bib, Body: body, Author: r.cfg.author}, nil
}

// runPaper is paper mode from start to finish. It returns the summary for the done event.
func (r *Run) runPaper(ctx context.Context, start time.Time) string {
	r.state.started = start
	r.phase("Prepare")
	r.setTexPaths(r.cfg.paperDir)
	seed, err := r.loadPaperDraft()
	if err != nil {
		r.fail(err)
	}
	writer := r.agents[r.cfg.writer]
	tmpl := "the paper's own preamble"
	if t := templates[r.cfg.template]; t != nil {
		tmpl = t.Desc
	}
	limit := "no time limit"
	if r.cfg.duration > 0 {
		limit = shortDuration(r.cfg.duration)
	}
	if r.cfg.maxIterations > 0 {
		limit += ", at most " + plural(r.cfg.maxIterations, "iteration")
	}
	pages := "no page limit"
	if r.format().Pages > 0 {
		pages = fmt.Sprintf("%d pages", r.format().Pages)
	}
	var judges []string
	for _, j := range r.judges() {
		judges = append(judges, j.Name())
	}
	r.logf("paper: %s (%s), format %s, %s, writer %s, judges %s, panel %s, %s, run files in %s", r.paper.Main, seed.Title, r.format().Key, tmpl, r.cfg.writer, strings.Join(judges, ", "), strings.Join(r.order, ", "), limit, r.out)
	r.note("Panel loop on `%s`: %s, %s, %s; writer %s, judges %s; %s.", filepath.Base(r.paper.Main), r.format().Name, tmpl, pages, r.cfg.writer, strings.Join(judges, ", "), limit)

	best := seed
	problems := r.hardProblems(seed)
	switch {
	case r.format().Key == formatCS264 && r.cfg.convert:
		r.phase("Write")
		written, err := r.writeFromSeed(ctx, seed)
		if err != nil {
			if ctx.Err() != nil {
				return r.finishPaper(ctx, seed, seed, start)
			}
			r.fail(err)
		}
		best = written
		r.newBest(best)
	case r.cfg.convert || templates[r.cfg.template] != nil:
		r.phase("Write")
		r.logf("convert: %s rewrites %s as a %s", writer.Name(), filepath.Base(r.paper.Main), r.format().Name)
		converted, err := r.askDraft(ctx, writer, "convert", r.paperConvertPrompt(writer, seed), r.cfg.web)
		if err != nil {
			if ctx.Err() != nil {
				return r.finishPaper(ctx, seed, seed, start)
			}
			r.fail(fmt.Errorf("converting: %w", err))
		}
		converted = r.prepare(ctx, writer, converted)
		best = converted
		if left := r.hardProblems(converted); len(left) > 0 {
			r.note("Rewritten as a %s (%d words), but it still has %s, so the paper is not written yet: %s", r.format().Name, texWords(converted.Body), plural(len(left), "problem"), firstLine(left[0]))
		} else {
			r.note("Rewritten as a %s: %d words, written to `%s`.", r.format().Name, texWords(converted.Body), filepath.Base(r.paper.Main))
			r.writePaper(converted)
		}
	case len(problems) > 0:
		r.phase("Write")
		r.note("The starting draft has %s; %s fixes them first: %s", plural(len(problems), "problem"), r.cfg.writer, firstLine(problems[0]))
		best = r.prepare(ctx, writer, seed)
		r.newBest(best)
	default:
		r.note("Starting draft: %d words, passes the checks.", texWords(seed.Body))
	}
	_ = best.save(r.out)
	final := best
	if r.cfg.duration > 0 || r.cfg.maxIterations > 0 {
		final = r.improve(ctx, best, start)
	}
	return r.finishPaper(ctx, seed, final, start)
}

// finishPaper fits the best version, writes the reports and says what happened.
func (r *Run) finishPaper(ctx context.Context, seed, final *Draft, start time.Time) string {
	r.phase("Finish")
	if ctx.Err() == nil {
		if fitted := r.fitAndKeep(ctx, final); fitted != final {
			final = fitted
			r.newBest(final)
		}
	}
	r.writeComparison(seed, final)
	r.writeSummary(final)
	r.logf("panel finished in %s", time.Since(start).Round(time.Second))

	var b strings.Builder
	stopped := ctx.Err() != nil
	if stopped {
		fmt.Fprintf(&b, "**Panel loop stopped** after %s.\n", shortDuration(time.Since(start)))
	} else {
		fmt.Fprintf(&b, "**Panel loop finished** in %s.\n", shortDuration(time.Since(start)))
	}
	r.state.mu.Lock()
	finished, wins, upheld, score := r.state.finished, r.state.wins, r.state.upheld, r.state.bestScore
	r.state.mu.Unlock()
	fmt.Fprintf(&b, "- %s, %s kept, %s upheld.\n", plural(finished, "iteration"), plural(wins, "improvement"), plural(upheld, "objection"))
	if score > 0 {
		fmt.Fprintf(&b, "- Best version: %.1f/10 from the judges, %d words.\n", score, texWords(final.Body))
	} else {
		fmt.Fprintf(&b, "- Best version: %d words.\n", texWords(final.Body))
	}
	if left := r.hardProblems(final); len(left) > 0 {
		fmt.Fprintf(&b, "- Not written to the paper: it still has %s, first: %s\n", plural(len(left), "problem"), firstLine(left[0]))
	}
	var written []string
	for path := range r.written {
		written = append(written, "`"+filepath.Base(path)+"`")
	}
	sort.Strings(written)
	if len(written) > 0 {
		fmt.Fprintf(&b, "- Written to %s.\n", strings.Join(written, " and "))
	} else {
		b.WriteString("- The paper is unchanged.\n")
	}
	if len(r.openHoles) > 0 {
		fmt.Fprintf(&b, "- %s stay open (the judges rejected their repair):\n", plural(len(r.openHoles), "upheld objection"))
		for i, h := range r.openHoles {
			if i == 5 {
				fmt.Fprintf(&b, "  - and %d more in comparison.md\n", len(r.openHoles)-5)
				break
			}
			fmt.Fprintf(&b, "  - %s\n", oneLine(h, 200))
		}
	}
	fmt.Fprintf(&b, "- Run files: %s (comparison.md, ledger.md, log/).", r.out)
	return b.String()
}

// resultRoots are the folders of the results, where pdflatex also looks for files.
func (r *Run) resultRoots() []string {
	if r.results == nil {
		return nil
	}
	return r.results.Roots
}

// judges are the panelists who compare versions.
func (r *Run) judges() []Agent {
	if len(r.cfg.judges) == 0 {
		return r.panelWithout(r.cfg.writer)
	}
	var out []Agent
	for _, k := range r.cfg.judges {
		out = append(out, r.agents[k])
	}
	return out
}

// ---------- flags ----------

var referencesRe = regexp.MustCompile(`(?s)\\bibliography\{[^}]*\}|\\printbibliography(?:\[[^\]]*\])?|\\begin\{thebibliography\}.*?\\end\{thebibliography\}`)

// inside reports whether path is dir or inside it.
func inside(path, dir string) bool {
	p, err1 := filepath.Abs(path)
	d, err2 := filepath.Abs(dir)
	if err1 != nil || err2 != nil {
		return false
	}
	if rp, err := filepath.EvalSymlinks(p); err == nil {
		p = rp
	} else if rp, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		p = filepath.Join(rp, filepath.Base(p))
	}
	if rd, err := filepath.EvalSymlinks(d); err == nil {
		d = rd
	}
	rel, err := filepath.Rel(d, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// checkPaperMode checks the flags that belong to -paper.
func checkPaperMode(cfg *config, article *articleFormat) error {
	if cfg.template == "" {
		cfg.template = "keep"
	}
	known := false
	for _, t := range templateNames {
		known = known || t == cfg.template
	}
	if !known {
		return fmt.Errorf("unknown -template %q (use %s)", cfg.template, strings.Join(templateNames, ", "))
	}
	if cfg.paperDir == "" {
		if article.Paper {
			return fmt.Errorf("-format %s improves a paper in its folder: use it with -paper DIR", article.Key)
		}
		if cfg.template != "keep" {
			return errors.New("-template works with -paper")
		}
		return nil
	}
	if !article.Paper && article.Key != formatCS264 {
		return fmt.Errorf("-paper works with -format %s, %s or %s; the BioE formats start from a run directory (-from)", formatPaper, formatCS264Paper, formatCS264)
	}
	if article.Key == formatCS264 && cfg.template != "keep" {
		return fmt.Errorf("-template does not apply to -format %s, which prints its own preamble", formatCS264)
	}
	if info, err := os.Stat(cfg.paperDir); err != nil || !info.IsDir() {
		return fmt.Errorf("-paper %s is not a folder", cfg.paperDir)
	}
	if cfg.duration <= 0 && cfg.maxIterations <= 0 {
		return errors.New("-paper needs -duration or -iterations")
	}
	for name, v := range map[string]string{"-seed-tex": cfg.seedTex, "-from": cfg.fromDir, "-publish": cfg.publishDir, "-figures": cfg.figuresDir} {
		if v != "" {
			return fmt.Errorf("%s does not go with -paper", name)
		}
	}
	return nil
}

// checkPanel checks -panel, -writer and -judges, and puts the panel in its speaking order.
func (r *Run) checkPanel() error {
	canonical := []string{"astra", "opus", "fable", "neon"}
	if len(r.cfg.panel) == 0 {
		r.cfg.panel = []string{"astra", "opus", "fable"}
	}
	in := map[string]bool{}
	for _, k := range r.cfg.panel {
		if _, ok := r.agents[k]; !ok {
			return fmt.Errorf("-panel: unknown panelist %q (use astra, opus, fable or neon)", k)
		}
		if in[k] {
			return fmt.Errorf("-panel names %s twice", k)
		}
		in[k] = true
	}
	if len(in) < 2 {
		return errors.New("-panel needs at least two panelists")
	}
	r.order = nil
	for _, k := range canonical {
		if in[k] {
			r.order = append(r.order, k)
		}
	}
	r.cfg.panel = r.order
	if !in[r.cfg.writer] {
		return fmt.Errorf("the writer %s is not in the panel (%s)", r.cfg.writer, strings.Join(r.order, ", "))
	}
	seen := map[string]bool{}
	for _, k := range r.cfg.judges {
		if !in[k] {
			return fmt.Errorf("-judges: %s is not in the panel (%s)", k, strings.Join(r.order, ", "))
		}
		if seen[k] {
			return fmt.Errorf("-judges names %s twice", k)
		}
		seen[k] = true
	}
	if len(r.cfg.judges) > 3 {
		return errors.New("-judges takes 1 to 3 panelists")
	}
	ideation := r.cfg.fromDir == "" && r.cfg.seedTex == "" && r.cfg.paperDir == "" && r.cfg.publishDir == "" && r.cfg.figuresDir == "" && !r.cfg.ping
	if ideation {
		for _, k := range r.cfg.brainstormers {
			if !in[k] {
				return fmt.Errorf("the brainstormer %s is not in the panel (%s)", k, strings.Join(r.order, ", "))
			}
		}
	}
	if !r.cfg.noFigures && !in[r.cfg.drawer] && r.cfg.publishDir == "" && !r.cfg.ping {
		return fmt.Errorf("the drawer %s is not in the panel (%s)", r.cfg.drawer, strings.Join(r.order, ", "))
	}
	return nil
}

// plural is "1 iteration" or "3 iterations".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

var abstractRe = regexp.MustCompile(`(?s)\\begin\{abstract\}.*?\\end\{abstract\}\n?`)

// abstractFirst moves the abstract before \maketitle, as acmart requires.
func abstractFirst(body string) string {
	mt := strings.Index(body, `\maketitle`)
	loc := abstractRe.FindStringIndex(body)
	if mt < 0 || loc == nil || loc[0] < mt {
		return body
	}
	abstract := body[loc[0]:loc[1]]
	rest := body[:loc[0]] + body[loc[1]:]
	return rest[:mt] + strings.TrimRight(abstract, "\n") + "\n" + rest[mt:]
}

// paperMain runs paper mode and ends the event stream.
func (r *Run) paperMain(ctx context.Context, start time.Time) {
	summary := r.runPaper(ctx, start)
	r.logf("usage at the end: %s", r.limits.summary())
	events.done(true, summary)
}
