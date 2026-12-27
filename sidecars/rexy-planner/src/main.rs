use harness_runtime::model::{Content, Message, Provider, Request, Responses, SCHEMA};
use serde::{Deserialize, Serialize};
use std::{env, io, io::Write, process::ExitCode, time::Duration};

mod workflow;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Turn {
    invocation: String,
    model: String,
    system: String,
    prompt: String,
}

#[derive(Serialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
enum Event<'a> {
    Draft {
        text: &'a str,
    },
    Reply {
        invocation: &'a str,
        id: &'a str,
        text: &'a str,
    },
}

fn emit(output: &mut impl Write, event: Event<'_>) -> io::Result<()> {
    serde_json::to_writer(&mut *output, &event)?;
    output.write_all(b"\n")?;
    output.flush()
}

fn run(turn: Turn, key: String, output: &mut impl Write) -> Result<(), &'static str> {
    let mut provider = Responses::with_api_key(turn.model, key, &turn.system)
        .map_err(|_| "invalid Rexy model configuration")?;
    // Kingdom owns the transcript; the pilot does not register any tools or
    // give the sidecar a project path. Each request carries the canonical history.
    let request = Request {
        schema: SCHEMA,
        session: turn.invocation.clone(),
        selection: provider.selection(),
        messages: vec![Message {
            sequence: 1,
            kind: "message".into(),
            goal_id: None,
            text: turn.prompt,
            truncated: false,
            action_id: None,
            action_state: None,
        }],
        tools: vec![],
        turn_tools: vec![],
        memory: vec![],
        max_output_tokens: 16_384,
        response_cache: None,
    };
    let mut stream_error = None;
    let response =
        provider.complete_with_progress(&request, Duration::from_secs(300), &mut |text| {
            if stream_error.is_none() {
                stream_error = emit(output, Event::Draft { text }).err();
            }
        });
    if stream_error.is_some() {
        return Err("could not stream Rexy draft");
    }
    let response = response.map_err(|_| "Rexy model request failed")?;
    let Content::Reply { text } = &response.content else {
        return Err("Rexy did not return a final reply");
    };
    if text.trim().is_empty() || response.request_id.trim().is_empty() {
        return Err("Rexy returned an incomplete reply");
    }
    emit(
        output,
        Event::Reply {
            invocation: &turn.invocation,
            id: &response.request_id,
            text,
        },
    )
    .map_err(|_| "could not stream Rexy reply")
}

fn main() -> ExitCode {
    let result = dispatch();
    if let Err(message) = result {
        eprintln!("{message}");
        return ExitCode::FAILURE;
    }
    ExitCode::SUCCESS
}

fn dispatch() -> Result<(), &'static str> {
    let mut args = env::args_os().skip(1);
    let first = args.next();
    let workflow = match first.as_deref() {
        None => false,
        Some(flag) if flag == "--workflow-turn-v1" && args.next().is_none() => true,
        Some(_) => return Err("invalid Rexy sidecar mode"),
    };
    let key = env::var("HARNESS_OPENAI_API_KEY").map_err(|_| "Rexy API key is not configured")?;
    let input = io::stdin().lock();
    let mut output = io::stdout().lock();
    if workflow {
        return workflow::run(input, key, &mut output);
    }
    let turn = serde_json::from_reader(input).map_err(|_| "invalid turn input")?;
    run(turn, key, &mut output)
}
