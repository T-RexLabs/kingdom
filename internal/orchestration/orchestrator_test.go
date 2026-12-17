package orchestration

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/prompts"
	"kingdom/internal/state"
	"kingdom/internal/testutil"
	"kingdom/internal/workspace"
)

func TestBuildNodePromptUsesPlainLanguageSections(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}

	prompt := loop.buildNodePrompt(context.Background(), "run_1", "architecture_consultation", "nr_1", "architecture-advisor", "advisor_consultation", "Build a homepage", "Approved plan goes here", "Please draft an actionable execution approach.", "")

	if !strings.Contains(prompt, "You are the Architecture Advisor") {
		t.Fatalf("expected architecture advisor system prompt preamble, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "write or edit concrete files in the current workspace") {
		t.Fatalf("expected universal write mandate removed from prompt, got:\n%s", prompt)
	}
	for _, expected := range []string{"Protected Role Instruction:", "Communication Style:", "Agent Guidance:", "Kingdom Contract:", "Run Context:", "Final Checks:", "Current Assignment:", "Current Work Order:"} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("expected prompt to include %q, got:\n%s", expected, prompt)
		}
	}
	if strings.LastIndex(prompt, "Final Checks:") < strings.Index(prompt, "Run Context:") {
		t.Fatalf("expected protected Final Checks to follow the complete streamed Run Context, got:\n%s", prompt)
	}
	if !strings.HasSuffix(strings.TrimSpace(prompt), "- Return the complete final response directly in your final assistant message.") {
		t.Fatalf("expected protected Final Checks to be the final prompt content, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "kingdom_complete_attempt") {
		t.Fatalf("expected prompt to omit completion tool guidance, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "- Assignment: Advisor Consultation") {
		t.Fatalf("expected plain-language assignment in prompt, got:\n%s", prompt)
	}
	// Which role handed work over depends on the workflow, and the runtime
	// owns some handovers, so the Run Context does not name one.
	if strings.Contains(prompt, "Upstream Role") {
		t.Fatalf("expected no upstream role in prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "Upstream Guidance:") {
		t.Fatalf("expected upstream guidance section in prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "Approved Plan:") {
		t.Fatalf("expected approved plan section in prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "\n\n----\n\n") {
		t.Fatalf("expected grouped section separator in prompt, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "PlanningGuardrail:") || strings.Contains(prompt, "Execution Metadata:") || strings.Contains(prompt, "DelegatorInstruction:") || strings.Contains(prompt, "ApprovedPlan:") {
		t.Fatalf("expected legacy prompt labels removed, got:\n%s", prompt)
	}
	for _, forbidden := range []string{"System Role:", "Agent Voice:", "Additional Role Guidance:", "Kingdom Rules:", "RunID:", "NodeID:", "NodeRunID:", "RoleID:", "NodeClass:", "DelegatorRoleID:"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("expected raw execution metadata %q to be omitted, got:\n%s", forbidden, prompt)
		}
	}
	if strings.Contains(prompt, "Planning Constraints:") {
		t.Fatalf("expected non-planning node prompt to omit planning guardrail section, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "PriorWithholdContext:") {
		t.Fatalf("expected non-planning node prompt to omit prior withhold context section, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "HydratedArtifactsPath:") {
		t.Fatalf("expected non-hydrated node prompt to omit hydrated artifacts metadata, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "Role Authority:") {
		t.Fatalf("expected role authority section removed from prompt, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "Delegation Intent:") {
		t.Fatalf("expected delegation intent section removed from prompt, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "Node Acceptance Intent:") {
		t.Fatalf("expected node acceptance section removed from prompt, got:\n%s", prompt)
	}
}

func TestBuildNodePromptUsesServerResponseCompletionForProviderNodes(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}
	builder := loop.buildNodePrompt(context.Background(), "run_1", "implementation", "nr_builder", "builder", "delegated_execution", "Build a homepage", "Plan", "Implement it.", "")
	if strings.Contains(builder, "kingdom_complete_attempt") || !strings.Contains(builder, "Return the complete final response directly") {
		t.Fatalf("expected builder server-response instructions, got:\n%s", builder)
	}

	review := loop.buildNodePrompt(context.Background(), "run_1", "execution_review", "nr_review", "reviewer", "execution_review", "Build a homepage", "Plan", "Review it.", "")
	if strings.Contains(review, "kingdom_complete_attempt") || !strings.Contains(review, "Return the complete final response directly") {
		t.Fatalf("expected review server-response instructions, got:\n%s", review)
	}
	if !strings.Contains(review, "first non-empty line must be `VERDICT: PASS` or `VERDICT: REWORK`") {
		t.Fatalf("expected verdict contract in reviewer prompt, got:\n%s", review)
	}
}

func TestBuildNodePromptValidationGateIncludesDelegatorInstructionWithoutHydratedMetadata(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}

	prompt := loop.buildNodePrompt(context.Background(), "run_1", "quality_validation", "nr_1", "qa-validator", "validation_gates", "Build a homepage", "Approved plan content", "Check the delivered homepage end-to-end and report verdict.", "")

	if strings.Contains(prompt, "HydratedArtifactsPath:") {
		t.Fatalf("expected hydrated artifacts metadata to be removed from validation prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "Upstream Guidance:") || !strings.Contains(prompt, "Check the delivered homepage end-to-end and report verdict.") {
		t.Fatalf("expected delegator instruction body in validation prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "Approved plan content") {
		t.Fatalf("expected approved plan body in validation prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "\n\n----\n\n") {
		t.Fatalf("expected grouped section separator in validation prompt, got:\n%s", prompt)
	}
}

func TestBuildNodePromptPlanningNodesIncludePlanningGuardrail(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}

	prompt := loop.buildNodePrompt(context.Background(), "run_1", "plan_drafting", "nr_1", "plan-author", "plan_drafting", "Build a homepage", "Approved plan content", "Refine scope and acceptance criteria.", "prior context")

	if !strings.Contains(prompt, "Planning Constraints:") {
		t.Fatalf("expected planning guardrail section in planning prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "The work order's tasks and checks are not yours to carry out. Advise on how to do them; leave out their status and what you did or didn't do about them.") {
		t.Fatalf("expected planning guardrail instruction text, got:\n%s", prompt)
	}
	for _, expected := range []string{
		"inspect the repository and make concrete decisions",
		"authoritative external sources",
		"Do not defer implementation for internal research, design review, security review, or ratification",
		"do not invent additional approval gates",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("expected planning prompt to include %q, got:\n%s", expected, prompt)
		}
	}
	if !strings.Contains(prompt, "Response-Only Constraints:") {
		t.Fatalf("expected response-first workspace guardrail section in planning prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "You can read the project's files but cannot change them or run commands.") {
		t.Fatalf("expected response-first workspace guardrail text, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "PriorWithholdContext:") {
		t.Fatalf("expected planning prompt to omit legacy withhold context section, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "\n\n----\n\n") {
		t.Fatalf("expected grouped section separator in planning prompt, got:\n%s", prompt)
	}
}

func TestBuildNodePromptAdvisorNodesIncludeResponseFirstWorkspaceGuardrail(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}

	prompt := loop.buildNodePrompt(context.Background(), "run_1", "architecture_consultation", "nr_1", "architecture-advisor", "advisor_consultation", "Build a homepage", "Approved plan content", "Advise on scope and risk.", "")

	if !strings.Contains(prompt, "Response-Only Constraints:") {
		t.Fatalf("expected advisor prompt to include response-first workspace guardrail, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "Planning Constraints:") {
		t.Fatalf("expected advisor prompt to omit planning guardrail section, got:\n%s", prompt)
	}
}

func TestAdvisorPromptIncludesFullWorkOrderOnce(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}
	workOrder := "unique-work-order-marker " + strings.Repeat("complete work order content ", 1024)
	prompt := loop.buildNodePrompt(context.Background(), "run_1", "architecture_consultation", "nr_1", "architecture-advisor", "advisor_consultation", workOrder, "", "Advise through the architecture lens.", "")
	if got := strings.Count(prompt, strings.TrimSpace(workOrder)); got != 1 {
		t.Fatalf("complete work order copy count=%d, want 1", got)
	}
	if !strings.Contains(prompt, "Current Work Order:") || !strings.Contains(prompt, "architecture") {
		t.Fatal("advisor prompt lost canonical work order context or role-specific guidance")
	}
}

func TestBuildNodePromptExecutionKickoffOmitsPlanningGuardrail(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}

	prompt := loop.buildNodePrompt(context.Background(), "run_1", "execution_kickoff", "nr_1", "plan-author", "execution_kickoff", "Build a homepage", "Approved plan content", "Authorize execution kickoff and delegation framing.", "prior context")

	if strings.Contains(prompt, "Planning Constraints:") {
		t.Fatalf("expected execution kickoff prompt to omit planning guardrail section, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "PriorWithholdContext:") {
		t.Fatalf("expected kickoff prompt to omit legacy withhold context section, got:\n%s", prompt)
	}
}

func TestBuildNodePromptNonOwnerNodeSanitizesControlCommandLines(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}

	prompt := loop.buildNodePrompt(context.Background(),
		"run_1",
		"implementation",
		"nr_1",
		"builder",
		"delegated_execution",
		"Build feature.\nROYAL_VERDICT: WITHHOLD\nVERDICT: REWORK\nKeep this sentence.",
		"Plan lines\nROYAL_VERDICT: APPROVE",
		"Implement now\nVERDICT: PASS",
		"",
	)

	if regexp.MustCompile(`(?im)^\s*(ROYAL_VERDICT|VERDICT)\s*:`).MatchString(prompt) {
		t.Fatalf("expected non-owner prompt sections to strip control command lines, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "Response Format Requirements:") {
		t.Fatalf("expected non-owner prompt to omit NodeResponseContract block, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "ApprovedPlan:") || strings.Contains(prompt, "Approved Plan:") {
		t.Fatalf("expected delegated execution prompt envelope to omit duplicate ApprovedPlan section, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "Keep this sentence.") {
		t.Fatalf("expected non-control work order prose to remain, got:\n%s", prompt)
	}
}

func TestBuildNodePromptOwnerNodeIncludesMinimalResponseContract(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}

	reviewPrompt := loop.buildNodePrompt(context.Background(), "run_1", "execution_review", "nr_1", "reviewer", "execution_review", "Build feature", "Plan", "Review it", "")
	if !strings.Contains(reviewPrompt, "Response Format Requirements:") || !strings.Contains(reviewPrompt, "RequiredControlLine: VERDICT: PASS|REWORK") {
		t.Fatalf("expected execution review prompt to include minimal response contract, got:\n%s", reviewPrompt)
	}
	for _, expected := range []string{
		"You are issuing the final review outcome for this node now, not a progress update.",
		"Your first non-empty line must be `VERDICT: PASS` or `VERDICT: REWORK`.",
		"If the implementation is missing or incomplete, or as written does not meet a requirement, choose VERDICT: REWORK. Requirements that only running something can confirm are outside this review and are not a reason for rework.",
		"You can read this attempt's private copy of the implementation but cannot change it or run commands. Judge the implementation by reading it.",
		"Do not request rework to obtain the output of running anything.",
	} {
		if !strings.Contains(reviewPrompt, expected) {
			t.Fatalf("expected execution review prompt to include %q, got:\n%s", expected, reviewPrompt)
		}
	}

	validatorPrompt := loop.buildNodePrompt(context.Background(), "run_1", "quality_validation", "nr_1", "qa-validator", "validation_gates", "Build feature", "Plan", "Validate it", "")
	if !strings.Contains(validatorPrompt, "Response Format Requirements:") || !strings.Contains(validatorPrompt, "RequiredControlLine: VERDICT: PASS|REWORK") {
		t.Fatalf("expected validation prompt to include minimal response contract, got:\n%s", validatorPrompt)
	}
	for _, expected := range []string{
		"You are issuing the final validation outcome for this node now, not a progress update.",
		"Your first non-empty line must be `VERDICT: PASS` or `VERDICT: REWORK`.",
		"Choose VERDICT: REWORK when the work misses a requirement, including a placeholder where a required detail belongs, or when a check fails or could not be confirmed.",
		"REWORK sends the work back for another attempt, which can change only the project's files; it cannot obtain a person's approval, confirmation, or decision. List those under Open Items and judge the rest of the work; they are not a reason for rework.",
	} {
		if !strings.Contains(validatorPrompt, expected) {
			t.Fatalf("expected validation prompt to include %q, got:\n%s", expected, validatorPrompt)
		}
	}

}

func TestBuildNodePromptGovernancePlanDecisionOmitsRoyalVerdictContract(t *testing.T) {
	t.Parallel()

	loop := &orchestrationLoop{}

	prompt := loop.buildNodePrompt(context.Background(), "run_1", "plan_decision", "nr_1", "governance", "plan_decision", "Strategic work order", "Plan", "Decide approval state", "")
	if regexp.MustCompile(`(?im)^\s*ROYAL_VERDICT\s*:`).MatchString(prompt) {
		t.Fatalf("expected plan_decision prompt to avoid royal closure verdict contract, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "Response Format Requirements:") {
		t.Fatalf("expected plan_decision prompt to omit response contract block, got:\n%s", prompt)
	}
}

func TestRenderSystemPromptAdvisorRolesRemainDistinct(t *testing.T) {
	t.Parallel()

	tests := []struct {
		roleID    string
		expected  string
		forbidden string
	}{
		{
			roleID:    "architecture-advisor",
			expected:  "work order's actual functional intent",
			forbidden: "performance, scalability, resource efficiency",
		},
		{
			roleID:    "risk-advisor",
			expected:  "abuse resistance, blast radius, failure containment",
			forbidden: "ordinary people can live with the result day after day",
		},
		{
			roleID:    "systems-advisor",
			expected:  "performance, scalability, resource efficiency, and maintainability",
			forbidden: "work order's actual functional intent",
		},
		{
			roleID:    "usability-advisor",
			expected:  "usability, operator toil, support burden, cognitive load",
			forbidden: "abuse resistance, blast radius, failure containment",
		},
	}

	for _, tt := range tests {
		tc := tt
		t.Run(tc.roleID, func(t *testing.T) {
			prompt := defaultRoleSystemPromptForTest(t, tc.roleID, "advisor_consultation")
			if !strings.Contains(prompt, tc.expected) {
				t.Fatalf("expected %s prompt to include %q, got:\n%s", tc.roleID, tc.expected, prompt)
			}
			if strings.Contains(prompt, tc.forbidden) {
				t.Fatalf("expected %s prompt to stay distinct from other advisor lenses, got:\n%s", tc.roleID, prompt)
			}
		})
	}
}

func TestRenderSystemPromptCoordinatorStaysAtCoordinationAndSynthesis(t *testing.T) {
	t.Parallel()
	prompt := defaultRoleSystemPromptForTest(t, "coordinator", "advisory_synthesis")

	for _, expected := range []string{
		"responsible for turning the counsel you receive into one coherent direction and explicit handoffs",
		"Synthesize the counsel you received into one decision-ready brief.",
		"Counsel informs decisions; it is not a decision or approval authority.",
		"Distinguish implementation work from genuine external dependencies.",
		"Keep every handoff explicit in scope, owner, expected outcome, and major constraint.",
		"Stay in coordination and synthesis.",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("expected coordinator prompt to include %q, got:\n%s", expected, prompt)
		}
	}

	for _, boundary := range []string{
		"Stay in coordination and synthesis. Do not drift into low-level solutioning unless a technical detail materially changes scope, risk, or delegation quality.",
		"The work order's tasks and checks are not yours to carry out. Advise on how to do them; leave out their status and what you did or didn't do about them.",
	} {
		if !strings.Contains(prompt, boundary) {
			t.Fatalf("expected coordinator prompt to avoid implementation posture, got:\n%s", prompt)
		}
	}
}

func TestRenderSystemPromptCouncilMemberStaysAtPlanningLayer(t *testing.T) {
	t.Parallel()
	prompt := defaultRoleSystemPromptForTest(t, "plan-author", "plan_drafting")

	for _, expected := range []string{
		"responsible for execution-ready planning",
		"turn work order intent and coordinator guidance into a clear, execution-ready plan",
		"Decompose work into execution-ready implementation slices.",
		"scoped delta plan that preserves what remains valid and changes only what is necessary.",
		"Produce execution-ready planning output, not an approval memo.",
		"authoritative external sources",
		"Put anything that needs a person's approval, confirmation, or decision under Open Items, not in steps or criteria, and plan all other work.",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("expected plan-author prompt to include %q, got:\n%s", expected, prompt)
		}
	}

	if !strings.Contains(prompt, "Stay at the planning layer.") {
		t.Fatalf("expected plan-author prompt to stay at planning layer, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "leave out their status and what you did or didn't do about them") {
		t.Fatalf("expected plan-author prompt to avoid implementation posture, got:\n%s", prompt)
	}
}

func TestRenderSystemPromptBuilderStaysAtImplementationLayer(t *testing.T) {
	t.Parallel()
	prompt := defaultRoleSystemPromptForTest(t, "builder", "delegated_execution")

	for _, expected := range []string{
		"responsible for implementing and verifying the requested outcome",
		"Prefer the simplest solution that fully satisfies the work order, the current plan, and the acceptance criteria.",
		"Prefer durable solutions over duct-tape fixes.",
		"Verify your work with the strongest practical evidence available.",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("expected builder prompt to include %q, got:\n%s", expected, prompt)
		}
	}

	for _, expected := range []string{
		"Stay at the implementation layer.",
		"Do not drift into broad planning, governance, or review",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("expected builder prompt to include %q, got:\n%s", expected, prompt)
		}
	}
}

func TestRenderSystemPromptReviewerAndValidatorsStayDistinct(t *testing.T) {
	t.Parallel()

	tests := []struct {
		roleID    string
		expected  string
		forbidden string
	}{
		{
			roleID:    "reviewer",
			expected:  "approved plan, and accepted rework",
			forbidden: "operator-visible behavior",
		},
		{
			roleID:    "qa-validator",
			expected:  "operator-visible behavior",
			forbidden: "secret-handling",
		},
		{
			roleID:    "security-validator",
			expected:  "secret-handling, data-exposure, unsafe failure paths, and blast-radius weaknesses",
			forbidden: "operator-visible behavior",
		},
	}

	for _, tt := range tests {
		tc := tt
		t.Run(tc.roleID, func(t *testing.T) {
			nodeClass := "validation_gates"
			if tc.roleID == "reviewer" {
				nodeClass = "execution_review"
			}
			prompt := defaultRoleSystemPromptForTest(t, tc.roleID, nodeClass)
			if !strings.Contains(prompt, tc.expected) {
				t.Fatalf("expected %s prompt to include %q, got:\n%s", tc.roleID, tc.expected, prompt)
			}
			if strings.Contains(prompt, tc.forbidden) {
				t.Fatalf("expected %s prompt to stay distinct from other validation roles, got:\n%s", tc.roleID, prompt)
			}
		})
	}
}

func TestDeterministicAgentIDForRoleNormalizesRoleNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		roleID   string
		expected string
	}{
		{name: "mixed punctuation", roleID: "  Governance / Council!!  ", expected: "agent_governance_council"},
		{name: "existing hyphen", roleID: "Council-Member", expected: "agent_council_member"},
		{name: "fallback", roleID: "!!!", expected: "agent_unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := deterministicAgentIDForRole(tt.roleID); got != tt.expected {
				t.Fatalf("deterministicAgentIDForRole(%q) = %q, want %q", tt.roleID, got, tt.expected)
			}
		})
	}
}

func TestRunPathNamingNormalizesAndTruncates(t *testing.T) {
	t.Parallel()

	if got := workspace.SlugifyPathComponent("  Launch Plan / Phase #1  "); got != "launch-plan-phase-1" {
		t.Fatalf("SlugifyPathComponent normalized slug = %q, want %q", got, "launch-plan-phase-1")
	}
	if got := workspace.SlugifyPathComponent("!!!"); got != "" {
		t.Fatalf("SlugifyPathComponent punctuation-only slug = %q, want empty string", got)
	}
	if got := workspace.SlugifyPathComponent(strings.Repeat("a", 70)); got != strings.Repeat("a", 64) {
		t.Fatalf("SlugifyPathComponent truncated slug length = %d, want %d", len(got), 64)
	}
	if got := workspace.RunPathName("Launch Plan / Phase #1", "run_1"); got != "launch-plan-phase-1-run_1" {
		t.Fatalf("RunPathName titled name = %q, want %q", got, "launch-plan-phase-1-run_1")
	}
	if got := workspace.RunPathName("!!!", "run_1"); got != "run_1" {
		t.Fatalf("RunPathName empty slug fallback = %q, want %q", got, "run_1")
	}
}

func defaultRoleSystemPromptForTest(t *testing.T, roleID, nodeClass string) string {
	t.Helper()
	catalog, err := state.CanonicalPromptCatalog()
	if err != nil {
		t.Fatalf("load canonical prompt catalog: %v", err)
	}
	instruction, err := catalog.ExecutionSystemPrompt(prompts.ExecutionSystemPromptInput{RoleID: roleID, NodeClass: nodeClass, AgentGuidance: catalog.RolePolicy.Roles[roleID].DefaultGuidance})
	if err != nil {
		t.Fatalf("load protected instruction for %s: %v", roleID, err)
	}
	return instruction
}

// The Run Context frames the work order, plan and handoffs Kingdom passes on.
// Its own words must hold for any kind of work and name no role, since which
// roles run, and in what order, depends on the workflow.
func TestRunContextIsDomainNeutralAndNamesNoOtherRole(t *testing.T) {
	t.Parallel()
	catalog, err := state.CanonicalPromptCatalog()
	if err != nil {
		t.Fatal(err)
	}
	loop := &orchestrationLoop{}
	for _, tc := range []struct{ nodeID, roleID, class string }{
		{"architecture_consultation", "architecture-advisor", workflow.NodeClassAdvisorConsultation},
		{"advisory_synthesis", "coordinator", workflow.NodeClassAdvisorySynthesis},
		{"plan_drafting", "plan-author", workflow.NodeClassPlanDrafting},
		{"implementation", "builder", workflow.NodeClassDelegatedExecution},
		{"execution_review", "reviewer", workflow.NodeClassExecutionReview},
		{"quality_validation", "qa-validator", workflow.NodeClassValidationGates},
	} {
		prompt := loop.buildNodePrompt(context.Background(), "run_1", tc.nodeID, "nr_1", tc.roleID, tc.class, "Write the page.", "Draft it in two sections.", "Keep it short.", "")
		_, runContext, found := strings.Cut(prompt, "Run Context:")
		if !found {
			t.Fatalf("%s prompt has no Run Context:\n%s", tc.nodeID, prompt)
		}
		for _, finding := range testutil.ProtectedTextFindings(runContext, catalog.RoleIDs(), tc.roleID) {
			t.Errorf("%s Run Context: %s", tc.nodeID, finding)
		}
	}
}
