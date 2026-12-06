//! The Panel harness: a panel of three models (Astra through `codex`, Opus
//! and Fable through `claude`) that keeps improving a LaTeX paper for as
//! long as the user lets it run. One writes, the others review, attack and
//! judge; a new version replaces the best one only when the judges prefer
//! it, so a run never ends worse than it started.
//!
//! The loop itself is the `panel-loop` program (Go, in `tools/panel-loop`).
//! A turn runs it on the paper folder (the turn's branch, as for every
//! harness) with `-paper DIR -events`: it writes the best version back into
//! the main file after every win and reports one JSON object per line on
//! stdout, which [`PanelParser`] turns into agent events.
//!
//! - The model picker picks the writer; the effort picker the reasoning
//!   effort of every call.
//! - [`Harness::settings`] offers who sits on the panel and judges, how long
//!   it runs, and the paper's requirements (format, template, page limit,
//!   word budget, results, guide). The message the user sends is passed as
//!   the binding requirements of the run.
//! - "Ask" runs one iteration; the `improve` capability runs for the time
//!   set, in the background.
//!
//! Where `panel-loop` comes from, in order: `OYL_PANEL_LOOP`, the app
//! bundle's `Resources/panel-loop`, `<data_dir>/bin/panel-loop` (built from
//! the source by [`Harness::prepare`] when the source is there and `go` is
//! installed, again whenever the source changed), then `PATH`.

use std::{
    collections::BTreeMap,
    ffi::OsString,
    path::{Path, PathBuf},
    sync::{Arc, mpsc},
    time::{Duration, SystemTime, UNIX_EPOCH},
};

use oyl_model::agent::{
    AgentEvent, Capability, Harness, HarnessId, HarnessInfo, HarnessSetting, ModelChoice,
    Progress, Readiness, SettingKind, SettingOption, TurnHandle, TurnRequest,
};
use parking_lot::Mutex;
use serde_json::Value;

use crate::{
    detect::{Detection, Setup, display_home, is_executable},
    process::{self, Spawn, StreamParser, Turn},
};

/// The harness id.
pub const PANEL: &str = "panel";
/// The capability that runs the loop for the time set, in the background.
pub const CAPABILITY_IMPROVE: &str = "improve";
/// Reasoning efforts every panelist understands.
pub const PANEL_EFFORTS: [&str; 5] = ["low", "medium", "high", "xhigh", "max"];
/// The effort when the user picked none.
pub const PANEL_DEFAULT_EFFORT: &str = "high";
/// The program's name.
const BINARY: &str = "panel-loop";
/// Overrides where the program is found.
const BINARY_ENV: &str = "OYL_PANEL_LOOP";
/// How long building the program may take.
const BUILD_TIMEOUT: Duration = Duration::from_secs(300);
/// The phases a run goes through, as the program reports them.
pub const PANEL_PHASES: [&str; 8] = [
    "Prepare", "Write", "Review", "Compare", "Skeptic", "Referee", "Repair", "Finish",
];

/// The panelists, as the program names them.
const PANELISTS: [(&str, &str); 4] = [
    ("astra", "Astra (GPT)"),
    ("opus", "Opus"),
    ("fable", "Fable"),
    ("neon", "Neon (Antigravity)"),
];

/// See the module documentation.
pub struct PanelHarness {
    setup: Arc<Setup>,
    /// The program's Go source, when Oyl runs from its repository.
    source: Option<PathBuf>,
    /// One build at a time, across turns.
    build_lock: Arc<Mutex<()>>,
}

impl PanelHarness {
    /// The harness over `setup`, building from the repository's source when
    /// it is there (a development build).
    pub fn new(setup: Arc<Setup>) -> Self {
        Self::with_source(setup, dev_source())
    }

    /// The harness with an explicit source folder (`None`: never build).
    pub fn with_source(setup: Arc<Setup>, source: Option<PathBuf>) -> Self {
        Self {
            setup,
            source,
            build_lock: Arc::default(),
        }
    }

    /// Where a build from the source goes.
    fn built_binary(&self) -> PathBuf {
        self.setup.data_dir().join("bin").join(BINARY)
    }

    /// The program to run, if one is there and up to date.
    fn binary(&self, detection: &Detection) -> Option<PathBuf> {
        if let Some(path) = std::env::var_os(BINARY_ENV).map(PathBuf::from)
            && is_executable(&path)
        {
            return Some(path);
        }
        if let Some(path) = bundled_binary() {
            return Some(path);
        }
        let built = self.built_binary();
        if is_executable(&built) && !self.needs_build(&built) {
            return Some(built);
        }
        if self.source.is_some() && self.go(detection).is_some() {
            // A stale build is rebuilt before it runs.
            return None;
        }
        if is_executable(&built) {
            return Some(built);
        }
        detection
            .search_path
            .iter()
            .map(|dir| dir.join(BINARY))
            .find(|path| is_executable(path))
    }

    /// `go`, to build the program from its source.
    fn go(&self, detection: &Detection) -> Option<PathBuf> {
        detection
            .search_path
            .iter()
            .map(|dir| dir.join("go"))
            .find(|path| is_executable(path))
    }

    /// Whether the source changed since `built` was built.
    fn needs_build(&self, built: &Path) -> bool {
        let Some(source) = &self.source else {
            return false;
        };
        let Ok(built_at) = std::fs::metadata(built).and_then(|meta| meta.modified()) else {
            return true;
        };
        newest_source(source).is_some_and(|changed| changed > built_at)
    }

    /// Builds the program from its source into `<data_dir>/bin`, when it is
    /// missing or older than the source.
    fn ensure_built(&self, turn: &mut Turn, detection: &Detection) -> Result<PathBuf, String> {
        let _guard = self.build_lock.lock();
        if let Some(binary) = self.binary(detection) {
            return Ok(binary);
        }
        let (Some(source), Some(go)) = (self.source.clone(), self.go(detection)) else {
            return Err(missing_message());
        };
        let built = self.built_binary();
        if let Some(dir) = built.parent() {
            std::fs::create_dir_all(dir)
                .map_err(|err| format!("could not create {}: {err}", dir.display()))?;
        }
        turn.status("Building the panel loop (once, a few seconds)…");
        let mut env = detection.child_env();
        env.push(("CGO_ENABLED".into(), "0".into()));
        if !env.iter().any(|(key, _)| key == "HOME")
            && let Some(home) = dirs::home_dir()
        {
            env.push(("HOME".into(), home.into()));
        }
        let spawn = Spawn {
            program: go,
            args: vec!["build".into(), "-o".into(), built.clone().into(), ".".into()],
            cwd: source,
            env,
            stdin: Vec::new(),
        };
        turn.run_helper(&spawn, BUILD_TIMEOUT, &mut |_| None)
            .map_err(|err| format!("Building the panel loop failed: {err}"))?;
        Ok(built)
    }
}

/// The program inside the app bundle, next to the executable.
fn bundled_binary() -> Option<PathBuf> {
    let exe = std::env::current_exe().ok()?;
    let path = exe.parent()?.parent()?.join("Resources").join(BINARY);
    is_executable(&path).then_some(path)
}

/// `tools/panel-loop` of the repository Oyl was built from, if it is still
/// there.
fn dev_source() -> Option<PathBuf> {
    let dir = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../tools/panel-loop")
        .canonicalize()
        .ok()?;
    dir.join("go.mod").is_file().then_some(dir)
}

/// When a Go source file or an embedded guide last changed.
fn newest_source(source: &Path) -> Option<SystemTime> {
    let mut newest: Option<SystemTime> = None;
    for dir in [source.to_path_buf(), source.join("guide")] {
        let Ok(entries) = std::fs::read_dir(&dir) else {
            continue;
        };
        for entry in entries.flatten() {
            let path = entry.path();
            let relevant = matches!(
                path.extension().and_then(|ext| ext.to_str()),
                Some("go" | "md" | "mod")
            ) && path.file_name().is_some_and(|name| name != "README.md");
            if !relevant {
                continue;
            }
            if let Ok(modified) = entry.metadata().and_then(|meta| meta.modified()) {
                newest = Some(newest.map_or(modified, |known| known.max(modified)));
            }
        }
    }
    newest
}

fn missing_message() -> String {
    "The panel loop (panel-loop) is not installed: build it with scripts/bundle.sh, or put it on PATH."
        .into()
}

/// Whether Astra can sit on the panel: `codex` is installed (the loop also
/// finds the version T3 Code keeps).
fn astra_available(detection: &Detection) -> bool {
    detection.codex.is_some()
        || dirs::home_dir().is_some_and(|home| home.join(".t3/tools/codex/active.json").is_file())
}

/// Whether Neon can sit on the panel: Antigravity CLI (`agy` / `antigravity`)
/// is installed.
fn neon_available(detection: &Detection) -> bool {
    detection.antigravity.is_some()
}

/// How many panelists can participate with `detection`.
fn available_panelist_count(detection: &Detection) -> usize {
    let mut n = 0;
    if detection.claude.is_some() {
        n += 2; // Opus + Fable
    }
    if astra_available(detection) {
        n += 1;
    }
    if neon_available(detection) {
        n += 1;
    }
    n
}

fn option(value: &str, label: &str) -> SettingOption {
    SettingOption::new(value, label)
}

fn panelist_options() -> Vec<SettingOption> {
    PANELISTS
        .iter()
        .map(|(value, label)| option(value, label))
        .collect()
}

/// The settings, with the panel's default depending on what is installed.
pub(crate) fn panel_settings(astra: bool) -> Vec<HarnessSetting> {
    let setting = |id: &str, group: &str, label: &str, help: &str, kind: SettingKind, default: &str| {
        HarnessSetting {
            id: id.into(),
            group: group.into(),
            label: label.into(),
            help: help.into(),
            kind,
            default: default.into(),
        }
    };
    let choice = |options: &[(&str, &str)]| SettingKind::Choice {
        options: options.iter().map(|(v, l)| option(v, l)).collect(),
    };
    vec![
        setting(
            "panel",
            "Panel",
            "Panel",
            "Who takes part: the writer (the model picker) and at least one other",
            SettingKind::Multi {
                options: panelist_options(),
            },
            if astra { "astra,opus,fable" } else { "opus,fable" },
        ),
        setting(
            "judges",
            "Panel",
            "Judges",
            "Who compares each new version with the best one. None picked: the panel without the writer",
            SettingKind::Multi {
                options: panelist_options(),
            },
            "",
        ),
        setting(
            "duration",
            "Run",
            "Run for",
            "How long the improve loop keeps going (Ask runs one iteration)",
            choice(&[
                ("30m", "30 min"),
                ("1h", "1 h"),
                ("2h", "2 h"),
                ("4h", "4 h"),
                ("6h", "6 h"),
                ("8h", "8 h"),
                ("12h", "12 h"),
            ]),
            "2h",
        ),
        setting(
            "iterations",
            "Run",
            "At most",
            "Stop after this many iterations, even with time left",
            choice(&[
                ("0", "No cap"),
                ("1", "1"),
                ("3", "3"),
                ("5", "5"),
                ("10", "10"),
                ("20", "20"),
            ]),
            "0",
        ),
        setting(
            "refine",
            "Run",
            "Panel review",
            "Each iteration starts with a review and revision by the panel; off leaves more time for skeptics",
            SettingKind::Toggle,
            "true",
        ),
        setting(
            "ceiling",
            "Run",
            "Usage cap",
            "Pause until a provider's usage window resets when it reaches this share; calls never spill into paid credits",
            choice(&[("80", "80%"), ("90", "90%"), ("95", "95%"), ("100", "100%")]),
            "90",
        ),
        setting(
            "web",
            "Run",
            "Web search",
            "Check references and related work on the web while writing and reviewing",
            SettingKind::Toggle,
            "true",
        ),
        setting(
            "resume",
            "Run",
            "Carry over ledger",
            "Continue lens rotation and remember earlier skeptic objections from the previous run on this paper",
            SettingKind::Toggle,
            "true",
        ),
        setting(
            "format",
            "Paper",
            "Kind",
            "What the paper is: the rubric, the reviewers and the checks follow from it",
            choice(&[
                ("paper", "Research paper"),
                ("cs264-paper", "CS 264 paper"),
                ("cs264-outline", "CS 264 outline"),
            ]),
            "paper",
        ),
        setting(
            "template",
            "Paper",
            "Template",
            "The document class; anything but Keep converts the paper to it first",
            choice(&[
                ("keep", "Keep"),
                ("iclr", "ICLR 2027"),
                ("article", "Article"),
                ("twocolumn", "Two-column"),
                ("acmart-sigplan", "ACM SIGPLAN"),
                ("acmart-sigconf", "ACM sigconf"),
                ("ieee", "IEEE"),
                ("lncs", "Springer LNCS"),
            ]),
            "keep",
        ),
        setting(
            "pages",
            "Paper",
            "Pages",
            "Page limit without the references; the writer cuts until it fits",
            choice(&[
                ("", "Default"),
                ("0", "No limit"),
                ("2", "2"),
                ("4", "4"),
                ("5", "5"),
                ("6", "6"),
                ("8", "8"),
                ("9", "9"),
                ("10", "10"),
                ("12", "12"),
                ("15", "15"),
                ("20", "20"),
            ]),
            "",
        ),
        setting(
            "words",
            "Paper",
            "Words",
            "Word budget of the body",
            choice(&[
                ("", "Default"),
                ("1000", "1,000"),
                ("2000", "2,000"),
                ("3000", "3,000"),
                ("5000", "5,000"),
                ("8000", "8,000"),
            ]),
            "",
        ),
        setting(
            "convert",
            "Paper",
            "Rewrite first",
            "Start by rewriting the paper in this kind and template, e.g. an outline into a paper",
            SettingKind::Toggle,
            "false",
        ),
        setting(
            "results",
            "Paper",
            "Results",
            "Folder of results: the only source of numbers, plots and tables",
            SettingKind::Path { folder: true },
            "",
        ),
        setting(
            "guide",
            "Paper",
            "Guide",
            "A course or venue guide (Markdown) instead of the built-in one",
            SettingKind::Path { folder: false },
            "",
        ),
        setting(
            "notes",
            "Paper",
            "Notes",
            "Extra notes for every prompt, e.g. the professor's feedback",
            SettingKind::Path { folder: false },
            "",
        ),
    ]
}

/// The value of setting `id`: the user's, else the default.
fn value<'a>(
    settings: &'a [HarnessSetting],
    values: &'a BTreeMap<String, String>,
    id: &str,
) -> &'a str {
    settings
        .iter()
        .find(|setting| setting.id == id)
        .map_or("", |setting| setting.value_in(values).trim())
}

/// A comma list of panelists, in panel order, without unknown names.
fn panelists(list: &str) -> Vec<&'static str> {
    let chosen: Vec<&str> = list.split(',').map(str::trim).collect();
    PANELISTS
        .iter()
        .map(|(name, _)| *name)
        .filter(|name| chosen.contains(name))
        .collect()
}

/// A run as the program will see it, worked out from the request.
#[derive(Debug, PartialEq)]
pub(crate) struct Plan {
    pub args: Vec<OsString>,
    /// Lines worth telling the user before the run (adjusted settings).
    pub notes: Vec<String>,
}

/// The program's arguments for `request`. `out` is the run folder,
/// `requirements` the file holding the user's message (if any), and
/// `resume_from` an earlier run folder for the same paper to inherit ledger and
/// lens rotation from.
pub(crate) fn plan(
    request: &TurnRequest,
    settings: &[HarnessSetting],
    out: &Path,
    requirements: Option<&Path>,
    resume_from: Option<&Path>,
    detection: &Detection,
) -> Result<Plan, String> {
    let values = &request.settings;
    let main = request
        .main_file
        .clone()
        .ok_or("The paper has no main file.")?;
    if main.extension().and_then(|ext| ext.to_str()) != Some("tex") {
        return Err(format!(
            "The panel works on LaTeX papers; {} is not a .tex file.",
            main.file_name().unwrap_or_default().to_string_lossy()
        ));
    }
    let mut notes = Vec::new();
    let writer = request
        .model
        .as_deref()
        .filter(|model| PANELISTS.iter().any(|(name, _)| name == model))
        .unwrap_or("opus");
    let mut panel = panelists(value(settings, values, "panel"));
    if !panel.contains(&writer) {
        notes.push(format!("{writer} writes, so it joins the panel."));
        panel.push(PANELISTS.iter().find(|(name, _)| *name == writer).unwrap().0);
        panel = panelists(&panel.join(","));
    }
    if detection.claude.is_none() && (panel.contains(&"opus") || panel.contains(&"fable")) {
        if writer == "opus" || writer == "fable" {
            return Err(format!("{writer} writes, but Claude Code is not installed."));
        }
        notes.push("Opus and Fable sit out: Claude Code is not installed.".into());
        panel.retain(|name| *name != "opus" && *name != "fable");
    }
    if !astra_available(detection) && panel.contains(&"astra") {
        if writer == "astra" {
            return Err("Astra writes, but codex is not installed.".into());
        }
        notes.push("Astra sits out: codex is not installed.".into());
        panel.retain(|name| *name != "astra");
    }
    if !neon_available(detection) && panel.contains(&"neon") {
        if writer == "neon" {
            return Err("Neon writes, but Antigravity CLI (agy) is not installed.".into());
        }
        notes.push("Neon sits out: Antigravity CLI (agy) is not installed.".into());
        panel.retain(|name| *name != "neon");
    }
    if panel.len() < 2 {
        return Err("The panel needs at least two members: pick another in Settings.".into());
    }
    let mut judges = panelists(value(settings, values, "judges"));
    let before = judges.len();
    judges.retain(|judge| panel.contains(judge));
    if judges.len() < before {
        notes.push("Judges who are not on the panel were left out.".into());
    }

    let mut args: Vec<OsString> = Vec::new();
    let mut push = |flag: &str, value: &str| {
        args.push(flag.into());
        args.push(value.into());
    };
    push("-paper", &request.project_root.to_string_lossy());
    push("-main", &main.to_string_lossy());
    push("-out", &out.to_string_lossy());
    push("-writer", writer);
    push("-panel", &panel.join(","));
    if !judges.is_empty() {
        push("-judges", &judges.join(","));
    }
    let effort = request
        .effort
        .as_deref()
        .filter(|effort| PANEL_EFFORTS.contains(effort))
        .unwrap_or(PANEL_DEFAULT_EFFORT);
    push("-effort", effort);
    push("-format", value(settings, values, "format"));
    let template = value(settings, values, "template");
    if !template.is_empty() && template != "keep" {
        push("-template", template);
    }
    for (flag, id) in [("-pages", "pages"), ("-words", "words")] {
        let number = value(settings, values, id);
        if number.parse::<u32>().is_ok() {
            push(flag, number);
        }
    }
    let iterations = value(settings, values, "iterations")
        .parse::<u32>()
        .unwrap_or(0);
    if request.capability.as_deref() == Some(CAPABILITY_IMPROVE) {
        push("-duration", value(settings, values, "duration"));
        if iterations > 0 {
            push("-iterations", &iterations.to_string());
        }
    } else {
        push("-iterations", "1");
    }
    let ceiling = value(settings, values, "ceiling");
    if ceiling.parse::<u32>().is_ok_and(|c| (1..=100).contains(&c)) {
        push("-usage-ceiling", ceiling);
    }
    for (id, flag) in [("results", "-results"), ("guide", "-guide"), ("notes", "-context")] {
        let path = value(settings, values, id);
        if path.is_empty() {
            continue;
        }
        if !Path::new(path).exists() {
            return Err(format!("The {id} setting names {path}, which does not exist."));
        }
        push(flag, path);
    }
    if let Some(requirements) = requirements {
        push("-requirements", &requirements.to_string_lossy());
    }
    if let Some(claude) = &detection.claude {
        push("-claude", &claude.path.to_string_lossy());
    }
    if let Some(codex) = &detection.codex {
        push("-codex", &codex.path.to_string_lossy());
    }
    if let Some(agy) = &detection.antigravity {
        push("-antigravity", &agy.path.to_string_lossy());
    }
    let toggle = |id: &str| value(settings, values, id) == "true";
    if toggle("resume")
        && let Some(prev) = resume_from
    {
        push("-resume", &prev.to_string_lossy());
    }
    if !toggle("refine") {
        args.push("-no-refine".into());
    }
    args.push(format!("-web={}", toggle("web")).into());
    if toggle("convert") {
        args.push("-convert".into());
        notes.push("Rewrite first is on: the writer rewrites the paper before iterating (turn it off in Settings to keep the current draft).".into());
    } else if !template.is_empty() && template != "keep" {
        notes.push(format!("Template is set to {template}: the writer converts the paper to it first (set Template to Keep for subsequent runs)."));
    }
    args.push("-events".into());
    Ok(Plan { args, notes })
}

/// Slug of a paper folder name, matching [`run_name`].
fn paper_slug(root: &Path) -> String {
    let raw: String = root
        .file_name()
        .map(|name| name.to_string_lossy().into_owned())
        .unwrap_or_else(|| "paper".into())
        .chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() {
                c.to_ascii_lowercase()
            } else {
                '-'
            }
        })
        .collect();
    raw.trim_matches('-').to_owned()
}

/// The most recent previous run folder under `runs` for the same paper, if it
/// has a ledger or iteration records.
fn latest_run(runs: &Path, project_root: &Path) -> Option<PathBuf> {
    let prefix = format!("{}-", paper_slug(project_root));
    let Ok(entries) = std::fs::read_dir(runs) else {
        return None;
    };
    let mut matches: Vec<PathBuf> = entries
        .filter_map(Result::ok)
        .map(|e| e.path())
        .filter(|path| {
            path.is_dir()
                && path
                    .file_name()
                    .and_then(|n| n.to_str())
                    .is_some_and(|name| name.starts_with(&prefix))
                && (path.join("ledger.md").is_file() || path.join("iterations").is_dir())
        })
        .collect();
    // Folder names end in YYYYMMDD-HHMMSS, so lexicographic order is chronological.
    matches.sort();
    matches.pop()
}

/// A run folder name: the paper's folder name and the time, e.g.
/// `owls-20261203-051500`.
fn run_name(root: &Path, now: SystemTime) -> String {
    let slug: String = root
        .file_name()
        .map(|name| name.to_string_lossy().into_owned())
        .unwrap_or_else(|| "paper".into())
        .chars()
        .map(|c| if c.is_ascii_alphanumeric() { c.to_ascii_lowercase() } else { '-' })
        .collect();
    let secs = now.duration_since(UNIX_EPOCH).map_or(0, |d| d.as_secs()) as i64;
    let (days, rest) = (secs.div_euclid(86_400), secs.rem_euclid(86_400));
    let (y, m, d) = civil_from_days(days);
    format!(
        "{}-{y:04}{m:02}{d:02}-{:02}{:02}{:02}",
        slug.trim_matches('-'),
        rest / 3600,
        rest % 3600 / 60,
        rest % 60
    )
}

/// Days since 1970-01-01 to a (year, month, day) date (UTC).
fn civil_from_days(z: i64) -> (i64, u32, u32) {
    let z = z + 719_468;
    let era = z.div_euclid(146_097);
    let doe = z.rem_euclid(146_097);
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let d = (doy - (153 * mp + 2) / 5 + 1) as u32;
    let m = if mp < 10 { mp + 3 } else { mp - 9 } as u32;
    let y = yoe + era * 400 + i64::from(m <= 2);
    (y, m, d)
}

impl Harness for PanelHarness {
    fn info(&self) -> HarnessInfo {
        let detection = self.setup.detection();
        let astra = astra_available(&detection);
        let neon = neon_available(&detection);
        let has_claude = detection.claude.is_some();
        let (readiness, status) = match (available_panelist_count(&detection), self.binary(&detection)) {
            (0..=1, _) => (
                Readiness::Unavailable,
                "Install Claude Code (or both Codex and Antigravity) to run the panel"
                    .to_string(),
            ),
            (_, Some(binary)) => (
                Readiness::Ready,
                format!(
                    "panel-loop at {}{}",
                    binary.parent().map(display_home).unwrap_or_default(),
                    if astra { "" } else { "; Astra sits out without codex" }
                ),
            ),
            (_, None) if self.source.is_some() && self.go(&detection).is_some() => (
                Readiness::SetsUpOnFirstUse,
                "The first run builds the panel loop from its source".to_string(),
            ),
            (_, None) => (Readiness::Unavailable, missing_message()),
        };
        let models = PANELISTS
            .iter()
            .filter(|(name, _)| match *name {
                "astra" => astra,
                "neon" => neon,
                _ => has_claude,
            })
            .map(|(name, label)| ModelChoice {
                id: (*name).into(),
                label: format!("{label} writes"),
            })
            .collect();
        let default_model = if has_claude {
            Some("opus".into())
        } else if astra {
            Some("astra".into())
        } else {
            Some("neon".into())
        };
        HarnessInfo {
            id: HarnessId::new(PANEL),
            name: "Panel".into(),
            tagline: "Multiple models write, review, attack and judge the paper for hours; only wins are kept"
                .into(),
            readiness,
            status,
            models,
            default_model,
            efforts: PANEL_EFFORTS.iter().map(|effort| (*effort).into()).collect(),
            default_effort: Some(PANEL_DEFAULT_EFFORT.into()),
            capabilities: vec![Capability {
                id: CAPABILITY_IMPROVE.into(),
                name: "Improve loop".into(),
                description: "Revises, judges and attacks the paper for the time set in Settings, keeping a \
                              version only when the judges prefer it"
                    .into(),
                long_running: true,
                placeholder: "Requirements for the panel: venue, focus, what must not change…".into(),
            }],
        }
    }

    fn settings(&self) -> Vec<HarnessSetting> {
        panel_settings(astra_available(&self.setup.detection()))
    }

    fn prepare(&self, progress: &dyn Fn(&str)) -> anyhow::Result<()> {
        let detection = self.setup.detection();
        if self.binary(&detection).is_some() || self.source.is_none() {
            return Ok(());
        }
        let (tx, rx) = mpsc::channel::<String>();
        let outcome = std::thread::scope(|scope| {
            let detection = &detection;
            let worker = scope.spawn(move || {
                let mut turn = Turn::detached(tx);
                self.ensure_built(&mut turn, detection)
            });
            for message in rx {
                progress(&message);
            }
            worker.join()
        });
        match outcome {
            Ok(Ok(_)) => Ok(()),
            Ok(Err(message)) => anyhow::bail!("{message}"),
            Err(_) => anyhow::bail!("Building the panel loop crashed"),
        }
    }

    fn start(&self, request: TurnRequest) -> anyhow::Result<TurnHandle> {
        let detection = self.setup.detection();
        let settings = self.settings();
        let runs = self.setup.data_dir().join("panel").join("runs");
        let this = PanelHarness {
            setup: Arc::clone(&self.setup),
            source: self.source.clone(),
            build_lock: Arc::clone(&self.build_lock),
        };
        process::begin("oyl-panel-turn", move |turn| {
            if available_panelist_count(&detection) < 2 {
                turn.fail("The panel needs at least two installed agents (Claude Code, or Codex + Antigravity).");
                return;
            }
            if !request.project_root.is_dir() {
                turn.fail(format!(
                    "The paper folder {} does not exist.",
                    request.project_root.display()
                ));
                return;
            }
            let binary = match this.ensure_built(turn, &detection) {
                Ok(binary) => binary,
                Err(message) => {
                    turn.fail(message);
                    return;
                }
            };
            // Check for an earlier run before creating the new run directory.
            let prev_run = latest_run(&runs, &request.project_root);
            let out = runs.join(run_name(&request.project_root, SystemTime::now()));
            if let Err(err) = std::fs::create_dir_all(&out) {
                turn.fail(format!("Could not create {}: {err}", out.display()));
                return;
            }
            let requirements = (!request.prompt.trim().is_empty()).then(|| out.join("requirements.md"));
            if let Some(path) = &requirements
                && let Err(err) = std::fs::write(path, request.prompt.trim())
            {
                turn.fail(format!("Could not write {}: {err}", path.display()));
                return;
            }
            let plan = match plan(
                &request,
                &settings,
                &out,
                requirements.as_deref(),
                prev_run.as_deref(),
                &detection,
            ) {
                Ok(plan) => plan,
                Err(message) => {
                    turn.fail(message);
                    return;
                }
            };
            for note in &plan.notes {
                turn.emit(AgentEvent::TextDelta {
                    text: format!("{note}\n\n"),
                });
            }
            turn.emit(AgentEvent::Progress(Progress {
                phase: PANEL_PHASES[0].into(),
                phases: PANEL_PHASES.iter().map(|phase| (*phase).into()).collect(),
                state_dir: Some(out.clone()),
                ..Progress::default()
            }));
            let spawn = Spawn {
                program: binary,
                args: plan.args,
                cwd: out.clone(),
                env: detection.child_env(),
                stdin: Vec::new(),
            };
            let mut parser = PanelParser::default();
            turn.run_agent(&spawn, &mut parser, "The panel loop");
        })
    }
}

/// Turns the program's `-events` lines into agent events.
#[derive(Default)]
pub(crate) struct PanelParser;

impl StreamParser for PanelParser {
    fn stdout_line(&mut self, line: &str, out: &mut Vec<AgentEvent>) {
        let line = line.trim();
        if line.is_empty() {
            return;
        }
        let Ok(event) = serde_json::from_str::<Value>(line) else {
            out.push(AgentEvent::Status {
                message: line.into(),
            });
            return;
        };
        let text = |key: &str| event.get(key).and_then(Value::as_str).unwrap_or_default().to_string();
        match event.get("type").and_then(Value::as_str) {
            Some("log") => out.push(AgentEvent::Status {
                message: text("message"),
            }),
            Some("note") => {
                let message = text("message");
                if !message.trim().is_empty() {
                    out.push(AgentEvent::TextDelta {
                        text: format!("{}\n\n", message.trim_end()),
                    });
                }
            }
            Some("progress") => {
                if let Ok(progress) = serde_json::from_value::<Progress>(event.clone()) {
                    out.push(AgentEvent::Progress(progress));
                }
            }
            Some("file_changed") => {
                let path = text("path");
                if !path.is_empty() {
                    out.push(AgentEvent::FileChanged { path: path.into() });
                }
            }
            Some("done") => out.push(AgentEvent::Completed {
                success: event.get("success").and_then(Value::as_bool).unwrap_or(true),
                summary: text("summary"),
                session: None,
            }),
            Some("failed") => out.push(AgentEvent::Failed {
                message: text("message"),
            }),
            _ => {}
        }
    }

    fn session(&self) -> Option<String> {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::detect::{FoundTool, FoundVia};

    fn tool(path: &str) -> Option<FoundTool> {
        Some(FoundTool {
            path: path.into(),
            version: None,
            via: FoundVia::Path,
        })
    }

    fn detection() -> Detection {
        Detection {
            claude: tool("/bin/claude"),
            codex: tool("/bin/codex"),
            ..Detection::default()
        }
    }

    fn request(capability: Option<&str>, values: &[(&str, &str)]) -> TurnRequest {
        TurnRequest {
            project_root: "/papers/owls".into(),
            main_file: Some("/papers/owls/main.tex".into()),
            model: Some("fable".into()),
            effort: Some("xhigh".into()),
            capability: capability.map(str::to_owned),
            settings: values
                .iter()
                .map(|(k, v)| ((*k).to_string(), (*v).to_string()))
                .collect(),
            ..TurnRequest::default()
        }
    }

    fn args(plan: &Plan) -> Vec<String> {
        plan.args
            .iter()
            .map(|arg| arg.to_string_lossy().into_owned())
            .collect()
    }

    fn flag<'a>(args: &'a [String], name: &str) -> Option<&'a str> {
        args.iter()
            .position(|arg| arg == name)
            .and_then(|at| args.get(at + 1))
            .map(String::as_str)
    }

    #[test]
    fn improve_runs_for_the_time_set_with_the_requirements() {
        let settings = panel_settings(true);
        let request = request(
            Some(CAPABILITY_IMPROVE),
            &[
                ("judges", "opus,astra"),
                ("duration", "6h"),
                ("iterations", "5"),
                ("format", "cs264-paper"),
                ("template", "acmart-sigplan"),
                ("pages", "10"),
                ("refine", "false"),
                ("ceiling", "95"),
            ],
        );
        let plan = plan(
            &request,
            &settings,
            Path::new("/data/run"),
            Some(Path::new("/data/run/requirements.md")),
            Some(Path::new("/data/prev-run")),
            &detection(),
        )
        .expect("plan");
        let args = args(&plan);
        assert_eq!(flag(&args, "-paper"), Some("/papers/owls"));
        assert_eq!(flag(&args, "-main"), Some("/papers/owls/main.tex"));
        assert_eq!(flag(&args, "-writer"), Some("fable"));
        assert_eq!(flag(&args, "-panel"), Some("astra,opus,fable"));
        assert_eq!(flag(&args, "-judges"), Some("astra,opus"));
        assert_eq!(flag(&args, "-effort"), Some("xhigh"));
        assert_eq!(flag(&args, "-duration"), Some("6h"));
        assert_eq!(flag(&args, "-iterations"), Some("5"));
        assert_eq!(flag(&args, "-format"), Some("cs264-paper"));
        assert_eq!(flag(&args, "-template"), Some("acmart-sigplan"));
        assert_eq!(flag(&args, "-pages"), Some("10"));
        assert_eq!(flag(&args, "-usage-ceiling"), Some("95"));
        assert_eq!(flag(&args, "-words"), None, "default: the format's");
        assert_eq!(flag(&args, "-requirements"), Some("/data/run/requirements.md"));
        assert_eq!(flag(&args, "-resume"), Some("/data/prev-run"));
        assert_eq!(flag(&args, "-claude"), Some("/bin/claude"));
        assert!(args.contains(&"-no-refine".to_string()));
        assert!(args.contains(&"-web=true".to_string()));
        assert!(args.contains(&"-events".to_string()));
        assert!(!args.contains(&"-convert".to_string()));
        assert_eq!(plan.notes.len(), 1);
        assert!(plan.notes[0].contains("acmart-sigplan"));
    }

    #[test]
    fn ask_runs_one_iteration_and_defaults_apply() {
        let settings = panel_settings(true);
        let request = TurnRequest {
            model: None,
            effort: None,
            ..request(None, &[])
        };
        let plan = plan(&request, &settings, Path::new("/o"), None, None, &detection()).expect("plan");
        let args = args(&plan);
        assert_eq!(flag(&args, "-iterations"), Some("1"));
        assert_eq!(flag(&args, "-duration"), None);
        assert_eq!(flag(&args, "-writer"), Some("opus"));
        assert_eq!(flag(&args, "-effort"), Some("high"));
        assert_eq!(flag(&args, "-judges"), None, "the program's default");
        assert_eq!(flag(&args, "-format"), Some("paper"));
        assert_eq!(flag(&args, "-template"), None, "keep is the program's default");
        assert_eq!(flag(&args, "-requirements"), None);
        assert!(!args.contains(&"-no-refine".to_string()));
    }

    #[test]
    fn the_writer_joins_the_panel_and_strangers_do_not_judge() {
        let settings = panel_settings(true);
        let joined = request(None, &[("panel", "astra,opus"), ("judges", "fable,opus")]);
        let plan = plan(&joined, &settings, Path::new("/o"), None, None, &detection()).expect("plan");
        let args = args(&plan);
        assert_eq!(flag(&args, "-panel"), Some("astra,opus,fable"));
        assert_eq!(flag(&args, "-judges"), Some("opus,fable"));
        assert_eq!(plan.notes.len(), 1);

        let lonely = request(None, &[("panel", "fable")]);
        assert!(plan_err(&lonely).contains("at least two"));
    }

    fn plan_err(request: &TurnRequest) -> String {
        plan(request, &panel_settings(true), Path::new("/o"), None, None, &detection())
            .expect_err("refused")
    }

    #[test]
    fn neon_joins_when_antigravity_is_detected() {
        let settings = panel_settings(true);
        let mut det = detection();
        det.antigravity = tool("/usr/local/bin/agy");
        let req = request(
            Some(CAPABILITY_IMPROVE),
            &[("panel", "astra,opus,neon"), ("resume", "false")],
        );
        let plan = plan(
            &req,
            &settings,
            Path::new("/o"),
            None,
            Some(Path::new("/prev")),
            &det,
        )
        .expect("plan");
        let args = args(&plan);
        assert_eq!(flag(&args, "-panel"), Some("astra,opus,fable,neon"));
        assert_eq!(flag(&args, "-antigravity"), Some("/usr/local/bin/agy"));
        assert_eq!(flag(&args, "-resume"), None, "resume=false disables -resume");
    }

    #[test]
    fn typst_and_missing_paths_are_refused() {
        let typst = TurnRequest {
            main_file: Some("/papers/owls/main.typ".into()),
            ..request(None, &[])
        };
        assert!(plan_err(&typst).contains("LaTeX"));
        let missing = request(None, &[("results", "/nowhere/at/all")]);
        assert!(plan_err(&missing).contains("does not exist"));
    }

    #[test]
    fn astra_sits_out_without_codex() {
        let no_codex = Detection {
            codex: None,
            ..detection()
        };
        if astra_available(&no_codex) {
            return; // this machine has T3 Code's codex
        }
        let request = TurnRequest {
            model: Some("opus".into()),
            ..request(None, &[("panel", "astra,opus,fable")])
        };
        let plan = plan(&request, &panel_settings(false), Path::new("/o"), None, None, &no_codex)
            .expect("plan");
        assert_eq!(flag(&args(&plan), "-panel"), Some("opus,fable"));
    }

    #[test]
    fn events_become_agent_events() {
        let mut parser = PanelParser;
        let mut out = Vec::new();
        for line in [
            r#"{"type":"log","message":"iteration 1: skeptic Fable"}"#,
            r#"{"type":"note","message":"Iteration 1: new best, judges 8.1 vs 7.6"}"#,
            r#"{"type":"progress","phase":"Skeptic","phases":["Prepare","Skeptic"],"step":1,"total":null,"fraction":0.25,"metrics":[["best","8.1/10"]],"state_dir":"/o"}"#,
            r#"{"type":"file_changed","path":"/papers/owls/main.tex"}"#,
            "not json",
            r#"{"type":"done","success":true,"summary":"Two wins."}"#,
        ] {
            parser.stdout_line(line, &mut out);
        }
        assert_eq!(
            out,
            vec![
                AgentEvent::Status {
                    message: "iteration 1: skeptic Fable".into()
                },
                AgentEvent::TextDelta {
                    text: "Iteration 1: new best, judges 8.1 vs 7.6\n\n".into()
                },
                AgentEvent::Progress(Progress {
                    phase: "Skeptic".into(),
                    phases: vec!["Prepare".into(), "Skeptic".into()],
                    step: Some(1),
                    total: None,
                    fraction: Some(0.25),
                    metrics: vec![("best".into(), "8.1/10".into())],
                    state_dir: Some("/o".into()),
                }),
                AgentEvent::FileChanged {
                    path: "/papers/owls/main.tex".into()
                },
                AgentEvent::Status {
                    message: "not json".into()
                },
                AgentEvent::Completed {
                    success: true,
                    summary: "Two wins.".into(),
                    session: None
                },
            ]
        );
        let mut failed = Vec::new();
        parser.stdout_line(r#"{"type":"failed","message":"no claude"}"#, &mut failed);
        assert_eq!(
            failed,
            vec![AgentEvent::Failed {
                message: "no claude".into()
            }]
        );
    }

    #[test]
    fn run_names_carry_the_paper_and_the_time() {
        let at = UNIX_EPOCH + Duration::from_secs(1_764_738_900); // 2025-12-03 05:15:00 UTC
        assert_eq!(run_name(Path::new("/p/My Paper"), at), "my-paper-20251203-051500");
    }

    #[test]
    fn every_setting_default_is_one_of_its_options() {
        for setting in panel_settings(true) {
            match &setting.kind {
                SettingKind::Choice { options } => assert!(
                    options.iter().any(|option| option.value == setting.default),
                    "{}",
                    setting.id
                ),
                SettingKind::Multi { .. } => {
                    assert_eq!(setting.picked(&setting.default).join(","), setting.default)
                }
                SettingKind::Toggle => assert!(["true", "false"].contains(&setting.default.as_str())),
                SettingKind::Path { .. } => assert!(setting.default.is_empty()),
            }
        }
    }
}
