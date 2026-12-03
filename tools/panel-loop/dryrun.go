package main

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// FakeAgent returns canned responses so the whole loop can be tested offline (-dry-run).
type FakeAgent struct{ key, display string }

func (f *FakeAgent) Provider() provider { return "" }
func (f *FakeAgent) Name() string       { return f.key }
func (f *FakeAgent) Label() string      { return f.display + " (dry-run)" }

var (
	taskRe  = regexp.MustCompile(`TASK: (\S+)`)
	idRe    = regexp.MustCompile(`\[(R\d+-[A-Z]\d+)\]`)
	numRe   = regexp.MustCompile(`Propose exactly (\d+) ideas`)
	roundRe = regexp.MustCompile(`round (\d+) of`)
)

func (f *FakeAgent) Ask(_ context.Context, prompt string, _ bool) (string, error) {
	task := ""
	if m := taskRe.FindStringSubmatch(prompt); m != nil {
		task = m[1]
	}
	switch task {
	case "brainstorm":
		n := 2
		if m := numRe.FindStringSubmatch(prompt); m != nil {
			fmt.Sscan(m[1], &n)
		}
		round := "1"
		if m := roundRe.FindStringSubmatch(prompt); m != nil {
			round = m[1]
		}
		var ideas []map[string]any
		for k := 1; k <= n; k++ {
			ideas = append(ideas, map[string]any{
				"title":                      fmt.Sprintf("%s idea %d (round %s): ratiometric FRET bead sensor", f.display, k, round),
				"pitch":                      "A bead-based FRET immunosensor read by a phone camera.",
				"target_and_sample":          "C-reactive protein in diluted serum, 1-100 mg/L",
				"mechanism":                  "Antigen bridges donor- and acceptor-labelled antibodies; FRET E = 1/(1+(r/R0)^6).",
				"aims":                       []string{"Aim 1: build and calibrate the sensor; LOD <= 1 mg/L.", "Aim 2: validate in serum against ELISA; bias < 10%."},
				"readout_and_quantification": "Phone camera ratio of acceptor/donor channels with on-card standards.",
				"controls":                   "Blank, high standard, non-target protein, triplicates.",
				"innovation":                 "Wash-free ratiometric readout.",
				"feasibility":                "Commercial antibodies, Cy3/Cy5 labelling, bench fluorimeter.",
				"key_risk":                   "Low FRET efficiency on large antigens.",
				"alternative":                "Switch to a quenching readout with nanogold.",
				"builds_on":                  "",
			})
		}
		return toJSON(map[string]any{"ideas": ideas}), nil
	case "evaluate", "evaluate-retry":
		section := prompt
		if i := strings.Index(section, "IDEAS TO SCORE:"); i >= 0 {
			section = section[i:]
		}
		if j := strings.Index(section, "FOR CALIBRATION"); j >= 0 {
			section = section[:j]
		}
		var evals []map[string]any
		seen := map[string]bool{}
		for _, m := range idRe.FindAllStringSubmatch(section, -1) {
			if seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			s := float64(4 + hash(f.key+m[1])%6)
			evals = append(evals, map[string]any{
				"id":              m[1],
				"scores":          map[string]float64{"course_fit": s, "innovation": s - 1, "feasibility": s, "testability": s, "significance": s, "two_page_fit": s},
				"strongest_point": "Clear ratiometric mechanism.",
				"fatal_flaw":      "none",
				"fix":             "Add an interferent control.",
			})
		}
		return toJSON(map[string]any{"evaluations": evals}), nil
	case "discuss", "discuss-draft":
		return f.display + ": I favour the top idea; tighten controls and calibration.", nil
	case "decide":
		ids := idRe.FindAllStringSubmatch(prompt, 2)
		focus := []string{}
		for _, m := range ids {
			focus = append(focus, m[1])
		}
		return toJSON(map[string]any{"action": "write", "focus_ids": focus, "direction": "Write the top idea; merge the second idea's calibration.", "reason": "Strong enough."}), nil
	case "decide-draft":
		action := "accept"
		if f.key == "fable" && !strings.Contains(prompt, "Draft 2") {
			action = "revise"
		}
		return toJSON(map[string]any{"action": action, "must_fix": []string{"State the statistical test."}, "reason": "Nearly ready."}), nil
	case "review", "review-retry":
		return toJSON(map[string]any{"verdict": "revise", "scores": map[string]float64{"specific_aims": 7, "significance": 7, "innovation": 6, "approach": 7, "course_science": 8, "clarity": 7}, "must_fix": []string{"Add replicate numbers to Aim 1."}, "nice_to_have": []string{}, "reference_concerns": []string{}}), nil
	case "skeptic":
		return toJSON(map[string]any{"holes": []map[string]string{{"severity": "major", "where": "Aim 1", "claim": "It works", "why": "It may not", "fix": "Test it", "evidence": "none"}}, "summary": "Aim 1 is untested."}), nil
	case "triage":
		return toJSON(map[string]any{"accepted": []string{"Aim 1: add a test."}, "rejected": []map[string]string{}}), nil
	case "compare-drafts":
		// A paper's newer version carries more dry-run marks: prefer it, so a dry run is repeatable.
		a, b := strings.Index(prompt, "VERSION A:"), strings.Index(prompt, "VERSION B:")
		if a >= 0 && b > a {
			if strings.Count(prompt[a:b], "% dry-run") > strings.Count(prompt[b:], "% dry-run") {
				return toJSON(map[string]any{"better": "A", "score_a": 8, "score_b": 7, "reason": "Clearer."}), nil
			}
		}
		return toJSON(map[string]any{"better": "B", "score_a": 7, "score_b": 8, "reason": "Clearer."}), nil
	case "draw-figure":
		return "<<<TIKZ\n\\begin{tikzpicture}\n\\node[draw] at (0,0) {Sample $\\mu_s'$};\n\\end{tikzpicture}\nTIKZ>>>", nil
	case "validate-figure", "final-figure-check":
		return toJSON(map[string]any{"verdict": "pass", "checks": map[string]bool{"legible": true, "matches_the_text": true}, "problems": []string{}}), nil
	case "write", "revise", "condense", "repair", "fit", "write-retry", "convert", "seed-outline":
		if strings.Contains(prompt, paperReplyMarker) {
			return dryPaper(task, prompt), nil
		}
		if strings.Contains(prompt, "BIBTEX>>>") {
			return dryOutline(task), nil
		}
		if strings.Contains(prompt, "STANDFIRST:") {
			return dryArticle(task), nil
		}
		n := 130 // ~1,170 words: forces a condense pass
		if task == "condense" || task == "repair" || task == "fit" {
			n = 95 // ~860 words: inside the budget
		}
		return "Here is the draft.\n\nTITLE: Dry-run proposal\n<<<PAPERS\n" +
			`[{"cite_key": "smith2020", "authors": "Smith, J.", "title": "A paper", "year": "2020", "venue": "Journal 1, 1--2", "url": ""}]` +
			"\nPAPERS>>>\n<<<LATEX\n\\section{Specific Aims}\n" +
			strings.Repeat("Placeholder sentence about the sensor design and its aims. ", n) +
			"\nGives $\\mu_s'$ with $\\Delta\\theta \\geq 20\\,\\sigma_\\theta$ \\cite{smith2020}.\n\n\\placeholder{Figure 1 to draw: the sensor.}\n\n\\emph{Figure 1.} The sensor.\nLATEX>>>\n", nil
	}
	return "", fmt.Errorf("dry-run: unknown task %q", task)
}

// dryArticle is a canned News & Views article. Words stay in budget, unless it is the first draft of a fit test.
func dryArticle(task string) string {
	section := func(name string, n int, tail string) string {
		return "\\section{" + name + "}\n" + strings.Repeat("Glucose rotates polarized light in a way a sound signal can help model. ", n) + tail + "\n\n"
	}
	return "TITLE: Listening to glucose\nKICKER: BIOSENSORS\n" +
		"STANDFIRST: Light can tell glucose from other molecules, but tissue scrambles the message. Sound made by the same light may show how, and a clip on the earlobe could put that to the test.\n<<<PAPERS\n" +
		`[{"cite_key": "stark2019", "authors": "Stark, C.", "title": "A paper", "year": "2019", "venue": "Journal 1, 1--2", "url": ""}]` +
		"\nPAPERS>>>\n<<<LATEX\n" +
		section("Introduction", 15, "With $\\theta=[\\alpha]cL$ \\cite{stark2019}.") +
		section("Optical Glucose Sensing", 25, "\n\n\\placeholder{Figure 1 to draw: the rotation.}\n\n\\emph{Figure 1.} How light turns.") +
		section("Photoacoustic Glucose Sensing", 25, "\n\n\\placeholder{Figure 2 to draw: light becomes sound.}\n\n\\emph{Figure 2.} How light becomes sound.") +
		"%EXTENSION-START\n" +
		section("An Adaptive, Multispectral Earlobe Sensor", 35, "\n\n\\placeholder{Figure 3 to draw: the clip.}\n\n\\emph{Figure 3.} The clip.") +
		section("Testing the Earlobe Sensor", 35, "") +
		"%EXTENSION-END\n" +
		section("Conclusion", 8, "") +
		"LATEX>>>\n"
}

// dryOutline is a canned CS 264 outline. The first draft of a seeded run has a prose
// paragraph, so the outline check sends it back for repair.
func dryOutline(task string) string {
	bullets := func(n int, claim string) string {
		var b strings.Builder
		b.WriteString("\\begin{itemize}\n")
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "  \\item \\textbf{Claim.} %s, as the waypoint framework allows \\citep{padhye2019fuzzfactory}.\n", claim)
		}
		b.WriteString("\\end{itemize}\n\n")
		return b.String()
	}
	prose := ""
	if task == "seed-outline" {
		prose = strings.Repeat("This paragraph is written prose that explains the idea at length instead of listing claims. ", 3) + "\n\n"
	}
	return "TITLE: Divergence-Guided Fuzzing of Local-First Sync Engines\n<<<BIBTEX\n" +
		"@article{padhye2019fuzzfactory,\n  author = {Padhye, Rohan and Lemieux, Caroline and Sen, Koushik},\n  title = {{FuzzFactory}: Domain-Specific Fuzzing with Waypoints},\n  journal = {Proceedings of the ACM on Programming Languages},\n  year = {2019}\n}\n" +
		"BIBTEX>>>\n<<<LATEX\n" +
		"\\begin{abstract}\n\\noindent\\todo{write last}. Has to state:\n" + bullets(3, "the divergence feedback finds convergence bugs that coverage misses") + "\\end{abstract}\n" +
		"\\section{Introduction}\n\\label{sec:intro}\n" + prose + bullets(20, "replica divergence at sync start is the feedback, measured on every run of the harness") +
		"\\section{Approach}\n" + bullets(60, "the conflict classes give keys whose bucketed maximum is idempotent and order-insensitive") +
		"\\begin{figure}[t]\n\\centering\n\\placeholder{Figure 1 to draw: two replica timelines with crossing deliveries.}\n\\caption{Two replicas swap equal-timestamp writes.}\n\\label{fig:lww}\n\\end{figure}\n\n" +
		"\\section{Evaluation}\n" + bullets(50, "\\textsc{Div} needs \\todo{median executions} to the first failure versus coverage-only fuzzing") +
		"\\section{Related Work}\n" + bullets(20, "FuzzFactory gives the waypoint framework; ours adds a domain over several replicas") +
		"\\section{Threats to Validity}\n" + bullets(8, "a simulated network may hide behaviour of the real transport") +
		"\\section{Conclusion}\n" + bullets(3, "divergence is a usable feedback signal for sync engines") +
		"LATEX>>>\n"
}

func (f *FakeAgent) AskFiles(ctx context.Context, prompt string, _ []string) (string, error) {
	return f.Ask(ctx, prompt, false)
}

// fakeRender stands in for the browser in a dry run.
func fakeRender(_ context.Context, _, dir, name string) (*renderedFigure, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	png := filepath.Join(dir, name+".png")
	return &renderedFigure{PNG: png, WidthCM: 10, HeightCM: 4}, os.WriteFile(png, []byte("dry-run"), 0o644)
}

func toJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return "```json\n" + string(b) + "\n```"
}

func hash(s string) int {
	h := fnv.New32a()
	h.Write([]byte(s))
	return int(h.Sum32())
}

var (
	dryDraftRe  = regexp.MustCompile(`(?s)<draft>\n(.*?)\n</draft>`)
	drySourceRe = regexp.MustCompile(`(?s)<source>\n(.*?)\n</source>`)
)

// dryPaper hands the paper in the prompt back with a mark of the task, so a paper-mode run
// keeps the student's own text and passes the same checks it passed before.
func dryPaper(task, prompt string) string {
	text := ""
	if m := dryDraftRe.FindStringSubmatch(prompt); m != nil {
		text = m[1]
	} else if m := drySourceRe.FindStringSubmatch(prompt); m != nil {
		text = m[1]
	}
	title, bib, body := "Dry-run paper", "", "\\section{Introduction}\nA dry-run paper.\n"
	if m := titleRe.FindStringSubmatch(text); m != nil {
		title = m[1]
	}
	if m := bibBlockRe.FindStringSubmatch(text); m != nil {
		bib = m[1]
	}
	if m := latexRe.FindStringSubmatch(text); m != nil {
		body = m[1]
	}
	return "TITLE: " + title + "\n<<<BIBTEX\n" + bib + "\nBIBTEX>>>\n<<<LATEX\n" + strings.TrimRight(body, "\n") + "\n% dry-run " + task + "\nLATEX>>>\n"
}
