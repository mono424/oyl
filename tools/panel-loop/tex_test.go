package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func goodDraft() *Draft {
	return &Draft{
		Title:  "A title",
		Papers: []Paper{{CiteKey: "smith2020", Title: "A paper", Authors: "Smith, J.", Year: "2020"}},
		Body: `\section{Specific Aims}

\textbf{Aim 1.} Gives $\mu_s'$ with $\Delta\theta \geq 20\,\sigma_\theta$ at $0.7~\mathrm{mm}^{-1}$, 50\% better \cite{smith2020}.`,
	}
}

func TestParseDraft(t *testing.T) {
	reply := "Sure, here it is.\n\nTITLE: My title\n<<<PAPERS\n[{\"cite_key\": \"a2020\", \"title\": \"T\"}]\nPAPERS>>>\n<<<LATEX\n\\section{One}\nText.\nLATEX>>>\nDone."
	d, err := parseDraft(reply)
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "My title" || d.Papers[0].CiteKey != "a2020" || d.Body != "\\section{One}\nText." {
		t.Errorf("parsed %+v", d)
	}
	if _, err := parseDraft("# A Markdown proposal"); err == nil {
		t.Error("a reply without the markers must fail")
	}
}

func TestParseDraftKeepsOnlyTheBodyOfAWholeDocument(t *testing.T) {
	d, err := parseDraft("TITLE: T\n<<<PAPERS\n[]\nPAPERS>>>\n<<<LATEX\n\\documentclass{article}\n\\begin{document}\nHello.\n\\end{document}\nLATEX>>>")
	if err != nil {
		t.Fatal(err)
	}
	if d.Body != "Hello." {
		t.Errorf("body = %q", d.Body)
	}
}

func TestCheckDraftAcceptsCleanLaTeX(t *testing.T) {
	if issues := checkDraft(goodDraft()); len(issues) != 0 {
		t.Errorf("unexpected issues: %v", issues)
	}
}

func TestCheckDraftFindsWhatRendersWrongly(t *testing.T) {
	cases := map[string]string{
		`Split $\mu$s here.`:          "touches a letter",
		`At 0.5$^\circ$ today.`:       "touches a letter",
		`Open $x here.`:               "never closed",
		"A Greek μ typed directly.":   "must be written as a LaTeX command",
		"Hat over R̂ typed directly.": "must be written as a LaTeX command",
		"About 0.7 mm⁻¹ here.":        "must be written as a LaTeX command",
		"Is ≥ 30 here.":               "must be written as a LaTeX command",
		"**bold** text":               "Markdown",
		"## A heading":                "Markdown",
		"See [@smith2020] here.":      "Markdown",
		"See [1] here.":               "Numbered citation",
		"K_D outside math":            "Unescaped",
		"50% hides the rest":          "Unescaped",
		"Black & white":               "Unescaped",
		`\cite{nobody}`:               "no paper in PAPERS",
		`\section{References}`:        "Remove the reference list",
		`\documentclass{article}`:     "document body",
	}
	for body, want := range cases {
		d := goodDraft()
		d.Body += "\n\n" + body
		issues := strings.Join(checkDraft(d), " | ")
		if !strings.Contains(issues, want) {
			t.Errorf("%q: want %q in issues: %s", body, want, issues)
		}
	}
}

func TestCheckDraftWantsEveryPaperCited(t *testing.T) {
	d := goodDraft()
	d.Papers = append(d.Papers, Paper{CiteKey: "unused2021", Title: "U"})
	if issues := strings.Join(checkDraft(d), " | "); !strings.Contains(issues, "never cited") {
		t.Errorf("issues: %s", issues)
	}
}

func TestCitationKeysAndLinksMayHoldUnderscores(t *testing.T) {
	d := goodDraft()
	d.Papers[0].CiteKey = "smith_2020"
	d.Body = `Text \cite{smith_2020} and \href{https://x.org/a_b%20c}{the site}.`
	if issues := checkDraft(d); len(issues) != 0 {
		t.Errorf("unexpected issues: %v", issues)
	}
}

func TestTexWordsCountsFormulasOnceAndSkipsCommands(t *testing.T) {
	body := `\section{Two Words} One $a + b = c$ two \textbf{three four}, five \cite{k} six\% \emph{seven}.`
	// Two Words, One, formula, two, three, four, five, six, seven.
	if got := texWords(body); got != 10 {
		t.Errorf("texWords = %d", got)
	}
}

func TestSourceWrapsTheBody(t *testing.T) {
	src := goodDraft().source()
	if !strings.HasPrefix(src, `\documentclass`) || !strings.HasSuffix(src, "\\end{document}\n") || !strings.Contains(src, `\newcommand{\placeholder}`) {
		t.Errorf("source: %s", src)
	}
}

func TestSaveAndLoadDraft(t *testing.T) {
	dir := t.TempDir()
	d := goodDraft()
	if err := d.save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := loadDraft(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.source() != d.source() || got.Title != d.Title || got.Papers[0].CiteKey != "smith2020" {
		t.Errorf("round trip: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "proposal.tex")); err != nil {
		t.Error(err)
	}
}

func TestCompileTeXFindsBrokenSyntax(t *testing.T) {
	d := goodDraft()
	if pages, err := compileTeX(d.source()); err != nil {
		t.Fatalf("clean source: %v", err)
	} else if pages == 0 {
		t.Skip("pdflatex not installed")
	}
	d.Body = `A symbol \alpha outside math.`
	if _, err := compileTeX(d.source()); err == nil {
		t.Error("a math command outside math must fail to compile")
	}
}
