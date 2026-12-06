//! The Antigravity harness: Google's `agy` / `antigravity` CLI driven directly
//! in headless streaming JSON mode (`--input-format stream-json --output-format
//! stream-json`).
//!
//! Prompts travel on `stdin` as a single `{"event":"user","message":{"content":…}}`
//! NDJSON line (closing `stdin` exits the process after the turn finishes).
//! Output events follow Antigravity's headless NDJSON schema (`init`,
//! `step_update`, `result`). Unknown events and fields are ignored.

use std::{
    collections::HashMap,
    ffi::OsString,
    path::{Path, PathBuf},
    sync::Arc,
};

use oyl_model::agent::{
    AgentEvent, Harness, HarnessId, HarnessInfo, ModelChoice, Readiness, TurnHandle, TurnRequest,
};
use serde_json::Value;

use crate::{
    detect::Setup,
    process::{self, Spawn, StreamParser},
    prompt, tools,
};

/// The model id that means "whatever Antigravity is configured to use".
pub const DEFAULT_MODEL: &str = "default";

/// The reasoning efforts `agy --effort` takes, lowest first.
pub const ANTIGRAVITY_EFFORTS: [&str; 5] = ["low", "medium", "high", "xhigh", "max"];

/// Antigravity, driven directly.
pub struct AntigravityHarness {
    setup: Arc<Setup>,
}

impl AntigravityHarness {
    /// A harness that uses the `agy` / `antigravity` CLI found by `setup`.
    pub fn new(setup: Arc<Setup>) -> Self {
        Self { setup }
    }

    /// The models offered in the picker.
    pub fn models() -> Vec<ModelChoice> {
        [
            (DEFAULT_MODEL, "Default (your Antigravity setting)"),
            ("gemini-4-neon", "Gemini 4 Neon"),
            ("gemini-4-carbon", "Gemini 4 Carbon"),
            ("gemini-4-hydrogen", "Gemini 4 Hydrogen (fastest)"),
            ("gemini-pro-orchestrator-neon", "Orchestrator (Neon)"),
            ("gemini-pro-orchestrator", "Orchestrator (Carbon)"),
        ]
        .into_iter()
        .map(|(id, label)| ModelChoice {
            id: id.into(),
            label: label.into(),
        })
        .collect()
    }
}

/// Whether `model` is an Orchestrator profile, where standalone `--effort` does
/// not apply.
pub(crate) fn is_orchestrator(model: Option<&str>) -> bool {
    model.is_some_and(|m| m.to_ascii_lowercase().contains("orchestrator"))
}

/// The effort of a request when Antigravity accepts it.
pub(crate) fn effort_of(request: &TurnRequest) -> Option<&str> {
    if is_orchestrator(request.model.as_deref()) {
        return None;
    }
    request
        .effort
        .as_deref()
        .filter(|effort| ANTIGRAVITY_EFFORTS.contains(effort))
}

/// Format a prompt as a single NDJSON `user` message for
/// `--input-format stream-json`.
pub(crate) fn user_stdin(content: &str) -> Vec<u8> {
    let mut bytes = serde_json::to_vec(&serde_json::json!({
        "event": "user",
        "message": { "content": content }
    }))
    .unwrap_or_default();
    bytes.push(b'\n');
    bytes
}

/// The `agy` arguments for one turn (the prompt goes to `stdin` as NDJSON).
pub(crate) fn command_args(request: &TurnRequest) -> Vec<OsString> {
    let mut args: Vec<OsString> = [
        "--input-format",
        "stream-json",
        "--output-format",
        "stream-json",
        "--mode",
        "auto",
        "--disable-slash-commands",
    ]
    .into_iter()
    .map(OsString::from)
    .collect();
    if let Some(model) = request
        .model
        .as_deref()
        .filter(|m| !m.is_empty() && *m != DEFAULT_MODEL)
    {
        args.push("--model".into());
        args.push(model.into());
    }
    if let Some(effort) = effort_of(request) {
        args.push("--effort".into());
        args.push(effort.into());
    }
    if let Some(session) = request.session.as_deref().filter(|s| !s.is_empty()) {
        args.push("--conversation".into());
        args.push(session.into());
    }
    let mut extra_dirs: Vec<&Path> = request
        .attachments
        .iter()
        .filter(|path| !path.starts_with(&request.project_root))
        .filter_map(|path| path.parent())
        .collect();
    extra_dirs.sort();
    extra_dirs.dedup();
    for dir in extra_dirs {
        args.push("--add-dir".into());
        args.push(dir.into());
    }
    args
}

impl Harness for AntigravityHarness {
    fn info(&self) -> HarnessInfo {
        let detection = self.setup.detection();
        let (readiness, status) = match &detection.antigravity {
            Some(agy) => (Readiness::Ready, agy.describe("agy")),
            None => (
                Readiness::Unavailable,
                "Install Antigravity CLI (the agy command) to use this harness".into(),
            ),
        };
        HarnessInfo {
            id: HarnessId::antigravity(),
            name: "Antigravity".into(),
            tagline: "Google's agentic coding CLI, driven directly".into(),
            readiness,
            status,
            models: Self::models(),
            default_model: Some(DEFAULT_MODEL.into()),
            efforts: ANTIGRAVITY_EFFORTS
                .iter()
                .map(|effort| (*effort).to_owned())
                .collect(),
            // None: the CLI's own default for the model.
            default_effort: None,
            capabilities: Vec::new(),
        }
    }

    fn start(&self, request: TurnRequest) -> anyhow::Result<TurnHandle> {
        let detection = self.setup.detection();
        process::begin("oyl-antigravity-turn", move |turn| {
            let Some(agy) = detection.antigravity.clone() else {
                turn.fail("Antigravity is not installed: the agy command was not found.");
                return;
            };
            if !request.project_root.is_dir() {
                turn.fail(format!(
                    "The paper folder {} does not exist.",
                    request.project_root.display()
                ));
                return;
            }
            if let Some(effort) = request.effort.as_deref()
                && !ANTIGRAVITY_EFFORTS.contains(&effort)
            {
                turn.status(format!(
                    "Antigravity has no \"{effort}\" effort; it runs at its default."
                ));
            }
            let spawn = Spawn {
                program: agy.path,
                args: command_args(&request),
                cwd: request.project_root.clone(),
                env: detection.child_env(),
                stdin: user_stdin(&prompt::full_prompt(&request)),
            };
            let mut parser =
                AntigravityParser::new(request.project_root.clone(), request.session.clone());
            turn.run_agent(&spawn, &mut parser, "Antigravity");
        })
    }
}

/// Maps Antigravity's `--output-format stream-json` NDJSON lines to agent
/// events.
pub(crate) struct AntigravityParser {
    root: PathBuf,
    session: Option<String>,
    /// Tool steps started, keyed by step id: edits to emit when the step finishes.
    tools: HashMap<String, Vec<PathBuf>>,
    /// The `step_index` of the current streaming `agent_response`, to insert
    /// paragraph breaks between separate response steps.
    active_text_step: Option<u64>,
    text_emitted: bool,
    last_response: String,
    did_work: bool,
    auth_required: bool,
}

impl AntigravityParser {
    pub(crate) fn new(root: PathBuf, session: Option<String>) -> Self {
        Self {
            root,
            session: session.filter(|s| !s.is_empty()),
            tools: HashMap::new(),
            active_text_step: None,
            text_emitted: false,
            last_response: String::new(),
            did_work: false,
            auth_required: false,
        }
    }

    fn record_session(&mut self, value: &Value) {
        if let Some(id) = value
            .get("conversation_id")
            .and_then(Value::as_str)
            .filter(|s| !s.is_empty())
        {
            self.session = Some(id.to_owned());
        }
    }

    fn emit_text(&mut self, step_index: u64, delta: &str, out: &mut Vec<AgentEvent>) {
        if delta.is_empty() {
            return;
        }
        if self.text_emitted && self.active_text_step != Some(step_index) {
            out.push(AgentEvent::TextDelta {
                text: "\n\n".into(),
            });
        }
        self.active_text_step = Some(step_index);
        self.text_emitted = true;
        self.did_work = true;
        self.last_response.push_str(delta);
        out.push(AgentEvent::TextDelta {
            text: delta.to_owned(),
        });
    }

    fn step_update(&mut self, update: &Value, out: &mut Vec<AgentEvent>) {
        self.record_session(update);
        let step_index = update.get("step_index").and_then(Value::as_u64).unwrap_or(0);
        let step_type = update
            .get("step_type")
            .and_then(Value::as_str)
            .unwrap_or_default();
        let state = update
            .get("state")
            .and_then(Value::as_str)
            .unwrap_or_default();

        match step_type {
            "agent_response" => {
                if let Some(thinking) = update
                    .get("thinking_delta")
                    .and_then(Value::as_str)
                    .filter(|t| !t.is_empty())
                {
                    out.push(AgentEvent::ThinkingDelta {
                        text: thinking.to_owned(),
                    });
                }
                if let Some(delta) = update.get("text_delta").and_then(Value::as_str) {
                    self.emit_text(step_index, delta, out);
                }
            }
            "tool" => {
                let id = format!("step-{step_index}");
                let info = update.get("tool_info").unwrap_or(&Value::Null);
                let name = update
                    .get("tool_name")
                    .or_else(|| info.get("name"))
                    .and_then(Value::as_str)
                    .unwrap_or("tool");
                let params = info.get("parameters").unwrap_or(&Value::Null);

                if !self.tools.contains_key(&id) {
                    let view = tools::describe(name, params, &self.root);
                    self.tools.insert(id.clone(), view.edits);
                    self.did_work = true;
                    out.push(AgentEvent::ToolStarted {
                        id: id.clone(),
                        name: name.to_owned(),
                        title: view.title,
                        detail: view.detail,
                    });
                }

                if state == "DONE" {
                    let err_msg = info
                        .get("error")
                        .and_then(|err| {
                            err.get("message")
                                .and_then(Value::as_str)
                                .or_else(|| err.as_str())
                        })
                        .filter(|s| !s.is_empty());
                    let ok = err_msg.is_none();
                    let output = err_msg
                        .map(str::to_owned)
                        .or_else(|| {
                            info.get("output")
                                .map(tools::result_text)
                                .filter(|s| !s.is_empty())
                        })
                        .map(|o| tools::clip(&o, tools::OUTPUT_CHARS));
                    out.push(AgentEvent::ToolFinished {
                        id: id.clone(),
                        ok,
                        output,
                    });
                    if ok && let Some(edits) = self.tools.get(&id) {
                        out.extend(
                            edits
                                .iter()
                                .map(|path| AgentEvent::FileChanged { path: path.clone() }),
                        );
                    }
                }
            }
            _ => {}
        }
    }

    fn result(&mut self, result: &Value, out: &mut Vec<AgentEvent>) {
        self.record_session(result);
        if let Some(usage) = result.get("usage") {
            let field = |name: &str| usage.get(name).and_then(Value::as_u64);
            let input = field("input_tokens");
            let output = field("output_tokens");
            if input.is_some() || output.is_some() {
                out.push(AgentEvent::Usage {
                    cost_usd: None,
                    input_tokens: input,
                    output_tokens: output,
                });
            }
        }
        let status = result
            .get("status")
            .and_then(Value::as_str)
            .unwrap_or("SUCCESS");
        let response = result
            .get("response")
            .and_then(Value::as_str)
            .unwrap_or_default()
            .trim()
            .to_owned();
        if status == "SUCCESS" {
            let summary = if response.is_empty() {
                self.last_response.trim().to_owned()
            } else {
                if !self.text_emitted {
                    self.text_emitted = true;
                    out.push(AgentEvent::TextDelta {
                        text: response.clone(),
                    });
                }
                response
            };
            out.push(AgentEvent::Completed {
                success: true,
                summary,
                session: self.session.clone(),
            });
            return;
        }
        let message = result
            .get("error")
            .and_then(Value::as_str)
            .filter(|s| !s.trim().is_empty())
            .map(str::to_owned)
            .or_else(|| (!response.is_empty()).then_some(response))
            .unwrap_or_else(|| {
                if self.auth_required {
                    "Antigravity is not signed in: run `agy` once in a terminal to authenticate."
                        .into()
                } else {
                    format!("Antigravity stopped: {}", status.to_ascii_lowercase())
                }
            });
        if self.did_work {
            out.push(AgentEvent::Completed {
                success: false,
                summary: message,
                session: self.session.clone(),
            });
        } else {
            out.push(AgentEvent::Failed { message });
        }
    }
}

impl StreamParser for AntigravityParser {
    fn stdout_line(&mut self, line: &str, out: &mut Vec<AgentEvent>) {
        let Ok(value) = serde_json::from_str::<Value>(line) else {
            if !line.trim().is_empty() {
                log::debug!("antigravity: non-JSON output: {line}");
            }
            return;
        };
        self.record_session(&value);
        match value.get("event").and_then(Value::as_str) {
            Some("init") => {
                if let Some(init) = value.get("init") {
                    self.record_session(init);
                }
            }
            Some("step_update") => {
                if let Some(update) = value.get("step_update") {
                    self.step_update(update, out);
                }
            }
            Some("result") => {
                if let Some(result) = value.get("result") {
                    self.result(result, out);
                }
            }
            _ => {}
        }
    }

    fn stderr_line(&mut self, line: &str, out: &mut Vec<AgentEvent>) {
        if line.contains("Authentication required") || line.contains("Please sign in") {
            self.auth_required = true;
            out.push(AgentEvent::Status {
                message: "Antigravity needs sign-in (run `agy` in a terminal once).".into(),
            });
        }
    }

    fn session(&self) -> Option<String> {
        self.session.clone()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::detect::{Detection, FoundTool, FoundVia};

    fn request() -> TurnRequest {
        TurnRequest {
            project_root: PathBuf::from("/papers/owls"),
            main_file: Some(PathBuf::from("/papers/owls/main.tex")),
            prompt: "Tighten the abstract.".into(),
            ..TurnRequest::default()
        }
    }

    fn args_strings(request: &TurnRequest) -> Vec<String> {
        command_args(request)
            .into_iter()
            .map(|a| a.to_string_lossy().into_owned())
            .collect()
    }

    #[test]
    fn command_args_cover_model_effort_session_and_attachments() {
        let mut req = request();
        req.model = Some("gemini-4-neon".into());
        req.effort = Some("high".into());
        req.session = Some("conv-42".into());
        req.attachments = vec![
            PathBuf::from("/papers/owls/fig.png"),
            PathBuf::from("/tmp/data/plot.pdf"),
            PathBuf::from("/tmp/data/table.csv"),
        ];
        let args = args_strings(&req);
        assert!(args.windows(2).any(|w| w == ["--input-format", "stream-json"]));
        assert!(args.windows(2).any(|w| w == ["--output-format", "stream-json"]));
        assert!(args.windows(2).any(|w| w == ["--mode", "auto"]));
        assert!(args.contains(&"--disable-slash-commands".to_string()));
        assert!(args.windows(2).any(|w| w == ["--model", "gemini-4-neon"]));
        assert!(args.windows(2).any(|w| w == ["--effort", "high"]));
        assert!(args.windows(2).any(|w| w == ["--conversation", "conv-42"]));
        // Only external directories are added, deduplicated.
        assert_eq!(
            args.iter().filter(|a| *a == "--add-dir").count(),
            1,
            "args: {args:?}"
        );
        assert!(args.windows(2).any(|w| w == ["--add-dir", "/tmp/data"]));
    }

    #[test]
    fn default_model_and_orchestrator_effort_are_omitted() {
        let mut req = request();
        req.model = Some(DEFAULT_MODEL.into());
        let args = args_strings(&req);
        assert!(!args.contains(&"--model".to_string()));
        assert!(!args.contains(&"--effort".to_string()));

        req.model = Some("gemini-pro-orchestrator-neon".into());
        req.effort = Some("high".into());
        let args = args_strings(&req);
        assert!(
            args.windows(2)
                .any(|w| w == ["--model", "gemini-pro-orchestrator-neon"])
        );
        assert!(
            !args.contains(&"--effort".to_string()),
            "Orchestrator models do not accept standalone --effort"
        );
    }

    #[test]
    fn user_stdin_is_valid_ndjson() {
        let bytes = user_stdin("Hello \"world\"\nline 2");
        assert!(bytes.ends_with(b"\n"));
        let val: Value = serde_json::from_slice(&bytes).expect("json");
        assert_eq!(val["event"], "user");
        assert_eq!(val["message"]["content"], "Hello \"world\"\nline 2");
    }

    #[test]
    fn parser_streams_text_tools_file_changes_usage_and_completion() {
        let mut parser = AntigravityParser::new(PathBuf::from("/papers/owls"), None);
        let mut out = Vec::new();
        for line in [
            r#"{"event":"init","conversation_id":"conv-99","init":{"cwd":"/papers/owls","tools":["edit_file","run_command"]}}"#,
            r#"{"event":"step_update","step_update":{"conversation_id":"conv-99","step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"edit_file","tool_info":{"name":"edit_file","parameters":{"Path":"/papers/owls/main.tex"}}}}"#,
            r#"{"event":"step_update","step_update":{"conversation_id":"conv-99","step_index":1,"state":"DONE","step_type":"tool","tool_name":"edit_file","tool_info":{"name":"edit_file","parameters":{"Path":"/papers/owls/main.tex"},"output":"Edited main.tex"}}}"#,
            r#"{"event":"step_update","step_update":{"conversation_id":"conv-99","step_index":2,"state":"ACTIVE","step_type":"agent_response","text_delta":"Tightened "}}"#,
            r#"{"event":"step_update","step_update":{"conversation_id":"conv-99","step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"the abstract."}}"#,
            r#"{"event":"result","result":{"conversation_id":"conv-99","status":"SUCCESS","response":"Tightened the abstract.","usage":{"input_tokens":1200,"output_tokens":45}}}"#,
        ] {
            parser.stdout_line(line, &mut out);
        }
        assert_eq!(parser.session().as_deref(), Some("conv-99"));
        assert!(matches!(
            &out[0],
            AgentEvent::ToolStarted { id, name, title, .. }
                if id == "step-1" && name == "edit_file" && title == "Edit main.tex"
        ));
        assert!(matches!(
            &out[1],
            AgentEvent::ToolFinished { id, ok: true, .. } if id == "step-1"
        ));
        assert_eq!(
            out[2],
            AgentEvent::FileChanged {
                path: PathBuf::from("/papers/owls/main.tex")
            }
        );
        assert_eq!(
            out[3],
            AgentEvent::TextDelta {
                text: "Tightened ".into()
            }
        );
        assert_eq!(
            out[4],
            AgentEvent::TextDelta {
                text: "the abstract.".into()
            }
        );
        assert_eq!(
            out[5],
            AgentEvent::Usage {
                cost_usd: None,
                input_tokens: Some(1200),
                output_tokens: Some(45)
            }
        );
        assert_eq!(
            out[6],
            AgentEvent::Completed {
                success: true,
                summary: "Tightened the abstract.".into(),
                session: Some("conv-99".into()),
            }
        );
    }

    #[test]
    fn parser_reports_errors_and_failed_tools() {
        let mut parser = AntigravityParser::new(PathBuf::from("/papers/owls"), None);
        let mut out = Vec::new();
        parser.stdout_line(
            r#"{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"","error":"invalid model selection"}}"#,
            &mut out,
        );
        assert_eq!(
            out,
            vec![AgentEvent::Failed {
                message: "invalid model selection".into()
            }]
        );
    }

    #[test]
    fn info_reflects_detection() {
        let temp = tempfile::tempdir().expect("tempdir");
        let missing = AntigravityHarness::new(Setup::with_detection(
            temp.path(),
            Detection::default(),
        ));
        assert_eq!(missing.info().readiness, Readiness::Unavailable);
        assert_eq!(missing.info().id, HarnessId::antigravity());

        let ready = AntigravityHarness::new(Setup::with_detection(
            temp.path(),
            Detection {
                antigravity: Some(FoundTool {
                    path: PathBuf::from("/usr/local/bin/agy"),
                    version: Some("1.5.13".into()),
                    via: FoundVia::Path,
                }),
                ..Detection::default()
            },
        ));
        assert_eq!(ready.info().readiness, Readiness::Ready);
        assert!(ready.info().status.contains("agy 1.5.13"));
    }
}
