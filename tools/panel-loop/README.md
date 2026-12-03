# panel-loop

(Formerly proposal-loop. Build: `CGO_ENABLED=0 go build -o panel-loop .`; the binary is `panel-loop`.)

A small Go program (standard library only) that puts three models on a panel and has
them produce a **BioE 163/263 midterm**, a two-column News & Views article, for a subject
you give it. `-format two-page` writes a grant-style two-page proposal instead, and
`-format cs264-outline` plans a **CS 264 final project paper** as a detailed LaTeX outline,
never as prose (see [CS 264 outline](#cs-264-outline)).

| Panelist | Model | Called through |
|---|---|---|
| Astra | `gpt-6-astra` | `codex exec` |
| Opus | `claude-opus-5-5` | `claude -p` |
| Fable | `claude-fable-5-1` | `claude -p` |

## Loop

```
round 1..N (ideation)
  brainstorm   Astra + Opus each propose ideas (JSON), in parallel
  evaluate     all three score every new idea against the course rubric
               (a model's score on its own idea is excluded)
  discuss      Astra -> Opus -> Fable, each sees what the others said
  decide       each votes refine | explore | write, with focus ids and direction
               majority wins; "write" allowed from -min-rounds, forced on the last round

writing
  write        the writer (default Opus) drafts the proposal from the chosen idea,
               the ideas to merge, the panel direction and the discussion
  prepare      the writer repairs bad LaTeX and cuts a body over 110% of -words (max 3 passes)
  loop up to -revisions times:
    review     the two non-writers review it as the professor would (JSON)
    discuss    all three discuss the reviews
    decide     accept | revise with required changes
               a body outside 75–110% of -words is never accepted
    revise     the writer applies the required changes, then prepare again
```

**Length.** Before figures are drawn, `fit` compiles the proposal in pdflatex with a blank 5 cm box for each
figure, and the writer cuts until it fits two pages. During a long run this happens before each comparison,
so judges see what would ship. A cut that changes a figure placeholder or caption is refused. Word counts
alone can't promise this.

A figure drawer then turns each `\placeholder{Figure N ...}` into a TikZ picture (see Figures). The
writer works in LaTeX throughout, and the final proposal becomes a LaTeX document in
your TalkToBolo course, so you can preview the PDF in the app:

```
publish
  check        refuses LaTeX that would render wrongly (see below), compiling it when pdflatex exists
  upload       Go calls TalkToBolo's MCP server directly with your API key, no model involved
  update       a later publish from the same run updates the same document, papers included
  verify       Go reads the stored document back and compares it byte for byte with proposal.tex
```

The checks catch split formulas (`$\mu$s` instead of `$\mu_s'$`), Unicode symbols, Markdown, unescaped
`%`, `&`, `#`, `_` and citations without a paper. During a run, the writer repairs what they find
before any review call is spent.

Create a key once in the app under Settings, API keys, then either set `TALKTOBOLO_API_KEY` or save
it in `~/.config/proposal-loop/talktobolo.key`.

## Long runs: time budget, limits and the skeptic

`-duration 6h` keeps improving the proposal for that long. Each iteration:

1. **Refine:** the panel reviews and revises, as above (at most `-revisions`).
2. **Compare:** the new version is first cut to two pages (see Length), then two judges see it and the best so
   far, in random order. Only a win replaces the best, so a run can never end worse than it started.
3. **Skeptic:** a panelist attacks the best version from one angle. The angles rotate: physics and
   measurement, experimental design and statistics, feasibility, literature (with web search), the
   professor as a reader, logic and consistency. The skeptic rotates too, and never the writer.
4. **Referee:** another panelist checks each objection and upholds only the real ones. `ledger.md` keeps every objection, so none repeats.
5. **Repair:** the writer fixes what was upheld, and the judges see just that change, cut to its page limit. It stands unless they prefer the old text outright, so a tie can't lose a correction. What they reject is listed as open in `comparison.md`.

`-no-refine` skips step 1, which takes most of an iteration's time, so more skeptics get their turn.

Figures are drawn once at the end, from the best text, starting from any validated picture. Time for that
is reserved (at most 40 minutes). Add `-iterations N` to cap the count.

**Limits.** Before each model call the guard checks real usage: `codex app-server` for OpenAI, free, and
the windows every claude call reports for Anthropic. At `-usage-ceiling` (default 90%) of any window, or
when a provider refuses a call, it waits until the reset, looks again, and continues. Calls never spill
into paid Codex credits. If a limit outlasts the time budget, the run finishes with the best version;
publishing uses no model. Waiting is logged, and `comparison.md` shows usage after every iteration.

```sh
./panel-loop -duration 6h -from runs/first -out runs/second -title-suffix " (v2)" \
  -idea idea.md -context notes.md
```

`-from` starts from an earlier run, and a new `-out` publishes a second document, so both can be compared
in the app. If a run stops, the same command continues from its own `-out` directory with `-from` set to it,
and starts by repairing everything upheld earlier that no version has fixed.
`comparison.md` holds each iteration's numbers, the judges' reasons and every objection.

## Figures

The drawer (`-drawer`, default Opus) draws, and the two other panelists validate. A picture replaces
its placeholder only after passing every gate, with up to `-figure-attempts` tries:

1. **Lint:** one picture, no forbidden commands (`\input`, `\write18`, `\includegraphics`), ASCII only, and no
   sizes like `\footnotesize` that mean 8 pt in the app's 10 pt engine and 9 pt in the 11 pt PDF.
2. **Compile:** the whole document in real `pdflatex`.
3. **Render:** TalkToBolo's own TeX engine, TikZJax from the deployed app, in headless Chrome. This is
   how the app's preview and PDF draw it. Overlapping and clipped labels, text under 7 pt and pictures
   over 16 x 5.5 cm are measured in the result, and TeX's own errors go back to the drawer.
4. **Validate:** both validators look at the rendered image, with the proposal, caption and measured text size beside it.

A **final check** runs when all figures are drawn. It confirms the finished document holds exactly the
validated pictures and still compiles, draws them again from it, and has the validators judge them in
context (the claude panelist also reads the compiled PDF). A figure it rejects gets one more round. A
figure that never passes stays a red placeholder and is reported, so nothing unvalidated is published.

A picture carried over with no open objections goes through the gates before the drawer is asked again.
Results are in `figures/`: each picture's `.tex`, `.png` and `.svg`, every verdict, and `report.md`.
`-figures DIR` draws for an existing run and publishes it, unless a figure fails; with `-change FILE` the writer first makes the change that file asks for, and the judges, who see the request, check how well it was done; `-no-figures` skips the stage. Needs Chrome
(or `CHROME=/path`).

## Midterm format

The Fall 2026 course asks for a News & Views article of about 2,000 words with at least one third on improving
the technology, so that is the default. Its course guide (`midterm_guide.md`, private, see Course guides) holds the professor's
instructions and what he praised in graded examples. The article has a kicker, a headline, a standfirst and 3 to 4
figures of one column each (8.2 cm wide), in a two-column document that prints its own masthead with
`\twocolumn[...]`. The writer marks the part on the improvement with `%EXTENSION-START` and `%EXTENSION-END`.
A draft is sent back and never adopted when its share is under one third, when it uses grant headings such as
Specific Aims, or when its figures or head are missing. Judges and skeptics read with the same standard.

`-convert` with `-from` first rewrites a finished two-page proposal as this article, and its old picture does not
carry over:

```sh
./panel-loop -duration 4h -from runs/adaptive-earlobe-v2 -convert -out runs/adaptive-earlobe-midterm \
  -author Khadim -idea idea-midterm.md -context dossier-midterm.md
```

## CS 264 outline

`-format cs264-outline` plans the final project paper of UC Berkeley CS 264 (Program Analysis for
Software Engineering, Prof. Koushik Sen). The course allows AI "for anything, except writing", so
the panel never writes the paper: it writes the kind of outline the student's midterm outline is,
with sections, bullets that each state one claim and its evidence (a citation, table, figure,
algorithm, definition or results number), definitions, tables, algorithms, figure specs, `\todo{}`
notes for open decisions, `\lec{N}` lecture tags and checked BibTeX. The student writes every sentence.

```sh
./panel-loop -format cs264-outline -author "Khadim Fall" \
  -seed-tex ".../04 - Midterm Paper - Divergence-Guided Fuzzing/paper.tex" \
  -results ~/dev/cs264-divergence-fuzzing/results \
  -duration 4h -out runs/cs264-final-outline
```

- `-seed-tex FILE` starts from an existing outline (the midterm's) instead of brainstorming: the writer
  turns it into the final-paper outline, then the panel reviews and revises it. Its BibTeX comes from
  `-seed-bib`, else the file its `\bibliography{}` names, else `references.bib` beside it. Its own TikZ
  pictures seed the figure drawer, and with `-no-figures` they are put back unchanged. The seed is only read.
- `-results PATH` (repeatable; a file or a directory such as `results/` with `summary.md`,
  `results.json`, `figures/*.pdf`) is the **only source of result numbers and plots**. The files go into
  every prompt and are read again before every iteration, so results that land during a long run count.
  A path that does not exist yet is noted, and every result stays a `\todo{}`.
- `-paper-pages N` (default 10) is the page limit the outline plans for, excluding references. The real
  format, length and deadline are on bCourses; the guide assumes ACM acmart, sigplan two-column.
- Reviewers, judges and skeptics read as Prof. Sen and as a PLDI/ICSE/FSE program-committee reviewer. The
  skeptic angles are novelty against FuzzFactory/IJON/Mallory/Modulo/ER-pi, soundness of the feedback
  design, evaluation methodology and statistics (Klees et al. 2018), threats to validity, a related-work
  search on the web, and clarity of the claims. The referee upholds any objection about unsupported
  numbers or prose, and rejects fixes that would add either.
- TalkToBolo does **not** get the outline unless `-bolo-course` is passed explicitly: the default course
  is the BioE one, so this format behaves as `-no-bolo`, and `-publish` refuses without a course.

Go checks every draft before any reviewer sees it, and sends what fails back to the writer
(`repair`); a draft that still fails is never accepted or adopted:

| Check | Rule |
|---|---|
| prose | no paragraph over 25 words outside itemize/enumerate/description (tables, algorithms, figures, math and code are exempt); no bullet, definition or caption over 40 words |
| results | in the abstract, introduction, evaluation, discussion and conclusion, a number must appear in the results files (integers exactly, decimals may be rounded, a percentage may be a ratio x100); anything else goes in `\todo{}`. Labels (RQ1, M3, Section 5), years, units, `p < 0.05` and `(1)` enumerators are not results |
| plots, tables | `\includegraphics` only of a figure in the results, `\input` only of a `.tex` table in the results (both found through `\graphicspath`/`\input@path`); a drawer placeholder that asks for a plot, histogram or curve is refused, and so is TikZ with `plot`/`\addplot` |
| structure | Introduction, Evaluation, Related Work, Threats to Validity and Conclusion sections; no teammate (solo author) |
| LaTeX | citations (`\citep`, `\citet`) against the BibTeX, every entry cited, entries with author, title, venue, year and escaped `&`; Unicode and split formulas as for the BioE formats; a real pdflatex compile |

The number check proves only that a number occurs in some results file, not that it means what the
bullet says: with thousands of numbers in `results.json`, a small integer almost always occurs. Reviewers
and the referee check the meaning (and that nothing is computed from the files, such as a new mean).

The run directory holds `proposal.tex` (the outline, `\graphicspath` set to the results) and
`references.bib`; `latexmk -pdf proposal.tex` builds it there. Its course guide is `cs264_guide.md` (private, see Course guides).

`-ping` asks each panelist for one sentence and exits: a cheap check that codex and claude work,
and that no personal plugin reaches the reply (a claude call that loads a non-builtin plugin is refused).

## Oyl / paper mode

`-paper DIR` improves an existing LaTeX paper in its own folder, in place. This is how Oyl runs the
loop as an agent harness on the paper open in Oyl.

```sh
./panel-loop -paper ~/papers/my-paper -format paper -template keep -pages 10 \
  -writer opus -panel astra,opus,fable -judges astra,fable -duration 2h \
  -requirements req.txt -results ~/experiments/results -out ~/Library/Caches/oyl/panel/run-1 -events
```

- The main file (`-main`, else `main.tex`, else the only `.tex` with `\documentclass`) is the starting
  draft. Its preamble stays verbatim, unless `-template` replaces the class. The panel works on the
  document body (everything between `\begin{document}` and `\end{document}`, `\maketitle` and
  `\bibliography` included) and on the BibTeX.
- No brainstorming and no figure drawer: existing figures and TikZ stay as they are. `-no-bolo` and
  `-no-figures` are implied. `-duration` or `-iterations` is required.
- After every new best version (the converted or repaired start, each comparison win, each repair
  that stands) the main file and its `.bib` (the one `\bibliography` names, else `references.bib`)
  are written atomically, and only when the version passes every hard check (it compiles, its
  citations resolve, and the format's rules hold). Stopping the process at any time leaves the
  best version so far in the paper.
- The `.bib` is merged, not replaced: the writer returns the entries the body cites; a changed
  entry replaces its old one in place, a new one is appended, and every other entry stays as it was.
- Run files (`log/`, `drafts/`, `iterations/`, `comparison.md`, `ledger.md`, `summary.md`) go to
  `-out`, which must be outside the paper folder (default `~/Library/Caches/panel-loop/runs/...`).
- pdflatex compiles a copy in a temporary folder. In that copy, relative `\graphicspath` and
  `\input@path` entries and `./`/`../` paths are made absolute: they are resolved from the paper
  folder, and if the paper folder is inside a `.oyl` folder (Oyl's `<paper>/.oyl/branches/<id>/`),
  also from the real paper folder above it. The results roots are added too. The paper's own file
  keeps its relative paths.

| Flag | Default | Meaning |
|---|---|---|
| `-paper DIR` | | paper mode |
| `-main FILE` | | main file, relative to DIR or absolute |
| `-format` | | `paper` (any research paper, prose) or `cs264-paper` (the CS 264 final paper in prose, results only from `-results`, required sections, solo author); `cs264-outline` also works (its own preamble); the BioE formats do not |
| `-template` | keep | `keep`, `article`, `twocolumn`, `acmart-sigplan`, `acmart-sigconf`, `ieee`, `lncs`. Not `keep`: the preamble becomes the class's, with the student's packages and macros that compile under it, the front matter moves into the body, and the first step rewrites the paper for the class |
| `-convert` | false | first rewrite the paper in `-format` (for example an outline into a paper) |
| `-pages N` | the format's | page limit excluding references, 0 for none (`cs264-paper`: 10, `paper`: none); enforced by compiling and cutting |
| `-words N` | the format's | word budget (none for the paper formats) |
| `-requirements FILE` | | the student's requirements (venue, form, focus): binding in every write, revise, repair, review, judge, skeptic and referee prompt |
| `-panel LIST` | astra,opus,fable | panelists who take part, at least two; everything that rotates uses only them |
| `-judges LIST` | panel minus writer | who compares versions, 1 to 3 panel members |
| `-events` | false | JSON lines on stdout, see below; the human log stays on stderr |

### Events (`-events`)

One JSON object per line on stdout:

```
{"type":"log","message":"..."}                      every log line, without the [hh:mm:ss] stamp
{"type":"note","message":"..."}                     milestones for the chat (markdown)
{"type":"progress","phase":"Skeptic","phases":["Prepare","Write","Review","Compare","Skeptic","Referee","Repair","Finish"],
 "step":3,"total":null,"fraction":0.42,"metrics":[["best","8.1/10"],["iterations","3"],["wins","2"],["upheld","5"],["left","1h12m"]],
 "state_dir":"/abs/out"}
{"type":"file_changed","path":"/abs/path"}
{"type":"done","success":true,"summary":"markdown"}
{"type":"failed","message":"..."}
```

`step` is the iteration running (null before the first), `total` is `-iterations` or null, `fraction` is
elapsed/duration (or finished/iterations), and `left` appears with `-duration`. Exactly one `done` or
`failed` ends the stream unless the process is killed. Exit code 0 after `done` (also when stopped by
SIGINT/SIGTERM, which ends the current call and finishes with the best version), 1 after `failed`, 2 for
a usage error without `-paper`.

## Course guides

The guide goes into every brainstorm, evaluate, write and review prompt. The general `paper`
format's guide is built in (`guide/paper_guide.md`). The course formats read a **course guide**
distilled from course material (the professor's instructions, graded examples, his feedback),
which is not in this repository. It is read at run time from `~/.config/panel-loop/guides/`
(or the folder `PANEL_LOOP_GUIDES` names):

| Format | Course guide |
|---|---|
| two-page | `course_guide.md` |
| news-views | `midterm_guide.md` |
| cs264-outline | `cs264_guide.md` |
| cs264-paper | `cs264_paper_guide.md` |

A course format without its guide stops with a message naming the file. `-guide FILE` overrides
any guide. The tests use the stubs in `testdata/guides`.

## Build and run

```sh
CGO_ENABLED=0 go build -o panel-loop .   # see Notes

./panel-loop -author "Your Name" \
  -context "path/to/Professor Feedback.md" \
  "Bead-based at-home test for cortisol in saliva"
```

The TalkToBolo document URL is printed on stdout; progress goes to stderr.

Useful flags (`./panel-loop -h` lists all):

| Flag | Default | Meaning |
|---|---|---|
| `-rounds` | 3 | max ideation rounds |
| `-min-rounds` | 2 | rounds before the panel may vote to write |
| `-ideas` | 3 | ideas per brainstormer per round |
| `-discuss` | 1 | discussion passes per decision |
| `-revisions` | 2 | max revisions of the draft |
| `-format` | news-views | what to write: news-views, two-page or cs264-outline |
| `-convert` | false | with `-from`: first rewrite that text in `-format` |
| `-no-refine` | false | long runs: each iteration is only skeptic, referee, repair and judges |
| `-words` | the format's | body word budget: 2000 for news-views, 950 for two-page |
| `-writer` | opus | astra, opus or fable |
| `-brainstormers` | astra,opus | who brainstorms (all three judge and discuss) |
| `-effort` | high | reasoning effort for every call |
| `-web` | true | live web search while writing and reviewing, to check references |
| `-idea` | | file with your own idea: the panel develops it instead of exploring unrelated ones |
| `-context` | | extra notes file, repeatable (sent with brainstorm, evaluate, write and review prompts) |
| `-dry-run` | false | canned offline responses to test the loop |
| `-bolo-course` | BioE 163 | TalkToBolo course that receives the document |
| `-bolo-url` | production | TalkToBolo MCP server |
| `-bolo-key-file` | `~/.config/proposal-loop/talktobolo.key` | your API key, unless `TALKTOBOLO_API_KEY` is set |
| `-bolo-overwrite` | false | replace the document even if you edited it in the app |
| `-drawer` | opus | panelist who draws figures; the other two validate |
| `-figure-attempts` | 4 | attempts per figure before it stays a placeholder |
| `-figures DIR` | | skip the panel: draw and validate this run's figures, then publish |
| `-no-figures` | false | leave figure placeholders undrawn |
| `-no-bolo` | false | stop at `proposal.tex` |
| `-publish DIR` | | skip the panel and publish `DIR/proposal.tex`, updating its document |
| `-seed-tex FILE` | | cs264-outline: start from this outline instead of brainstorming |
| `-seed-bib FILE` | | its BibTeX, if not found beside it |
| `-results PATH` | | cs264-outline: results file or directory, repeatable; the only source of numbers and plots |
| `-paper-pages` | 10 | cs264-outline: page limit of the planned paper, excluding references |
| `-ping` | false | one short call per panelist, then exit |

## Output

```
runs/<time>-<subject>/
  proposal.tex        the final LaTeX source, as stored in TalkToBolo
  proposal.json       its title and papers
  bolo.json           id and URL of the TalkToBolo document
  summary.md          decisions, chosen idea, top ideas, final length
  ideas.json          every idea with each judge's scores and critiques
  rounds/round-N.md   leaderboard, discussion and votes per round
  drafts/draft-N.tex  each draft, and draft-N-review.md with reviews and votes
  log/                every prompt and response, numbered
```

## Notes

- Claude runs with `--setting-sources project --strict-mcp-config --disable-slash-commands`
  in an empty temp dir, so your personal hooks and plugins (e.g. response styles) do not
  leak into the paper. Codex runs with `--ignore-user-config` (no MCP servers or notify
  hooks) in a read-only sandbox.
- Publishing never overwrites edits you made in the app unless you pass `-bolo-overwrite`.
- Build with `CGO_ENABLED=0`. With cgo on, `net/http` links through Nix's clang, whose `-no_uuid` makes
  macOS refuse the binary (`dyld: missing LC_UUID`). The same goes for `go test`.
- Codex is found on `PATH`, then as the version `~/.t3/tools/codex/active.json` names, then as the newest
  runnable `~/.t3/tools/codex/*/bin/codex` (by version number, so a missing or broken version is skipped);
  override with `-codex`.
- A full default run is roughly 50–60 model calls; expect it to take a while.
- The models are told to mark any reference they could not confirm with `[verify]`.
  Check every reference yourself before submitting.
