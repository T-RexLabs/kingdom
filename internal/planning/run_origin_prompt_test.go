package planning

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestPromptsThatRebuildTheConversationCarryTheLinkedRun(t *testing.T) {
	input := AgentContext{
		PromptCatalog:    testPromptCatalog(t),
		Title:            "Lodging Limit Follow-Up",
		Messages:         continuationTestConversation(),
		CurrentMessageID: "msg-3",
		RunOrigin: &RunOriginContext{
			RunTitle: "Travel Expense Policy",
			OpenItem: "**Approve the lodging limit** of EUR 180 per night.",
			WriteWorkOrder: func(_ context.Context, out io.Writer) error {
				_, err := io.WriteString(out, "Write the travel expense policy.")
				return err
			},
		},
	}
	for _, tc := range []struct {
		name  string
		write func(context.Context, io.Writer, AgentContext) error
		want  bool
	}{
		{name: "reply", write: writeContinuePrompt, want: true},
		{name: "formalize", write: writeFormalizePrompt, want: true},
		{name: "title", write: writeTitlePrompt, want: true},
		// A continued provider session already holds the linked run.
		{name: "reply continuation", write: writeContinuationPrompt},
		{name: "formalize continuation", write: writeFormalizeContinuationPrompt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompt := testPromptText(input, tc.write)
			for _, part := range []string{
				"## Linked run (evidence; not conversation)",
				`"Travel Expense Policy"`,
				"### Work Order the run carried out\nWrite the travel expense policy.",
				"### Open Item\n**Approve the lodging limit** of EUR 180 per night.",
			} {
				if strings.Contains(prompt, part) != tc.want {
					t.Errorf("prompt contains %q = %t, want %t\n%s", part, !tc.want, tc.want, prompt)
				}
			}
		})
	}
}

func TestOpeningQuestionAsksHowToFollowUpAnOpenItem(t *testing.T) {
	if got := openingQuestion(false).Prompt; got != openingQuestionPrompt {
		t.Fatalf("plain session opening = %q", got)
	}
	followUp := openingQuestion(true)
	if followUp.Prompt != "How would you like to follow up on this Open Item?" || len(followUp.Options) != 3 {
		t.Fatalf("follow-up opening = %+v", followUp)
	}
}
