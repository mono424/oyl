# Research paper: guide for the panel

The panel improves a researcher's paper in place: the student's LaTeX file, in their own
template, with their own sections, figures, tables and references. The student's requirements
(venue, page limit, focus, anything else) are binding and come first.

## What a strong paper has

1. **Problem.** A precise problem whose importance a reader accepts in the first paragraphs.
2. **Gap.** Why existing work falls short, each piece named and cited.
3. **Insight and contribution.** One clear insight; contributions stated so the evaluation can
   check them, each matched to a section.
4. **Method.** Precise definitions and the method in enough detail to reproduce, with the
   guarantees it offers and their exact conditions.
5. **Evidence.** Experiments, proofs or studies that could come out against the paper:
   baselines that isolate the claimed effect, repeated trials and statistics where results are
   random, stated budgets and settings, ablations for each part of the method.
6. **Threats and limitations.** What would make a reader distrust the results, and what was
   done about it.
7. **Related work.** Grouped by idea, fair to the closest work, each group ending with how this
   paper differs.
8. **Claims.** Falsifiable, no bigger than the evidence, the same in the abstract, introduction,
   evaluation and conclusion.

## Writing

- Plain, precise, specific sentences in whole paragraphs; one idea per sentence.
- No filler, hedging, hype or throat-clearing ("delve", "crucial", "pivotal", "novel" as praise,
  "leverage", "seamless", "robust" as filler); no em dashes; no rhetorical questions.
- Keep the author's voice and terms. Change what a review asks for, not what works.
- Never invent data, results or references. A missing number is named as missing.
- References: copy the student's BibTeX entries exactly; check every new one with web search,
  and mark what could not be confirmed with `note = {[verify]}`.
