package main

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
)

const formatNewsViews = "news-views"

// articleFormat is the kind of text the panel writes, and everything that follows from it.
type articleFormat struct {
	Key            string
	Name           string // "News & Views midterm article"
	Noun           string // "article"
	Length         string // how long it may be, in a sentence
	PageLimit      string // "five pages"
	Pages          int
	Words          int
	MinWords       float64 // shortest acceptable body, as a share of Words
	PointsPerLine  float64
	WordsPerLine   int
	ReferenceLines int // room to reserve per paper when the app prints the list inside the page limit
	FigureWidthCM  float64
	FigureHeightCM float64
	ReserveCM      float64 // room a figure still to draw takes
	FigureSize     string  // the size rule for the drawer
	Guide          string  // built in; empty: read GuideFile from the guides folder
	GuideFile      string
	Structure      string // what the writer must follow
	Budget         func(words int) string
	Keep           string // what a cut must not lose
	CutFirst       string
	Expand         string
	ReviewChecks   string
	ReviewScores   string
	Rubric         []criterion
	Lenses         []skepticLens
	Reply          string

	// The fields below change who the panel works for. Left empty, as in the BioE formats,
	// each prompt keeps its original wording (see the getters).
	Outline      bool   // an outline the student writes the paper from: never prose
	Paper        bool   // the student's own paper in its folder (-paper): its preamble and .bib
	System       string // system prompt, with %s for the panelist's name
	EvaluateAs   string // who scores ideas
	EvaluateHard string // what makes an idea fatally flawed
	ReviewAs     string // who reviews a draft, as a sentence
	JudgeFor     string // what a judge picks, as a sentence
	JudgeExtra   string // rubric lines judges add
	RefereeRule  string // added to the referee's instructions
	RepairIntro  string // what the repair prompt says is wrong
	RepairNote   string // how repairs of upheld holes must read
	ExploreHint  string // first-round brainstorm direction without an idea
	IdeaRule     string // what every brainstormed idea must have
	IdeaSchema   string
	// TikzLint adds checks of this format to every picture the drawer makes.
	TikzLint func(pic string) []string
}

func or(s, def string) string {
	if s != "" {
		return s
	}
	return def
}

func (f *articleFormat) evaluateAs() string {
	return or(f.EvaluateAs, "acting as a strict reviewer for Prof. Marriott")
}

func (f *articleFormat) evaluateHard() string {
	return or(f.EvaluateHard, "Judge scientific soundness hard: wrong photophysics, impossible sensitivity, or claims of specificity without controls are fatal flaws.")
}

func (f *articleFormat) reviewAs() string {
	return or(f.ReviewAs, "Review this draft exactly as Prof. Marriott would grade it.")
}

func (f *articleFormat) judgeFor() string {
	return or(f.JudgeFor, "Say which one Prof. Marriott should receive.")
}

func (f *articleFormat) judgeExtra() string {
	return or(f.JudgeExtra, "- readability: a non-specialist reviewer can follow it. A version that fixes things by becoming unreadable has not improved.\n")
}

func (f *articleFormat) repairIntro() string {
	return or(f.RepairIntro, "This LaTeX would render wrongly. Fix exactly these problems and change nothing else.")
}

func (f *articleFormat) repairNote() string {
	return or(f.RepairNote, "A non-specialist must still be able to follow it: when the fixes make a passage dense, simplify it instead of compressing it.")
}

func (f *articleFormat) exploreHint() string {
	return or(f.ExploreHint, "First round: explore broadly. Ideas should differ in optical mechanism (e.g. FRET, luminescence, anisotropy, absorption/colorimetry, polarization), in target and in sample.\n\n")
}

func (f *articleFormat) ideaRule() string {
	return or(f.IdeaRule, "Each idea must be defensible with course concepts, have two connected aims with measurable success criteria, and fit one semester.\n\n")
}

func (f *articleFormat) ideaSchema() string { return or(f.IdeaSchema, ideaSchema) }

var twoPageFormat = articleFormat{
	Key:            "two-page",
	Name:           "two-page research proposal",
	Noun:           "proposal",
	Length:         "two pages",
	PageLimit:      "two pages",
	Pages:          2,
	Words:          950,
	MinWords:       0.75,
	PointsPerLine:  13.6,
	WordsPerLine:   14,
	FigureWidthCM:  16,
	FigureHeightCM: 5.5,
	ReserveCM:      5,
	FigureSize:     "At most 16 cm wide and 5 cm tall: the proposal has only two pages. Lay panels side by side.",
	GuideFile:      twoPageGuideFile,
	Structure: `- Follow the guide's structure and sections exactly: Specific Aims, Significance, Innovation, Approach (with the Figure 1 placeholder and caption), Timeline and Milestones.
- Prefer tight prose to long bullet lists.
- Answer the professor's design questions that apply (quantitative vs threshold, controls, calibration, home use, readout/app, sample processing, statistics, what happens after the result).
- Explain the molecular recognition and the photophysics quantitatively with course concepts.`,
	Budget: func(words int) string {
		w := float64(words)
		return fmt.Sprintf("Specific Aims ~%d, Significance ~%d, Innovation ~%d, Approach incl. figure caption ~%d, Timeline ~%d words",
			int(w*0.25), int(w*0.12), int(w*0.12), int(w*0.43), int(w*0.08))
	},
	Keep:         "the aims, every success criterion and gate with its numbers, the controls, calibration, statistics, anticipated results and alternatives",
	CutFirst:     "repetition, background, secondary detail and bullet lists (turn them into tight prose)",
	Expand:       "use the two pages for controls, calibration and anticipated results.",
	ReviewChecks: "structure and sections per the guide; two connected aims with hypotheses and measurable success criteria; significance with a cited number; innovation versus state of the art; approach with controls, calibration, statistics, anticipated results, pitfalls and alternatives; correct, quantitative course science; Figure 1 usefulness; timeline; length; reference credibility.",
	ReviewScores: `{"specific_aims": 0, "significance": 0, "innovation": 0, "approach": 0, "course_science": 0, "clarity": 0}`,
	Rubric: []criterion{
		{"course_fit", 0.20, "molecular recognition and photophysical readout explained with BioE 163 concepts (binding/K_D, absorption, fluorescence, anisotropy, FRET, luminescence, probes)"},
		{"innovation", 0.20, "clear advance over the state of the art (simplicity, speed, sensitivity, quantitative app-based readout, reporting)"},
		{"feasibility", 0.20, "doable in one semester with bench-level equipment and course-realistic reagents"},
		{"testability", 0.20, "falsifiable hypothesis, positive and negative controls, calibration, replicates, statistics"},
		{"significance", 0.10, "concrete, important need that non-specialist reviewers grasp"},
		{"two_page_fit", 0.10, "two tight, connected aims that fit a two-page proposal"},
	},
	Lenses: skepticLenses,
	Reply:  texFormat,
}

var newsViewsFormat = articleFormat{
	Key:            formatNewsViews,
	Name:           "News & Views midterm article",
	Noun:           "article",
	Length:         "about 2,000 words, at most five pages with figures and references",
	PageLimit:      "five pages",
	Pages:          5,
	Words:          2000,
	MinWords:       0.9,
	PointsPerLine:  12.6,
	WordsPerLine:   8,
	ReferenceLines: 3,
	FigureWidthCM:  8.2,
	FigureHeightCM: 9,
	ReserveCM:      7,
	FigureSize:     "At most 8.2 cm wide and 8 cm tall: the picture sits in one column of a two-column page. Stack panels vertically, and keep labels short.",
	GuideFile:      midtermGuideFile,
	Structure: `- This is a News & Views article in a magazine, as in the guide: a story for a scientist from another field, in whole paragraphs. It is not a grant proposal: no Specific Aims, no "Aim 1", no hypotheses as labels, no go/no-go, no timeline.
- Use the sections of the guide's table, in that order, with short plain headings. Use the student's own text for them as the student context says.
- Keep at least one third of the words on improving or extending the technology, between the lines %EXTENSION-START and %EXTENSION-END.
- 3 to 4 figures, each a \placeholder{Figure N to draw: panel by panel, what the picture shows} followed by \emph{Figure N.} and a caption saying what to see. The picture must work in one narrow column, so ask for little in each.
- Explain the molecular and physical mechanism so a scientist understands it: at least one equation and one worked number.
- Keep published work (cited, past tense, with the kind of sample) apart from proposed work ("I propose", "would", "could").
- Use the professor's suggestions from the guide and the student context visibly.`,
	Budget: func(words int) string {
		w := float64(words)
		return fmt.Sprintf("Introduction ~%d, Optical Glucose Sensing ~%d, Photoacoustic Glucose Sensing ~%d, the sensor ~%d, Testing ~%d, Conclusion ~%d words",
			int(w*0.10), int(w*0.175), int(w*0.175), int(w*0.225), int(w*0.275), int(w*0.05))
	},
	Keep:         "the student's own sentences, the explanation of how each method works, the proposed sensor, the deciding tests and what failure would mean",
	CutFirst:     "repetition and secondary detail, such as protocol parameters a reader does not need",
	Expand:       "explain the mechanisms and the proposed tests more fully, in plain sentences.",
	ReviewChecks: "does it read as a News & Views article in the examples' form, with catchy headline, standfirst and a story that flows, or as a compressed grant proposal; is the published technology introduced and credited before it is critiqued; are mechanisms really explained for a scientist from another field; is the improvement original, concrete and feasible, on at least one third of the words; are the professor's suggestions used; are published and proposed work kept apart; do the figures explain; length; reference credibility.",
	ReviewScores: `{"headline_and_standfirst": 0, "story_and_readability": 0, "science_explained": 0, "extension_original_and_feasible": 0, "evidence_and_citations": 0, "figures": 0}`,
	Rubric: []criterion{
		{"extension", 0.30, "the improvement is original, concrete and feasible, on at least one third of the words; the professor can picture it working"},
		{"great_read", 0.25, "a compelling read in the form of the course's News & Views examples, in plain paragraphs a scientist from another field can follow; not a compressed grant proposal"},
		{"science_explained", 0.20, "molecular and physical mechanisms explained correctly and quantitatively, in terms such a scientist understands"},
		{"evidence", 0.15, "from the original literature, every factual claim traceable, published findings kept apart from proposed work"},
		{"testable", 0.10, "the proposed tests could really fail, and say what failure would mean"},
	},
	Lenses: []skepticLens{
		{"the professor as a reader", "Read as the professor grading a News & Views midterm, with what the guide says he praised in the best ones. Does the opening make a scientist from another field want to continue? Where does it stop being a story and turn into a compressed protocol or a grant proposal? Which sentence would he have to read twice? Does it use his suggestions from the guide and the student context? Does it look like the examples in the guide?"},
		{"feasibility", "Is the proposed sensor feasible, as the professor asks? Look for hardware that cannot fit or cannot be aligned, equipment nobody confirmed that the article takes for granted, a light dose or a photon budget that does not work in the tissue it reads through, and an idea that has no useful result when one step fails."},
		{"physics and measurement", "Does this measure what it claims? Work the numbers yourself: signal size, noise, photon budget, whether the signal survives the stated scattering, whether each cancellation in the equations really holds. Are the published methods explained correctly? Name any step that assumes what it should prove."},
		{"literature and prior art", "Use web search. Check that every cited paper exists and says what the text claims it says, with the right kind of sample (solution, phantom, mouse, human), that the numbers match the sources, whether the proposed extension has already been done, and whether a better-known result undermines it."},
		{"the proposed tests", "Would the proposed tests answer the question? Look for confounders, missing controls, tests that cannot fail, and comparisons that do not isolate the claimed effect. Is the human study framed as supervised, later work with an independent reference and a control session? Do not ask for protocol detail the article has no room for: ask only for what changes the conclusion."},
		{"logic and consistency", "Do the headline, standfirst, mechanisms, limitations, proposed sensor, tests, figures and conclusion agree with each other? Hunt for numbers that disagree, steps used before they are explained, claims the article never supports, and conclusions that do not follow. Is anything proposed described as if it had been done?"},
	},
	Reply: newsViewsReply,
}

var formats = map[string]*articleFormat{twoPageFormat.Key: &twoPageFormat, newsViewsFormat.Key: &newsViewsFormat, cs264Format.Key: &cs264Format}

// format is what this run writes.
func (r *Run) format() *articleFormat {
	if r.article != nil {
		return r.article
	}
	return &twoPageFormat
}

const (
	extensionStart = "%EXTENSION-START"
	extensionEnd   = "%EXTENSION-END"
)

var (
	extensionMarkRe = regexp.MustCompile(`(?m)^[ \t]*%EXTENSION-(START|END)[ \t]*\n?`)
	extensionRe     = regexp.MustCompile(`(?s)%EXTENSION-START(.*?)%EXTENSION-END`)
	grantHeadingRe  = regexp.MustCompile(`(?i)\\(?:sub)*section\*?\{[^}]*(specific aims|significance|innovation|approach|timeline|milestones)`)
	grantWordingRe  = regexp.MustCompile(`\bAim [1-9]\b|\bgo/no-go\b`)
)

// extensionShare is the part of the body that improves or extends the technology.
func extensionShare(body string) float64 {
	m := extensionRe.FindStringSubmatch(body)
	total := texWords(body)
	if m == nil || total == 0 {
		return 0
	}
	return float64(texWords(m[1])) / float64(total)
}

// formatProblems lists what makes a draft the wrong kind of text, however good it is.
func (r *Run) formatProblems(d *Draft) []string {
	if r.format().Paper {
		return r.paperProblems(d)
	}
	if r.format().Outline {
		return r.outlineProblems(d)
	}
	if r.format().Key != formatNewsViews {
		return nil
	}
	var issues []string
	add := func(format string, args ...any) { issues = append(issues, fmt.Sprintf(format, args...)) }
	if strings.TrimSpace(d.Kicker) == "" {
		add("The KICKER line is missing: the field in capitals, like BIOSENSORS.")
	}
	if n := len(strings.Fields(d.Standfirst)); n < 20 || n > 70 {
		add("The STANDFIRST line is %d words: write two or three sentences, 20 to 70 words.", n)
	}
	if !extensionRe.MatchString(d.Body) {
		add("Put the line %s right before the sections on improving the technology and the line %s right after them, each on its own line.", extensionStart, extensionEnd)
	} else if share := extensionShare(d.Body); share < 1.0/3 {
		add("Only %.0f%% of the words are on improving or extending the technology; the assignment asks for at least one third. Give those sections more room, and shorten the others.", share*100)
	}
	if m := grantHeadingRe.FindStringSubmatch(d.Body); m != nil {
		add("The heading with %q belongs to a grant proposal: use the sections of a News & Views article.", m[1])
	}
	if m := grantWordingRe.FindString(d.Body); m != "" {
		add("%q belongs to a grant proposal: say it as a magazine article would.", m)
	}
	figures := findFigures(d.Body)
	if n := len(figures) + len(tikzPictureRe.FindAllString(d.Body, -1)); n < 3 || n > 4 {
		add("The article has %d figures: use 3 to 4.", n)
	}
	for _, fig := range figures {
		if strings.TrimSpace(fig.Caption) == "" {
			add("Figure %d has no caption: follow its placeholder with \\emph{Figure %d.} and what to see in it.", fig.N, fig.N)
		}
	}
	return issues
}
