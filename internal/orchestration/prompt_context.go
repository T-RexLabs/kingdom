package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"kingdom/internal/core/agenttools"
	"kingdom/internal/core/openitems"
	"kingdom/internal/core/verdict"
	"kingdom/internal/core/workflow"
	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/prompts"
	"kingdom/internal/securefs"
	"kingdom/internal/state"
)

type promptAssembly struct {
	ctx   context.Context
	files []*promptFile
}
type opencodePromptOpener func(context.Context) (io.ReadCloser, error)

func (a *promptAssembly) close() {
	for _, file := range a.files {
		_ = file.Close()
	}
}
func (a *promptAssembly) prepare(doc promptDocument) (*promptFile, error) {
	file, err := preparePromptDocument(a.ctx, doc)
	if err == nil {
		a.files = append(a.files, file)
	}
	return file, err
}
func promptPrepared(file *promptFile) promptDocument {
	if file == nil {
		return promptDocument{}
	}
	return promptSource(file.source())
}

func (o *orchestrationLoop) approvedPlanDocument(ctx context.Context, runID string) (promptDocument, error) {
	revisions := state.NewRunPlanRevisionStore(o.db)
	review, found, err := state.NewRunPlanReviewStore(o.db).LatestApprovedRunPlanReview(ctx, runID)
	if err != nil {
		return promptDocument{}, err
	}
	if found {
		revision, found, err := revisions.RunPlanRevision(ctx, review.ReviewedPlanRevisionID)
		if err != nil {
			return promptDocument{}, err
		}
		if !found {
			return promptDocument{}, fmt.Errorf("approved plan revision is missing")
		}
		return promptSource(func(ctx context.Context) (io.ReadCloser, error) { return revisions.OpenContent(ctx, revision) }), nil
	}
	var planState string
	if err := o.db.QueryRowContext(ctx, `SELECT plan_state FROM workflow_runs WHERE run_id=?`, runID).Scan(&planState); err != nil {
		return promptDocument{}, err
	}
	if planState != "approved" {
		return promptDocument{}, nil
	}
	revision, found, err := revisions.CurrentRunPlanRevision(ctx, runID)
	if err != nil || !found {
		return promptDocument{}, err
	}
	return promptSource(func(ctx context.Context) (io.ReadCloser, error) { return revisions.OpenContent(ctx, revision) }), nil
}

func (o *orchestrationLoop) executionOutputDocument(record executionstore.RunExecutionOutputRecord) promptDocument {
	if record.OutputTextRef == nil {
		return promptLiteral(nullStringValue(record.OutputText))
	}
	ref := *record.OutputTextRef
	return promptSource(func(ctx context.Context) (io.ReadCloser, error) {
		return o.canonicalExecutionStore().OpenProviderContent(ctx, ref)
	})
}

func (o *orchestrationLoop) advisorSynthesisDocument(ctx context.Context, runID string, a *promptAssembly) (promptDocument, error) {
	records, err := o.canonicalExecutionStore().ListLatestRunExecutionOutputs(ctx, executionstore.ListRunExecutionOutputsRequest{RunID: runID, NodeClasses: []string{"advisor_consultation"}, States: []string{"committed_success"}})
	if err != nil {
		return promptDocument{}, err
	}
	var responses []promptDocument
	for _, record := range records {
		if strings.TrimSpace(record.NodeID) == "" {
			continue
		}
		body, err := a.prepare(promptAgentOutput(o.executionOutputDocument(record)))
		if err != nil {
			return promptDocument{}, err
		}
		if body.size == 0 {
			continue
		}
		responses = append(responses, promptSection(humanizePromptIdentifier(record.NodeID), promptPrepared(body)))
	}
	if len(responses) == 0 {
		return promptDocument{}, nil
	}
	return promptSection("Counsel Received", promptInstructions(responses...)), nil
}

// earlierReworkRounds bounds the rework history the builder receives. A fix
// one round asked for is most often undone one or two rounds later; older
// findings are already part of the files the gates check.
const earlierReworkRounds = 3

// reworkRound is one builder attempt and the gate responses that judged it.
type reworkRound struct {
	attempt   int
	builder   executionstore.RunExecutionOutputRecord
	responses []executionstore.RunExecutionOutputRecord
}

// reworkRounds returns the run's rounds since its latest approved plan, oldest
// first: a revised plan replaces what earlier rounds asked for. Each round's
// responses read in one gate order: reviews first, then the validators, each
// by node.
func (o *orchestrationLoop) reworkRounds(ctx context.Context, runID string) ([]reworkRound, error) {
	// Commit order is causal here: a gate commits only after the builder
	// attempt it judged, with a model turn in between.
	history, err := o.canonicalExecutionStore().ListRunExecutionOutputs(ctx, executionstore.ListRunExecutionOutputsRequest{RunID: runID, NodeClasses: []string{workflow.NodeClassDelegatedExecution, workflow.NodeClassExecutionReview, workflow.NodeClassValidationGates}, States: []string{"committed_success", "committed_failure"}})
	if err != nil {
		return nil, err
	}
	var since time.Time
	if approval, found, err := state.NewRunPlanReviewStore(o.db).LatestApprovedRunPlanReview(ctx, runID); err != nil {
		return nil, err
	} else if found {
		if since, err = time.Parse(time.RFC3339Nano, approval.CreatedAt); err != nil {
			return nil, fmt.Errorf("parse plan approval time: %w", err)
		}
	}
	var rounds []reworkRound
	for _, record := range history {
		committed, err := time.Parse(time.RFC3339Nano, firstNonEmptyString(nullStringValue(record.CommittedAt), nullStringValue(record.TerminalObservedAt)))
		if err != nil {
			return nil, fmt.Errorf("parse commit time of attempt %q: %w", record.AttemptID, err)
		}
		switch {
		case committed.Before(since):
		case resolvedNodeClass(record.NodeID, record.NodeClass) == workflow.NodeClassDelegatedExecution:
			rounds = append(rounds, reworkRound{attempt: record.Attempt, builder: record})
		case len(rounds) > 0:
			rounds[len(rounds)-1].responses = append(rounds[len(rounds)-1].responses, record)
		}
	}
	for _, r := range rounds {
		sort.SliceStable(r.responses, func(i, j int) bool {
			left, right := resolvedNodeClass(r.responses[i].NodeID, r.responses[i].NodeClass), resolvedNodeClass(r.responses[j].NodeID, r.responses[j].NodeClass)
			if left != right {
				if left == workflow.NodeClassExecutionReview {
					return true
				}
				if right == workflow.NodeClassExecutionReview {
					return false
				}
			}
			return r.responses[i].NodeID < r.responses[j].NodeID
		})
	}
	return rounds, nil
}

// failureContextDocument returns the rework the builder's next attempt answers
// and the rework of the rounds before it, oldest first, so a fix one round
// asked for is not undone by the next.
func (o *orchestrationLoop) failureContextDocument(ctx context.Context, runID string, a *promptAssembly) (current, earlier promptDocument, err error) {
	rounds, err := o.reworkRounds(ctx, runID)
	if err != nil || len(rounds) == 0 {
		return promptDocument{}, promptDocument{}, err
	}
	if current, err = o.reworkResponsesDocument(rounds[len(rounds)-1].responses, 0, isOwnerFailureReasonCode, a); err != nil {
		return promptDocument{}, promptDocument{}, err
	}
	var reworked []reworkRound
	for _, r := range rounds[:len(rounds)-1] {
		if slices.ContainsFunc(r.responses, func(record executionstore.RunExecutionOutputRecord) bool {
			return verdict.IsReworkReasonCode(reasonCodeOf(record))
		}) {
			reworked = append(reworked, r)
		}
	}
	var parts []promptDocument
	for _, r := range reworked[max(0, len(reworked)-earlierReworkRounds):] {
		doc, err := o.reworkResponsesDocument(r.responses, r.attempt, verdict.IsReworkReasonCode, a)
		if err != nil {
			return promptDocument{}, promptDocument{}, err
		}
		parts = append(parts, doc)
	}
	return current, promptInstructions(parts...), nil
}

// gateRoundsDocument returns what a review or validation step answered in the
// rounds before the one it now judges, and what the builder reported for the
// work it now judges, so a later round checks what it asked for instead of
// starting over. Only the step's own answers count, so each gate keeps its
// lens; a step that has not answered since the plan was approved gets neither.
func (o *orchestrationLoop) gateRoundsDocument(ctx context.Context, runID, nodeID string, a *promptAssembly) (earlier, report promptDocument, err error) {
	rounds, err := o.reworkRounds(ctx, runID)
	if err != nil || len(rounds) < 2 {
		return promptDocument{}, promptDocument{}, err
	}
	// A round's answer is the step's last verdict on that build: a pass, or
	// what the builder was told as rework. Failed attempts that were retried
	// are not answers.
	var parts []promptDocument
	for _, r := range rounds[:len(rounds)-1] {
		var answer *executionstore.RunExecutionOutputRecord
		for i, record := range r.responses {
			reason := reasonCodeOf(record)
			if record.NodeID == nodeID && (record.State == "committed_success" || isOwnerFailureReasonCode(reason)) {
				answer = &r.responses[i]
			}
		}
		if answer == nil {
			continue
		}
		doc := promptAgentOutput(o.executionOutputDocument(*answer))
		doc.sanitize = true
		body, err := a.prepare(doc)
		if err != nil {
			return promptDocument{}, promptDocument{}, err
		}
		if body.size == 0 {
			continue
		}
		outcome := "Passed"
		if reason := reasonCodeOf(*answer); isOwnerFailureReasonCode(reason) {
			outcome = failureReasonLabel(answer.NodeID, answer.NodeClass, reason)
		}
		label := fmt.Sprintf("Attempt %d - %s - %s", r.attempt, humanizePromptIdentifier(answer.NodeID), outcome)
		parts = append(parts, promptJoin("\n", promptLiteral(label), promptPrepared(body)))
	}
	if len(parts) == 0 {
		return promptDocument{}, promptDocument{}, nil
	}
	builder := promptAgentOutput(o.executionOutputDocument(rounds[len(rounds)-1].builder))
	builder.sanitize = true
	body, err := a.prepare(builder)
	if err != nil {
		return promptDocument{}, promptDocument{}, err
	}
	return promptInstructions(parts[max(0, len(parts)-earlierReworkRounds):]...), promptPrepared(body), nil
}

func reasonCodeOf(record executionstore.RunExecutionOutputRecord) string {
	return firstNonEmptyString(nullStringValue(record.OutcomeReasonCode), nullStringValue(record.FailureCode))
}

// reworkResponsesDocument renders the gate responses that asked for rework,
// labelled with the builder attempt they judged when attempt is set.
func (o *orchestrationLoop) reworkResponsesDocument(records []executionstore.RunExecutionOutputRecord, attempt int, asksForRework func(string) bool, a *promptAssembly) (promptDocument, error) {
	var parts []promptDocument
	for _, record := range records {
		reason := reasonCodeOf(record)
		if !asksForRework(reason) {
			continue
		}
		doc := promptAgentOutput(o.executionOutputDocument(record))
		doc.sanitize = true
		body, err := a.prepare(doc)
		if err != nil {
			return promptDocument{}, err
		}
		response := promptPrepared(body)
		if body.size == 0 {
			response = promptLiteral(formatFailureContextResponse(record.NodeID, record.NodeClass, reason, ""))
			if response.text == "" {
				continue
			}
		}
		label := fmt.Sprintf("%s - %s", humanizePromptIdentifier(record.NodeID), failureReasonLabel(record.NodeID, record.NodeClass, reason))
		if attempt > 0 {
			label = fmt.Sprintf("Attempt %d - %s", attempt, label)
		}
		parts = append(parts, promptJoin("\n", promptLiteral(label), response))
	}
	return promptInstructions(parts...), nil
}

// builderInstructionDocument gives the builder the approved plan, the rework
// earlier attempts answered, the rework requested of its last attempt, and the
// handoff instruction, so the rework reads oldest first. A plan revised after
// rework keeps what remains valid and changes only what is necessary.
func (o *orchestrationLoop) builderInstructionDocument(ctx context.Context, runID string, scoped, approved promptDocument, a *promptAssembly) (promptDocument, error) {
	approvedFile, err := a.prepare(promptAgentOutput(approved))
	if err != nil {
		return promptDocument{}, err
	}
	plan := promptPrepared(approvedFile)
	plan.fallback = "none"
	failure, earlier, err := o.failureContextDocument(ctx, runID, a)
	if err != nil {
		return promptDocument{}, err
	}
	scoped = promptAgentOutput(scoped)
	scoped.dropComposed = true
	scopedFile, err := a.prepare(scoped)
	if err != nil {
		return promptDocument{}, err
	}
	failureFile, err := a.prepare(failure)
	if err != nil {
		return promptDocument{}, err
	}
	earlierFile, err := a.prepare(earlier)
	if err != nil {
		return promptDocument{}, err
	}
	return promptInstructions(promptSection("Approved Plan", plan), promptJoin("\n\n", promptSection("Earlier Rework", promptPrepared(earlierFile)), promptSection("Rework Requested", promptPrepared(failureFile)), promptSection("Handoff", promptPrepared(scopedFile)))), nil
}

func (o *orchestrationLoop) dispatchGuidanceDocument(ctx context.Context, runID, nodeID, nodeClass string, attempt int, delegator, delegate string, approved promptDocument, a *promptAssembly) (promptDocument, string, error) {
	class := resolvedNodeClass(nodeID, nodeClass)
	if class == workflow.NodeClassOpenItems {
		raised, err := o.raisedOpenItems(ctx, runID)
		if err != nil {
			return promptDocument{}, "", err
		}
		lines := make([]string, 0, len(raised))
		for _, item := range raised {
			lines = append(lines, fmt.Sprintf("- [%s] %s", item.ID, item.Text))
		}
		return promptLiteral(strings.Join(lines, "\n")), "", nil
	}
	if delegator == "" {
		return promptDocument{}, "", nil
	}
	// The synthesis's Open Items reach the plan author, who carries them into
	// the plan's own section; later steps never see an Open Items section.
	stripScoped := stripAgentOutput
	if class == workflow.NodeClassPlanDrafting {
		stripScoped = stripControlCommandLines
	}
	scoped := strings.TrimSpace(stripScoped(o.latestScopedInstructionForNode(ctx, runID, nodeID, delegator, delegate)))
	if scoped != "" && class != "advisory_synthesis" && class != "delegated_execution" {
		return promptLiteral(scoped), scoped, nil
	}
	switch class {
	case workflow.NodeClassAdvisorySynthesis:
		advisors, err := o.advisorSynthesisDocument(ctx, runID, a)
		if err != nil {
			return promptDocument{}, "", err
		}
		return promptInstructions(promptLiteral(scoped), promptLiteral(o.operatorReworkFeedbackForAdvisoryAttempt(ctx, runID, attempt)), advisors), scoped, nil
	case workflow.NodeClassPlanDrafting:
		feedback := []promptDocument{promptLiteral(o.operatorPlanReworkFeedbackForPlanAttempt(ctx, runID, attempt)), promptLiteral(o.operatorFinalReworkFeedbackForPlanAttempt(ctx, runID, attempt))}
		output, found, err := o.planningOutputStore().LatestRunPlanningOutput(ctx, runID, state.RunPlanningOutputKindAdvisoryGuidance)
		if err != nil {
			return promptDocument{}, "", err
		}
		if found {
			guidance, err := a.prepare(promptFiltered(promptSource(func(ctx context.Context) (io.ReadCloser, error) {
				return o.planningOutputStore().OpenContent(ctx, output)
			})))
			if err != nil {
				return promptDocument{}, "", err
			}
			if guidance.size > 0 {
				return promptInstructions(append(feedback, promptPrepared(guidance))...), scoped, nil
			}
		}
		upstream := stripControlCommandLines(o.latestScopedInstructionForNode(ctx, runID, "advisory_synthesis", deterministicAgentIDForRole("governance"), delegator))
		return promptInstructions(append(feedback, promptLiteral(upstream))...), scoped, nil
	case workflow.NodeClassDelegatedExecution:
		doc, err := o.builderInstructionDocument(ctx, runID, promptLiteral(scoped), approved, a)
		return doc, scoped, err
	default:
		return promptDocument{}, scoped, nil
	}
}

type dispatchPromptConfiguration struct {
	SystemPrompt string
}

// runPinnedNodePrompt resolves the node's system prompt and Final Checks from
// the run's immutable configuration snapshot, never the latest catalog.
func (o *orchestrationLoop) runPinnedNodePrompt(ctx context.Context, run runSnapshot, node nodeDefinition) (prompts.Catalog, string, string, error) {
	snapshot, err := state.LoadRunAgentConfigurationSnapshot(ctx, o.db, run.RunID)
	if err != nil {
		return prompts.Catalog{}, "", "", fmt.Errorf("load run agent configuration snapshot: %w", err)
	}
	roleConfiguration := snapshot.ForRole(node.RequiredRole)
	nodeClass := resolvedNodeClass(node.NodeID, node.NodeClass)
	agent := o.providerPolicy.AgentForRole(node.RequiredRole)
	access, err := o.runInternetAccess(ctx, run.RunID, agent)
	if err != nil {
		return prompts.Catalog{}, "", "", err
	}
	systemPrompt, err := snapshot.PromptCatalog.ExecutionSystemPrompt(prompts.ExecutionSystemPromptInput{
		RoleID: node.RequiredRole, NodeClass: nodeClass,
		RunsCommands:       agenttools.RunsCommands(agent),
		CommunicationStyle: roleConfiguration.Voice.Instruction, AgentGuidance: roleConfiguration.GuidanceText,
		Access: access,
	})
	if err != nil {
		return prompts.Catalog{}, "", "", fmt.Errorf("compose run-pinned agent system prompt: %w", err)
	}
	finalChecks := snapshot.PromptCatalog.FinalChecksSection(nodeClass)
	return snapshot.PromptCatalog, systemPrompt, finalChecks, nil
}

// runInternetAccess is what an agent of the run reaches on the web: the run's
// level, whether the agent has a browser and commands, and the Allowed Hosts
// as they are now.
func (o *orchestrationLoop) runInternetAccess(ctx context.Context, runID, agent string) (prompts.InternetAccess, error) {
	var level string
	if err := o.db.QueryRowContext(ctx, `SELECT internet_access FROM workflow_runs WHERE run_id=?`, runID).Scan(&level); err != nil {
		return prompts.InternetAccess{}, fmt.Errorf("load the run's internet access: %w", err)
	}
	hosts, err := state.AllowedHostNames(ctx, o.db)
	if err != nil {
		return prompts.InternetAccess{}, err
	}
	return prompts.InternetAccess{
		Level:        level,
		Browser:      slices.Contains(agenttools.Permissions(agent), agenttools.PageOpen),
		Commands:     agenttools.RunsCommands(agent),
		AllowedHosts: hosts,
	}, nil
}

// prepareResumePrompt is the only new input of a resumed attempt: the source
// conversation already holds the original Run Context. It names the restored
// checkpoint and repeats the pinned Final Checks as the last section.
func (o *orchestrationLoop) prepareResumePrompt(ctx context.Context, run runSnapshot, node nodeDefinition, resume state.AttemptResumeInput) (*promptFile, dispatchPromptConfiguration, error) {
	catalog, systemPrompt, finalChecks, err := o.runPinnedNodePrompt(ctx, run, node)
	if err != nil {
		return nil, dispatchPromptConfiguration{}, err
	}
	continuation, err := catalog.ResumeContinuationSection()
	if err != nil {
		return nil, dispatchPromptConfiguration{}, err
	}
	var phase, failureCode string
	if err := o.db.QueryRowContext(ctx, `SELECT state,COALESCE(failure_code,'') FROM attempt_executions WHERE attempt_id=?`, resume.Checkpoint.SourceAttemptID).Scan(&phase, &failureCode); err != nil {
		return nil, dispatchPromptConfiguration{}, fmt.Errorf("load resumed attempt outcome: %w", err)
	}
	outcome := strings.TrimPrefix(phase, "committed_")
	if failureCode = strings.TrimSpace(failureCode); failureCode != "" {
		outcome += " (" + failureCode + ")"
	}
	checkpoint := "Saved Checkpoint:\n- Previous attempt: " + outcome + "\n- Saved at: " + resume.Checkpoint.CapturedAt
	file, err := preparePromptDocument(ctx, promptInstructions(promptLiteral(continuation), promptLiteral(checkpoint), promptLiteral(finalChecks)))
	if err != nil {
		return nil, dispatchPromptConfiguration{}, err
	}
	return file, dispatchPromptConfiguration{SystemPrompt: systemPrompt}, nil
}

func (o *orchestrationLoop) prepareDispatchPrompt(ctx context.Context, run runSnapshot, node nodeDefinition, attempt nodeAttempt, delegator string) (*promptFile, string, dispatchPromptConfiguration, error) {
	a := &promptAssembly{ctx: ctx}
	defer a.close()
	workOrder, err := o.workOrderTextForRun(ctx, run.RunID)
	if err != nil {
		return nil, "", dispatchPromptConfiguration{}, err
	}
	approved, err := o.approvedPlanDocument(ctx, run.RunID)
	if err != nil {
		return nil, "", dispatchPromptConfiguration{}, err
	}
	guidance, scoped, err := o.dispatchGuidanceDocument(ctx, run.RunID, node.NodeID, node.NodeClass, attempt.Attempt, delegator, attempt.AgentID, approved, a)
	if err != nil {
		return nil, "", dispatchPromptConfiguration{}, err
	}
	prepared, err := a.prepare(guidance)
	if err != nil {
		return nil, "", dispatchPromptConfiguration{}, err
	}
	guidance = promptPrepared(prepared)
	_, systemPrompt, finalChecks, err := o.runPinnedNodePrompt(ctx, run, node)
	if err != nil {
		return nil, "", dispatchPromptConfiguration{}, err
	}
	var extras runContextExtras
	switch resolvedNodeClass(node.NodeID, node.NodeClass) {
	case workflow.NodeClassExecutionReview, workflow.NodeClassValidationGates:
		if extras.earlierRounds, extras.builderReport, err = o.gateRoundsDocument(ctx, run.RunID, node.NodeID, a); err != nil {
			return nil, "", dispatchPromptConfiguration{}, err
		}
		fallthrough
	case workflow.NodeClassDelegatedExecution:
		if extras.showcases, err = o.runShowcasesText(ctx, run.RunID); err != nil {
			return nil, "", dispatchPromptConfiguration{}, err
		}
	}
	doc := o.buildNodeContextDocument(ctx, run.RunID, node.NodeID, node.NodeClass, finalChecks, promptSource(workOrder), approved, guidance, extras)
	file, err := preparePromptDocument(ctx, doc)
	if err != nil {
		return nil, "", dispatchPromptConfiguration{}, err
	}
	// The streamed context framing ends with one newline.
	if _, err := file.WriteString("\n"); err != nil {
		file.Close()
		return nil, "", dispatchPromptConfiguration{}, err
	}
	file.size++
	h := sha256.New()
	if _, err := securefs.Copy(ctx, h, io.NewSectionReader(file.File, 0, file.size)); err != nil {
		file.Close()
		return nil, "", dispatchPromptConfiguration{}, err
	}
	file.sha = hex.EncodeToString(h.Sum(nil))
	return file, scoped, dispatchPromptConfiguration{SystemPrompt: systemPrompt}, nil
}

// raisedOpenItems returns the Open Items the run's steps raised, for the Open
// Items step to summarize.
func (o *orchestrationLoop) raisedOpenItems(ctx context.Context, runID string) ([]openitems.Raised, error) {
	steps, err := o.canonicalExecutionStore().OpenItemSteps(ctx, []string{runID})
	if err != nil {
		return nil, err
	}
	outputs := make([]openitems.StepOutput, 0, len(steps[runID]))
	for _, step := range steps[runID] {
		outputs = append(outputs, step.StepOutput)
	}
	return openitems.RaisedItems(outputs), nil
}
