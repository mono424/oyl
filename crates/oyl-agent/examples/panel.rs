//! Runs the Panel harness on a paper folder from the terminal, the way the
//! app does (same harness, same settings), and prints its events.
//!
//! ```sh
//! cargo run -p oyl-agent --example panel -- PAPER_DIR [--improve] \
//!     [--model opus|fable|astra] [--effort high] [--prompt TEXT | --prompt-file FILE] \
//!     [setting=value ...]
//! ```
//!
//! Settings are the ids the composer's settings popover shows (`duration=2h`,
//! `judges=opus,fable`, `format=cs264-paper`, `pages=10`, `results=/abs/dir`,
//! ...). Without `--improve` it runs one iteration, as "Ask" does. The main
//! file is `main.tex`, else the only `.tex` file of the folder. Unlike the
//! app, it works on the folder itself, not on a private copy. Type `stop`
//! and Enter to stop it.

use std::{
    io::BufRead,
    path::{Path, PathBuf},
};

use oyl_agent::{AgentEvent, CAPABILITY_IMPROVE, Harness, PanelHarness, Setup, TurnRequest};
use oyl_model::Engine;

fn main() -> anyhow::Result<()> {
    let mut args = std::env::args().skip(1);
    let root = PathBuf::from(args.next().ok_or_else(|| anyhow::anyhow!("usage: panel PAPER_DIR ..."))?)
        .canonicalize()?;
    let mut request = TurnRequest {
        project_root: root.clone(),
        engine: Some(Engine::Latex),
        main_file: Some(main_file(&root)?),
        ..TurnRequest::default()
    };
    while let Some(arg) = args.next() {
        match arg.as_str() {
            "--improve" => request.capability = Some(CAPABILITY_IMPROVE.into()),
            "--model" => request.model = args.next(),
            "--effort" => request.effort = args.next(),
            "--prompt" => request.prompt = args.next().unwrap_or_default(),
            "--prompt-file" => {
                request.prompt = std::fs::read_to_string(args.next().unwrap_or_default())?
            }
            setting => {
                let (key, value) = setting
                    .split_once('=')
                    .ok_or_else(|| anyhow::anyhow!("not a setting: {setting}"))?;
                request.settings.insert(key.into(), value.into());
            }
        }
    }
    let data_dir = dirs::data_dir()
        .ok_or_else(|| anyhow::anyhow!("no data folder"))?
        .join("Oyl");
    let harness = PanelHarness::new(Setup::detect(data_dir));
    let info = harness.info();
    eprintln!("{} ({:?}): {}", info.name, info.readiness, info.status);
    let handle = harness.start(request)?;
    let stop = handle.canceller();
    // Typing "stop" stops the run the way the app's Stop does (the loop runs
    // in its own process group, so Ctrl-C would leave it running).
    std::thread::spawn(move || {
        for line in std::io::stdin().lock().lines() {
            match line {
                Ok(line) if line.trim() == "stop" => stop(),
                Ok(_) => {}
                Err(_) => return,
            }
        }
    });
    loop {
        match handle.events.recv_blocking() {
            Ok(event) => {
                print(&event);
                if event.is_terminal() {
                    return Ok(());
                }
            }
            Err(_) => return Ok(()),
        }
    }
}

fn print(event: &AgentEvent) {
    match event {
        AgentEvent::Status { message } => eprintln!("  {message}"),
        AgentEvent::TextDelta { text } => print!("{text}"),
        AgentEvent::Progress(progress) => {
            let metrics: Vec<String> = progress
                .metrics
                .iter()
                .map(|(k, v)| format!("{k} {v}"))
                .collect();
            eprintln!(
                "[{}{}{}] {}",
                progress.phase,
                progress.step.map(|s| format!(" {s}")).unwrap_or_default(),
                progress
                    .fraction
                    .map(|f| format!(" {:.0}%", f * 100.))
                    .unwrap_or_default(),
                metrics.join(", ")
            );
        }
        AgentEvent::FileChanged { path } => eprintln!("  wrote {}", path.display()),
        AgentEvent::Completed { success, summary, .. } => {
            println!("\n== {} ==\n{summary}", if *success { "done" } else { "ended" })
        }
        AgentEvent::Failed { message } => println!("\n== failed ==\n{message}"),
        other => eprintln!("  {other:?}"),
    }
}

/// `main.tex`, else the only `.tex` file with `\documentclass`.
fn main_file(root: &Path) -> anyhow::Result<PathBuf> {
    let main = root.join("main.tex");
    if main.is_file() {
        return Ok(main);
    }
    let mut found = Vec::new();
    for entry in std::fs::read_dir(root)? {
        let path = entry?.path();
        if path.extension().and_then(|e| e.to_str()) == Some("tex")
            && std::fs::read_to_string(&path).is_ok_and(|text| text.contains("\\documentclass"))
        {
            found.push(path);
        }
    }
    match found.as_slice() {
        [one] => Ok(one.clone()),
        _ => anyhow::bail!("say which .tex file is the paper: name it main.tex"),
    }
}
