//! A model turn only. Tool proposals go back to Kingdom for authorization.

use harness_runtime::model::{
    Content, Message, Provider, Request, Response, Responses, TurnProposal, TurnToolDefinition,
    SCHEMA,
};
use serde::{Deserialize, Serialize};
use std::{io, io::Write, time::Duration};

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Turn {
    invocation: String,
    model: String,
    system: String,
    messages: Vec<Message>,
    tools: Vec<TurnToolDefinition>,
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
    Proposals {
        invocation: &'a str,
        id: &'a str,
        calls: &'a [TurnProposal],
    },
}

pub(super) fn run(
    input: impl io::Read,
    key: String,
    output: &mut impl Write,
) -> Result<(), &'static str> {
    let turn: Turn = serde_json::from_reader(input).map_err(|_| "invalid Rexy workflow turn")?;
    let mut provider = Responses::with_api_key(turn.model, key, &turn.system)
        .map_err(|_| "invalid Rexy model configuration")?;
    let request = Request {
        schema: SCHEMA,
        session: turn.invocation,
        selection: provider.selection(),
        messages: turn.messages,
        tools: vec![],
        turn_tools: turn.tools,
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
        return Err("could not stream Rexy workflow draft");
    }
    let response = response.map_err(|_| "Rexy workflow model request failed")?;
    let event = terminal_event(&request.session, &request.turn_tools, &response)?;
    emit(output, event).map_err(|_| "could not stream Rexy workflow result")
}

fn terminal_event<'a>(
    invocation: &'a str,
    tools: &[TurnToolDefinition],
    response: &'a Response,
) -> Result<Event<'a>, &'static str> {
    let id = response.request_id.as_str();
    if id.trim().is_empty() {
        return Err("Rexy workflow response has no ID");
    }
    match &response.content {
        Content::Reply { text } if !text.trim().is_empty() => Ok(Event::Reply {
            invocation,
            id,
            text,
        }),
        Content::TurnTools { calls } | Content::Work { calls, .. }
            if !calls.is_empty()
                && calls.iter().all(|call| {
                    call.arguments.is_object()
                        && tools
                            .iter()
                            .any(|tool| !tool.deferred && tool.name == call.name)
                }) =>
        {
            Ok(Event::Proposals {
                invocation,
                id,
                calls,
            })
        }
        _ => Err("Rexy did not return a workflow reply or valid tool proposals"),
    }
}

fn emit(output: &mut impl Write, event: Event<'_>) -> io::Result<()> {
    serde_json::to_writer(&mut *output, &event)?;
    output.write_all(b"\n")?;
    output.flush()
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn decodes_kingdom_history_with_completed_call_pairs() {
        let fixture =
            include_str!("../../../internal/providers/rexy/testdata/workflow_history.json");
        let turn: Turn = serde_json::from_str(fixture).unwrap();
        assert_eq!(turn.messages[0].kind, "request");
        assert_eq!(turn.messages[0].text, "Inspect the workspace.");
        for (intent, result, input_sequence) in [(1, 3, 1), (2, 4, 1), (5, 6, 5)] {
            let intent = &turn.messages[intent];
            let result = &turn.messages[result];
            assert_eq!(intent.kind, "tool_intent");
            assert_eq!(result.kind, "tool_result");
            assert!(intent.action_id.is_some());
            assert_eq!(intent.action_id, result.action_id);
            let saved: serde_json::Value = serde_json::from_str(&intent.text).unwrap();
            assert_eq!(saved["turn_input_sequence"], input_sequence);
            let arguments: serde_json::Value =
                serde_json::from_str(saved["arguments"].as_str().unwrap()).unwrap();
            assert!(arguments.is_object());
            assert!(turn.tools.iter().any(|tool| saved["name"] == tool.name));
        }
        assert!(turn.messages[3].truncated);
    }

    fn proposal() -> Response {
        Response::new(
            "response-1",
            "test-model",
            Content::TurnTools {
                calls: vec![TurnProposal {
                    name: "read".into(),
                    arguments: json!({"path": "README.md"}),
                }],
            },
            Default::default(),
        )
    }

    #[test]
    fn emits_offered_tool_as_proposal_only() {
        let tool = TurnToolDefinition {
            name: "read".into(),
            version: "1".into(),
            description: "Read a workspace file".into(),
            arguments: json!({"type": "object"}),
            deferred: false,
            program_deferred: false,
        };
        let response = proposal();
        let event = terminal_event("invocation-1", &[tool], &response).unwrap();
        let encoded = serde_json::to_value(event).unwrap();
        assert_eq!(encoded["kind"], "proposals");
        assert_eq!(encoded["invocation"], "invocation-1");
        assert_eq!(encoded["id"], "response-1");
        assert_eq!(encoded["calls"][0]["arguments"]["path"], "README.md");
    }

    #[test]
    fn rejects_tool_not_offered_by_host() {
        assert!(terminal_event("invocation-1", &[], &proposal()).is_err());
    }
}
