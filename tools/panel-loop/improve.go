package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The improvement loop works on one proposal for as long as -duration says:
//
//	refine    the panel reviews and revises until it accepts or runs out of revisions
//	compare   two judges, blind, keep the better of the new version and the best so far
//	skeptic   a skeptic attacks the best version from one angle, and a second model
//	          sorts real holes from false alarms
//	repair    the writer fixes the holes that held up, and the judges see just that:
//	          it stands unless they prefer the old text outright
//
// Each iteration looks from another angle. The best version is on disk at all
// times, so stopping early loses nothing, and a later run can continue from it.

// skepticLens is one angle of attack.
type skepticLens struct {
	Name, Brief string
}

var skepticLenses = []skepticLens{
	{"physics and measurement", "Does this measure what it claims? Work the numbers yourself: signal size, noise, photon budget, whether the signal survives the stated scattering, whether each cancellation in the equations really holds. Name any step that assumes what it should prove."},
	{"experimental design and statistics", "Would these experiments answer the question? Look for confounders, missing controls, data leakage between training and test, too few independent units, success criteria that cannot fail, and comparisons that do not isolate the claimed effect."},
	{"feasibility", "Can one student do this in one semester? Look for equipment nobody confirmed, steps that take longer than the timeline allows, fabrication or alignment that is harder than it sounds, and a plan with no useful result when one step fails."},
	{"literature and prior art", "Use web search. Check that every cited paper exists and says what the text claims it says, that the numbers match the sources, whether this has already been done, and whether a better-known result undermines the idea."},
	{"the professor as a reader", "Read as Prof. Marriott grading this: a non-specialist-friendly proposal in his required structure. Is the point clear in the first paragraph? Is the course science right? Does it address what he cares about, including the specificity of optical rotation against other molecules? Where would he stop reading, or ask what a sentence means?"},
	{"logic and consistency", "Do the aims, approach, success criteria, timeline and figure agree with each other? Hunt for numbers that disagree, steps used before they are defined, claims the plan never tests, and conclusions that do not follow."},
}

// skepticHole is one objection.
type skepticHole struct {
	Severity string `json:"severity"`
	Where    string `json:"where"`
	Claim    string `json:"claim"`
	Why      string `json:"why"`
	Fix      string `json:"fix"`
	Evidence string `json:"evidence"`
}

type skepticReport struct {
	Holes    []skepticHole `json:"holes"`
	Summary  string        `json:"summary"`
	Accepted []string      `json:"-"`
}

type triageResult struct {
	Accepted []string `json:"accepted"`
	Rejected []struct {
		Hole   string `json:"hole"`
		Reason string `json:"reason"`
	} `json:"rejected"`
}

type draftComparison struct {
	Better string  `json:"better"`
	ScoreA float64 `json:"score_a"`
	ScoreB float64 `json:"score_b"`
	Reason string  `json:"reason"`
}

// iterationRecord is one line of the run's history.
type iterationRecord struct {
	N          int           `json:"n"`
	Lens       string        `json:"lens"`
	Skeptic    string        `json:"skeptic"`
	Accepted   bool          `json:"panel_accepted"`
	Adopted    bool          `json:"adopted"`
	Repaired   bool          `json:"repair_adopted"`
	Holes      int           `json:"holes_found"`
	Fixed      int           `json:"holes_upheld"`
	Words      int           `json:"words"`
	Took       time.Duration `json:"took_ns"`
	Finished   time.Time     `json:"finished"`
	Usage      string        `json:"usage"`
	Comparison []string      `json:"comparison"`
}

func (r *Run) skepticPrompt(a Agent, d *Draft, lens skepticLens, iteration int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "TASK: skeptic\nYou are %s, the %s's harshest honest critic. Find the holes before the %s does. Your angle this time: %s.\n\n%s\n\n", a.Label(), r.noun(), r.reader(), lens.Name, lens.Brief)
	b.WriteString(r.contextBlock(true))
	fmt.Fprintf(&b, "THE %s:\n<%s>\n%s\n</%s>\n\n", strings.ToUpper(r.noun()), r.noun(), d.text(), r.noun())
	if len(r.ledger) > 0 {
		b.WriteString("ALREADY RAISED IN EARLIER ITERATIONS. Do not repeat these unless the fix failed:\n")
		for _, l := range r.ledger {
			b.WriteString("- " + l + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(`Rules:
- Find what is really wrong. Do not invent holes to have something to say, and do not nitpick wording. An empty list is a fine answer.
- Work out numbers instead of waving at them. Say what you checked.
- The student's core idea stays. A hole may say the core does not work as claimed, and then the fix is the strongest honest version with a clear failure outcome.
- Every fix must fit the budget (` + r.format().Length + `): say what to cut if it needs room.

Reply with ONLY one JSON object:
{"holes": [{"severity": "fatal, major or minor", "where": "section or sentence", "claim": "what the proposal says", "why": "why it does not hold, with your numbers", "fix": "a specific fix", "evidence": "what you checked, with sources if any"}],
 "summary": "one sentence: what is the weakest point left?"}
`)
	return b.String()
}

func (r *Run) triagePrompt(a Agent, d *Draft, report *skepticReport, lens skepticLens) string {
	holes, _ := json.MarshalIndent(report.Holes, "", "  ")
	var b strings.Builder
	fmt.Fprintf(&b, "TASK: triage\nYou are %s, an independent referee. A skeptic attacked this %s from the angle of %s. Check each objection yourself: critics also make mistakes.\n\n", a.Label(), r.noun(), lens.Name)
	b.WriteString(r.contextBlock(false))
	fmt.Fprintf(&b, "THE %s:\n<%s>\n%s\n</%s>\n\nTHE OBJECTIONS:\n%s\n", strings.ToUpper(r.noun()), r.noun(), d.text(), r.noun(), holes)
	b.WriteString(`
Uphold an objection only if you agree after checking it, it matters to a reader or to the science, and its fix fits ` + r.format().PageLimit + `. Reject false alarms and matters of taste, with the reason. Prefer fixes that make the text simpler.
` + r.format().RefereeRule + `
Reply with ONLY one JSON object:
{"accepted": ["a required change for the writer: where, what is wrong, what to do"], "rejected": [{"hole": "short name", "reason": "why"}]}
`)
	return b.String()
}

func (r *Run) repairHolesPrompt(a Agent, d *Draft, accepted []string, lens skepticLens) string {
	var b strings.Builder
	fmt.Fprintf(&b, "TASK: revise\nYou are %s, the panel's writer. A skeptic looked at this %s from the angle of %s, and a referee upheld these objections. Fix them.\n\n", a.Label(), r.noun(), lens.Name)
	b.WriteString(r.contextBlock(true))
	fmt.Fprintf(&b, "CURRENT %s:\n<draft>\n%s\n</draft>\n\nREQUIRED CHANGES:\n", strings.ToUpper(r.noun()), d.text())
	for i, m := range accepted {
		fmt.Fprintf(&b, "%d. %s\n", i+1, m)
	}
	if r.cfg.words > 0 {
		fmt.Fprintf(&b, `
Fix each one properly, and keep everything else that works. Body must be %d words ±10%% (%s); section budgets: %s. Make room by cutting. %s No fabricated data.

`, r.cfg.words, r.format().Length, r.sectionBudget(), r.format().repairNote())
	} else {
		fmt.Fprintf(&b, "\nFix each one properly, and keep everything else that works. %s %s No fabricated data.\n\n", r.lengthRule(), r.format().repairNote())
	}
	b.WriteString(r.format().Reply + "\n")
	return b.String()
}

func (r *Run) comparePrompt(a Agent, first, second *Draft) string {
	var b strings.Builder
	fmt.Fprintf(&b, "TASK: compare-drafts\nYou are %s, a judge. Two versions of one %s follow, in random order. %s\n\n", a.Label(), r.format().Name, r.format().judgeFor())
	b.WriteString(r.contextBlock(false))
	b.WriteString("VERSION A:\n<a>\n" + first.text() + "\n</a>\n\nVERSION B:\n<b>\n" + second.text() + "\n</b>\n\n")
	if r.changeRequest != "" {
		b.WriteString("One version makes this change, which the student asked for:\n<request>\n" + r.changeRequest + "\n</request>\nThe request is settled: don't prefer a version for keeping what it removes. Judge whether the change is carried out well and whether it breaks the science or the writing.\n\n")
	}
	extra := r.format().judgeExtra()
	if r.requirements != "" && !r.format().Paper {
		extra += "- requirements: the version that better meets the student's requirements wins a close call.\n"
	}
	b.WriteString("RUBRIC:\n" + rubricText() + extra + `
Judge the science and the writing as they stand, not how long or how technical the text looks. Score each out of 10.

Reply with ONLY one JSON object:
{"better": "A or B", "score_a": 0, "score_b": 0, "reason": "the deciding difference, in one or two sentences"}
`)
	return b.String()
}

// runSkeptic attacks the draft, and a second model referees. The referee is
// neither the skeptic nor the writer, whenever the panel allows it.
func (r *Run) runSkeptic(ctx context.Context, d *Draft, iteration int) (*skepticReport, skepticLens, Agent, error) {
	lenses := r.format().Lenses
	lens := lenses[(iteration-1)%len(lenses)]
	critics := r.panelWithout(r.cfg.writer)
	skeptic := critics[(iteration-1)%len(critics)]
	referee := critics[iteration%len(critics)]

	r.phase("Skeptic")
	r.logf("iteration %d: %s is the skeptic (%s)", iteration, skeptic.Name(), lens.Name)
	var report skepticReport
	if err := r.askJSON(ctx, skeptic, "skeptic", r.skepticPrompt(skeptic, d, lens, iteration), r.cfg.web, &report); err != nil {
		return nil, lens, skeptic, err
	}
	r.logf("    %d holes found: %s", len(report.Holes), firstLine(report.Summary))
	if len(report.Holes) == 0 {
		return &report, lens, skeptic, nil
	}
	r.phase("Referee")
	var triage triageResult
	if err := r.askJSON(ctx, referee, "triage", r.triagePrompt(referee, d, &report, lens), false, &triage); err != nil {
		return &report, lens, skeptic, err
	}
	report.Accepted = dedupe(triage.Accepted)
	r.logf("    %s upheld %d, rejected %d", referee.Name(), len(report.Accepted), len(triage.Rejected))

	for _, a := range report.Accepted {
		r.ledger = append(r.ledger, fmt.Sprintf("[%s, upheld] %s", lens.Name, oneLine(a, 220)))
	}
	for _, x := range triage.Rejected {
		r.ledger = append(r.ledger, fmt.Sprintf("[%s, rejected] %s: %s", lens.Name, oneLine(x.Hole, 80), oneLine(x.Reason, 140)))
	}
	// Old entries are the least useful, and each prompt carries them all.
	if len(r.ledger) > 60 {
		r.ledger = r.ledger[len(r.ledger)-60:]
	}
	return &report, lens, skeptic, nil
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		return s[:max] + "..."
	}
	return s
}

// panelWithout is the panel without the given member.
func (r *Run) panelWithout(key string) []Agent {
	var out []Agent
	for _, k := range r.order {
		if k != key {
			out = append(out, r.agents[k])
		}
	}
	return out
}

// compareDrafts asks the judges, blind and in random order, whether the candidate
// beats the best so far. A tie keeps the best so far, unless tieAdopts says otherwise.
func (r *Run) compareDrafts(ctx context.Context, best, candidate *Draft, tieAdopts bool) (bool, []string) {
	r.phase("Compare")
	wins, votes := 0, 0
	var notes []string
	var oldSum, newSum float64
	for _, judge := range r.judges() {
		flipped := rand.Intn(2) == 0
		a, b := best, candidate
		if flipped {
			a, b = candidate, best
		}
		var c draftComparison
		if err := r.askJSON(ctx, judge, "compare-drafts", r.comparePrompt(judge, a, b), false, &c); err != nil {
			r.logf("    warning: %s could not judge: %s", judge.Name(), firstLine(err.Error()))
			continue
		}
		votes++
		pickedCandidate := strings.EqualFold(strings.TrimSpace(c.Better), "B") != flipped
		oldScore, newScore := c.ScoreA, c.ScoreB
		if flipped {
			oldScore, newScore = c.ScoreB, c.ScoreA
		}
		if pickedCandidate {
			wins++
		}
		oldSum, newSum = oldSum+oldScore, newSum+newScore
		note := fmt.Sprintf("%s: old %.1f, new %.1f. %s", judge.Name(), oldScore, newScore, oneLine(c.Reason, 200))
		notes = append(notes, note)
		r.logf("    %s", note)
	}
	adopted := votes > 0 && (wins*2 > votes || tieAdopts && wins*2 == votes)
	if votes > 0 {
		oldMean, newMean := oldSum/float64(votes), newSum/float64(votes)
		r.state.mu.Lock()
		r.lastCompare = [2]float64{oldMean, newMean}
		if adopted {
			r.state.bestScore = newMean
			r.state.wins++
		} else if r.state.bestScore == 0 {
			r.state.bestScore = oldMean
		}
		r.state.mu.Unlock()
	}
	return adopted, notes
}

// judgeable cuts a version to its page limit, as judges compare what could ship.
func (r *Run) judgeable(ctx context.Context, d *Draft, iteration int) *Draft {
	fitted := r.fitPages(ctx, d)
	if fitted != d {
		dir := r.iterationDir(iteration)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "before-fit.tex"), []byte(d.source()), 0o644)
	}
	return fitted
}

// repairBest has the writer make a requested fix. The result goes straight to the judges, so a
// refine step can't bury it in other changes, and it stands unless they prefer the old text outright.
func (r *Run) repairBest(ctx context.Context, writer Agent, best *Draft, prompt string, holes []string, iteration int, rec *iterationRecord) (*Draft, error) {
	r.phase("Repair")
	repaired, err := r.askDraft(ctx, writer, "revise", prompt, r.cfg.web)
	if err != nil {
		r.openHoles = append(r.openHoles, holes...)
		return best, err
	}
	repaired = r.judgeable(ctx, r.prepare(ctx, writer, repaired), iteration)
	adopted := false
	if problems := r.formatProblems(repaired); len(problems) > 0 {
		r.logf("iteration %d: the repair is not judged, as it is the wrong kind of text: %s", iteration, firstLine(problems[0]))
	} else {
		var notes []string
		adopted, notes = r.compareDrafts(ctx, best, repaired, true)
		rec.Comparison = append(rec.Comparison, notes...)
	}
	if !adopted {
		r.logf("iteration %d: the judges reject the repair, so %d upheld holes stay open", iteration, len(holes))
		r.iterationLine("Repair rejected: %s stay open.", plural(len(holes), "upheld objection"))
		r.openHoles = append(r.openHoles, holes...)
		return best, nil
	}
	rec.Repaired = true
	r.iterationLine("Repair stands: %s fixed (judges %.1f vs %.1f).", plural(len(holes), "objection"), r.lastCompare[1], r.lastCompare[0])
	_ = repaired.save(r.out)
	r.newBest(repaired)
	r.logf("iteration %d: the repair is the best so far (%d words)", iteration, texWords(repaired.Body))
	return repaired, nil
}

// leftoverHoles is what earlier iterations upheld and no version on disk has fixed: a run
// that stopped, or an older run whose repairs were lost to a later comparison.
func (r *Run) leftoverHoles(last int) []string {
	var holes []string
	for n := last; n >= 1; n-- {
		var rec iterationRecord
		b, err := os.ReadFile(filepath.Join(r.iterationDir(n), "record.json"))
		if err != nil || json.Unmarshal(b, &rec) != nil || rec.Repaired {
			break
		}
		var skeptic struct {
			Accepted []string `json:"upheld"`
		}
		if b, err := os.ReadFile(filepath.Join(r.iterationDir(n), "skeptic.json")); err == nil && json.Unmarshal(b, &skeptic) == nil {
			holes = append(skeptic.Accepted, holes...)
		}
		// A version adopted here held the repairs up to the iteration before.
		if rec.Adopted {
			break
		}
	}
	return holes
}

// applyChange makes what the student asks for in -change. Only what the judges let stand goes further.
func (r *Run) applyChange(ctx context.Context, d *Draft) (*Draft, error) {
	change, err := os.ReadFile(r.cfg.changePath)
	if err != nil {
		return nil, err
	}
	writer := r.agents[r.cfg.writer]
	r.logf("change: %s makes the change in %s", writer.Name(), r.cfg.changePath)
	r.changeRequest = strings.TrimSpace(string(change))
	defer func() { r.changeRequest = "" }()
	var rec iterationRecord
	changed, err := r.repairBest(ctx, writer, d, r.changePrompt(writer, d, string(change)), nil, nextIteration(r.out), &rec)
	if err != nil {
		return nil, fmt.Errorf("making the change: %w", err)
	}
	if !rec.Repaired {
		return nil, errors.New("the judges rejected the change, so nothing was published")
	}
	return changed, nil
}

// repairLeftovers fixes what a resumed run inherits, and notes it so that no later resume repeats it.
func (r *Run) repairLeftovers(ctx context.Context, writer Agent, best *Draft, last int) *Draft {
	holes := r.leftoverHoles(last)
	if len(holes) == 0 {
		return best
	}
	r.logf("improve: repairing %d holes upheld earlier and fixed in no version so far", len(holes))
	var rec iterationRecord
	path := filepath.Join(r.iterationDir(last), "record.json")
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &rec)
	}
	repaired, err := r.repairBest(ctx, writer, best, r.repairHolesPrompt(writer, best, holes, skepticLens{Name: "several angles"}), holes, last, &rec)
	if err != nil {
		r.logf("    warning: %s", firstLine(err.Error()))
		return best
	}
	if b, err := json.MarshalIndent(rec, "", "  "); err == nil {
		_ = os.WriteFile(path, b, 0o644)
	}
	return repaired
}

// finishReserve is the time kept for drawing figures and publishing at the end.
func finishReserve(duration time.Duration) time.Duration {
	reserve := duration / 6
	if reserve > 40*time.Minute {
		reserve = 40 * time.Minute
	}
	return reserve
}

// improve runs iterations until the time is up, and returns the best version.
func (r *Run) improve(ctx context.Context, start *Draft, startedAt time.Time) *Draft {
	writer := r.agents[r.cfg.writer]
	deadline := startedAt.Add(r.cfg.duration)
	reserve := finishReserve(r.cfg.duration)
	// Each further figure needs its own attempts and validators.
	if n := len(findFigures(start.Body)); n > 1 {
		reserve += time.Duration(n-1) * 10 * time.Minute
	}
	if limit := r.cfg.duration / 3; reserve > limit {
		reserve = limit
	}
	if r.paper != nil {
		// No figures to draw and nothing to publish: only the last fit.
		reserve = min(r.cfg.duration/20, 10*time.Minute)
	}
	best := start
	r.improving = true
	_ = best.save(r.out)
	// A resumed run remembers what earlier iterations already raised.
	if b, err := os.ReadFile(filepath.Join(r.out, "ledger.md")); err == nil && len(r.ledger) == 0 {
		for _, line := range strings.Split(string(b), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				r.ledger = append(r.ledger, line)
			}
		}
	}

	first := nextIteration(r.out)
	var last time.Duration
	// whyStop says why that iteration should not start, if so.
	whyStop := func(iteration int) string {
		if r.cfg.maxIterations > 0 && iteration-first >= r.cfg.maxIterations {
			return fmt.Sprintf("reached -iterations %d", r.cfg.maxIterations)
		}
		// Start another only if it can probably finish before the reserved time.
		left := time.Until(deadline) - reserve
		if r.cfg.duration > 0 && (left <= 0 || (last > 0 && left < last/2)) {
			return fmt.Sprintf("time is up, %s of the run left for figures and publishing", time.Until(deadline).Round(time.Minute))
		}
		return ""
	}
	if whyStop(first) == "" {
		best = r.repairLeftovers(ctx, writer, best, first-1)
	}
	r.loadRecords()
	for iteration := first; ; iteration++ {
		if why := whyStop(iteration); why != "" {
			r.logf("improve: %s", why)
			break
		}
		if ctx.Err() != nil {
			break
		}
		began := time.Now()
		r.refreshResults()
		r.logf("==== iteration %d (%s left) | %s", iteration, time.Until(deadline).Round(time.Minute), r.limits.summary())
		rec := iterationRecord{N: iteration}
		r.state.mu.Lock()
		r.state.iteration = iteration
		r.state.mu.Unlock()

		// Refine: the panel reviews and revises.
		if !r.cfg.noRefine {
			refined, accepted, err := r.reviewLoop(ctx, writer, best)
			rec.Accepted = accepted
			if stopOnError(r, err) {
				break
			}
			refined = r.judgeable(ctx, refined, iteration)

			// Compare: only an improvement replaces the best version, and only of the right kind.
			if problems := r.formatProblems(refined); len(problems) > 0 && refined != best {
				r.logf("iteration %d: not judged, as it is the wrong kind of text: %s", iteration, firstLine(problems[0]))
				r.iterationLine("Review: the revision is not judged, it breaks a rule: %s", oneLine(problems[0], 160))
			} else if refined != best {
				adopted, notes := r.compareDrafts(ctx, best, refined, false)
				rec.Adopted, rec.Comparison = adopted, notes
				if adopted {
					best = refined
					_ = best.save(r.out)
					r.newBest(best)
					r.logf("iteration %d: the new version is the best so far (%d words)", iteration, texWords(best.Body))
					r.iterationLine("Review: new best (judges %.1f vs %.1f).", r.lastCompare[1], r.lastCompare[0])
				} else {
					r.logf("iteration %d: the judges keep the previous version", iteration)
					r.iterationLine("Review: kept previous (judges %.1f vs %.1f).", r.lastCompare[0], r.lastCompare[1])
				}
			} else {
				r.iterationLine("Review: the panel accepted the version as it is.")
			}
		}

		// Skeptic: attack the best version, then repair what holds up.
		report, lens, skeptic, err := r.runSkeptic(ctx, best, iteration)
		rec.Lens, rec.Skeptic = lens.Name, skeptic.Name()
		if report != nil {
			rec.Holes, rec.Fixed = len(report.Holes), len(report.Accepted)
		}
		if stopOnError(r, err) {
			r.saveIteration(rec, began, best, report)
			break
		}
		if report != nil {
			r.iterationLine("Skeptic: %s, %d upheld.", plural(len(report.Holes), "objection"), len(report.Accepted))
		}
		if report != nil && len(report.Accepted) > 0 {
			r.logf("iteration %d: %s repairs %d holes", iteration, writer.Name(), len(report.Accepted))
			repaired, err := r.repairBest(ctx, writer, best, r.repairHolesPrompt(writer, best, report.Accepted, lens), report.Accepted, iteration, &rec)
			best = repaired
			if stopOnError(r, err) {
				r.saveIteration(rec, began, best, report)
				break
			}
		}
		r.saveIteration(rec, began, best, report)
		last = time.Since(began)
	}
	r.improving = false
	return best
}

// stopOnError reports whether the loop should end: out of time or cancelled. Any
// other failure is one bad call, and the next iteration tries again.
func stopOnError(r *Run, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errOutOfTime) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		r.logf("improve: stopping: %s", firstLine(err.Error()))
		return true
	}
	r.logf("    warning: %s", firstLine(err.Error()))
	return false
}

// loadRecords brings a resumed run's earlier iterations into its report.
func (r *Run) loadRecords() {
	paths, _ := filepath.Glob(filepath.Join(r.out, "iterations", "iteration-*", "record.json"))
	sort.Strings(paths)
	for _, path := range paths {
		var rec iterationRecord
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &rec) == nil {
			r.iterations = append(r.iterations, rec)
		}
	}
}

func (r *Run) iterationDir(n int) string {
	return filepath.Join(r.out, "iterations", fmt.Sprintf("iteration-%02d", n))
}

var iterationDirRe = regexp.MustCompile(`^iteration-(\d+)$`)

// nextIteration continues the numbering of a run that was stopped and resumed.
func nextIteration(out string) int {
	entries, _ := os.ReadDir(filepath.Join(out, "iterations"))
	next := 1
	for _, e := range entries {
		if m := iterationDirRe.FindStringSubmatch(e.Name()); m != nil {
			if n, _ := strconv.Atoi(m[1]); n >= next {
				next = n + 1
			}
		}
	}
	return next
}

func (r *Run) saveIteration(rec iterationRecord, began time.Time, best *Draft, report *skepticReport) {
	rec.Took, rec.Finished, rec.Words, rec.Usage = time.Since(began), time.Now(), texWords(best.Body), r.limits.summary()
	r.iterations = append(r.iterations, rec)
	dir := r.iterationDir(rec.N)
	_ = os.MkdirAll(dir, 0o755)
	if report != nil {
		if b, err := json.MarshalIndent(struct {
			Holes    []skepticHole `json:"holes"`
			Summary  string        `json:"summary"`
			Accepted []string      `json:"upheld"`
		}{report.Holes, report.Summary, report.Accepted}, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "skeptic.json"), b, 0o644)
		}
	}
	if b, err := json.MarshalIndent(rec, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "record.json"), b, 0o644)
	}
	_ = os.WriteFile(filepath.Join(dir, "best.tex"), []byte(best.source()), 0o644)
	_ = os.WriteFile(filepath.Join(r.out, "ledger.md"), []byte(strings.Join(r.ledger, "\n")+"\n"), 0o644)
	r.logf("iteration %d done in %s: %d holes, %d upheld, best is %d words | %s", rec.N, rec.Took.Round(time.Minute), rec.Holes, rec.Fixed, rec.Words, rec.Usage)
	r.iterationNote(rec)
}

// restoreFigures turns validated pictures back into placeholders while the text
// changes, and keeps them to seed the drawer at the end.
func (r *Run) restoreFigures(d *Draft, from string) *Draft {
	r.figureSeeds = map[int]string{}
	body := d.Body
	n := 0
	body = figureBlockRe.ReplaceAllStringFunc(body, func(block string) string {
		n++
		pic := tikzPictureRe.FindString(block)
		r.figureSeeds[n] = pic
		spec := fmt.Sprintf("Figure %d to draw: what its caption and the text say.", n)
		if b, err := os.ReadFile(filepath.Join(from, "figures", fmt.Sprintf("figure-%d.spec.txt", n))); err == nil && strings.TrimSpace(string(b)) != "" {
			spec = strings.TrimSpace(string(b))
		}
		return `\placeholder{` + spec + `}`
	})
	next := *d
	next.Body = body
	if n > 0 {
		r.logf("improve: %d figures become placeholders while the text changes; the drawer starts from them at the end", n)
	}
	// Kept in the run's own directory, so a resumed run still has them.
	dir := filepath.Join(r.out, "figures")
	_ = os.MkdirAll(dir, 0o755)
	for k, pic := range r.figureSeeds {
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("figure-%d.seed.tex", k)), []byte(pic+"\n"), 0o644)
	}
	for _, fig := range findFigures(next.Body) {
		if r.figureSeeds[fig.N] != "" {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("figure-%d.seed.tex", fig.N))); err == nil {
			r.figureSeeds[fig.N] = strings.TrimSpace(string(b))
		}
	}
	return &next
}

var figureBlockRe = regexp.MustCompile(`(?s)(?:\\begin\{center\}\s*)?\\begin\{tikzpicture\}.*?\\end\{tikzpicture\}(?:\s*\\end\{center\})?`)

// writeComparison explains how the new version came about.
func (r *Run) writeComparison(old, final *Draft) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Run report\n\nThis run started from %d words and ended at %d.\n\n", texWords(old.Body), texWords(final.Body))
	if len(r.openHoles) > 0 {
		b.WriteString("## Upheld, but the judges rejected the repair: still open\n\n")
		for _, h := range r.openHoles {
			b.WriteString("- " + h + "\n")
		}
		b.WriteString("\n")
	}
	if len(r.iterations) > 0 {
		b.WriteString("| Iteration | Skeptic | Angle | Holes | Upheld | Panel accepted | Took | Usage after |\n|---|---|---|---|---|---|---|---|\n")
		for _, i := range r.iterations {
			fmt.Fprintf(&b, "| %d | %s | %s | %d | %d | %v | %s | %s |\n", i.N, i.Skeptic, i.Lens, i.Holes, i.Fixed, i.Accepted, i.Took.Round(time.Minute), i.Usage)
		}
		b.WriteString("\n## What the judges said\n\n")
		for _, i := range r.iterations {
			for _, c := range i.Comparison {
				fmt.Fprintf(&b, "- Iteration %d, adopted %v. %s\n", i.N, i.Adopted || i.Repaired, c)
			}
		}
	}
	if len(r.ledger) > 0 {
		sorted := append([]string(nil), r.ledger...)
		sort.Strings(sorted)
		b.WriteString("\n## Every objection, upheld or rejected\n\n")
		for _, l := range sorted {
			b.WriteString("- " + l + "\n")
		}
	}
	_ = os.WriteFile(filepath.Join(r.out, "comparison.md"), []byte(b.String()), 0o644)
}

// reader is who reads the text in the end, for the skeptic.
func (r *Run) reader() string {
	switch {
	case r.format().Key == formatCS264Paper:
		return "professor and the program committee"
	case r.format().Paper:
		return "reviewers"
	}
	return "professor"
}
