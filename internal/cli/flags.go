package cli

import (
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	kingdom "kingdom/internal/orchestration"
)

type initCommandOptions struct {
	rexyProvider, rexyAccount, rexyEffort string
	projectPath                           string
	force                                 bool
	publishMode                           string
	autonomousApprovalsRaw                string
	providerEngine                        string
	rexyBinaryPath                        string
	rexyModel                             string
	listen                                string
	basePath                              string
}

type cleanCommandOptions struct {
	projectPath string
}

type summonOptions struct {
	configPath   string
	detach       bool
	listen       string
	host         string
	port         int
	portExplicit bool
	readyTimeout time.Duration
}

type summonConfigOptions struct {
	configPath string
}

type summonLogsOptions struct {
	configPath string
	follow     bool
	lines      int
}

type createWorkOrderOptions struct {
	title                  string
	text                   string
	metadataRaw            string
	gates                  runGateOptions
	autonomousApprovalsRaw string
	publishModeRaw         string
	globalModel            string
	agentModelOverridesRaw string
}

type runStartOptions struct {
	workOrderID            string
	gates                  runGateOptions
	autonomousApprovalsRaw string
	publishModeRaw         string
	globalModel            string
	agentModelOverridesRaw string
}

type runStatusOptions struct {
	runID string
}

type runArtifactsExportOptions struct {
	runID      string
	outputPath string
}

type graphShowOptions struct {
	runID     string
	asMermaid bool
	asASCII   bool
}

type runResumeOptions struct {
	runID  string
	reason string
}

type nodeMutationOptions struct {
	runID   string
	nodeKey string
	reason  string
}

type timelineFollowOptions struct {
	runID string
}

type approvalsListOptions struct {
	runID  string
	limit  int
	cursor string
}

type roundDecisionOptions struct {
	runID    string
	decision string
}

func bindRoundDecisionFlags(flags *flag.FlagSet, opts *roundDecisionOptions) {
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
	flags.StringVar(&opts.decision, "decision", "", "`decision`: continue (pass the gate for the rest of the run) or one_more_round")
}

type approvalDecisionOptions struct {
	runID  string
	action string
	reason string
}

func bindInitFlags(flags *flag.FlagSet, opts *initCommandOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.projectPath, "path", ".", "project root `path`")
	flags.BoolVar(&opts.force, "force", false, "overwrite generated files")
	flags.StringVar(&opts.publishMode, "publish-mode", kingdom.PublishModeDirect, "publish `mode`: direct or git_worktree")
	flags.StringVar(&opts.autonomousApprovalsRaw, "autonomous-approvals", "true", "default autonomous approvals for new runs: `true` or `false`")
	flags.StringVar(&opts.providerEngine, "provider-engine", "opencode", "provider `engine`: opencode or rexy")
	flags.StringVar(&opts.rexyProvider, "rexy-provider", "", "managed Rexy connection (chatgpt or openai)")
	flags.StringVar(&opts.rexyAccount, "rexy-account", "", "saved Rexy ChatGPT account label")
	flags.StringVar(&opts.rexyEffort, "rexy-effort", "", "managed model reasoning effort")
	flags.StringVar(&opts.rexyBinaryPath, "rexy-binary-path", "", "absolute rexy-server or pilot sidecar `path` for rexy mode")
	flags.StringVar(&opts.rexyModel, "rexy-model", "", "OpenAI `model` for planning and workflows in rexy mode")
	flags.StringVar(&opts.listen, "listen", "127.0.0.1:8080", "summon API listen `address`")
	flags.StringVar(&opts.basePath, "base-path", "/api/v1", "summon API base `path`")
}

func bindCleanFlags(flags *flag.FlagSet, opts *cleanCommandOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.projectPath, "path", ".", "project root `path`")
}

func bindSummonFlags(flags *flag.FlagSet, opts *summonOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.configPath, "config", filepath.Join(defaultInstallDirName, defaultConfigFileName), "summon config `path`")
	flags.BoolVar(&opts.detach, "d", false, "run summon in the background")
	flags.BoolVar(&opts.detach, "detach", false, "run summon in the background")
	flags.StringVar(&opts.listen, "listen", "", "override summon listen `address` for this run only")
	flags.StringVar(&opts.host, "host", "", "override summon listen `host` for this run only")
	flags.IntVar(&opts.port, "port", 0, "override summon listen `port` for this run only")
	flags.DurationVar(&opts.readyTimeout, "ready-timeout", defaultSummonReadyTimeout, "maximum readiness wait `duration`")
}

func bindSummonConfigFlags(flags *flag.FlagSet, opts *summonConfigOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.configPath, "config", filepath.Join(defaultInstallDirName, defaultConfigFileName), "summon config `path`")
}

func bindSummonLogsFlags(flags *flag.FlagSet, opts *summonLogsOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.configPath, "config", filepath.Join(defaultInstallDirName, defaultConfigFileName), "summon config `path`")
	flags.BoolVar(&opts.follow, "follow", false, "follow appended log output")
	flags.IntVar(&opts.lines, "lines", 50, "show the last `n` log lines before follow")
}

func bindCreateWorkOrderFlags(flags *flag.FlagSet, opts *createWorkOrderOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.title, "title", "", "work order `title`")
	flags.StringVar(&opts.text, "text", "", "work order `text`")
	flags.StringVar(&opts.globalModel, "global-model", "", "global model `provider/model` (example: github-copilot/gpt-5.4-mini); required when provider.engine=opencode")
	flags.StringVar(&opts.agentModelOverridesRaw, "agent-model-overrides", "", "optional `role=model` overrides (example: builder=github-copilot/gpt-5.4-mini,reviewer=github-copilot/gpt-5.4-mini)")
	flags.StringVar(&opts.publishModeRaw, "publish-mode", defaultPublishModeForCLI(), "publish `mode`: direct or git_worktree")
	flags.StringVar(&opts.autonomousApprovalsRaw, "autonomous-approvals", "true", "run autonomous approvals `value`: true or false")
	flags.StringVar(&opts.metadataRaw, "metadata-json", "", "optional work order metadata JSON `object`")
	bindRunGateFlags(flags, &opts.gates)
}

func bindRunStartFlags(flags *flag.FlagSet, opts *runStartOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.workOrderID, "work-order-id", "", "work order `id`")
	flags.StringVar(&opts.globalModel, "global-model", "", "global model `provider/model` (example: github-copilot/gpt-5.4-mini); required when provider.engine=opencode")
	flags.StringVar(&opts.agentModelOverridesRaw, "agent-model-overrides", "", "optional `role=model` overrides (example: builder=github-copilot/gpt-5.4-mini,reviewer=github-copilot/gpt-5.4-mini)")
	flags.StringVar(&opts.publishModeRaw, "publish-mode", defaultPublishModeForCLI(), "publish `mode`: direct or git_worktree")
	flags.StringVar(&opts.autonomousApprovalsRaw, "autonomous-approvals", "true", "run autonomous approvals `value`: true or false")
	bindRunGateFlags(flags, &opts.gates)
}

// runGateOptions are a run's review and validation settings. Round limits
// left unset use the workflow's own.
type runGateOptions struct {
	noReviews           bool
	noValidations       bool
	whenRoundsRunOut    string
	maxReviewRounds     optionalRounds
	maxValidationRounds optionalRounds
}

func bindRunGateFlags(flags *flag.FlagSet, opts *runGateOptions) {
	flags.BoolVar(&opts.noReviews, "no-reviews", false, "run without the review step")
	flags.BoolVar(&opts.noValidations, "no-validations", false, "run without the validation steps")
	flags.StringVar(&opts.whenRoundsRunOut, "when-rounds-run-out", "", "when review or validation has used all its rounds: `pass_and_continue` (default), stop_and_ask or keep_going")
	flags.Var(&opts.maxReviewRounds, "max-execution-review-cycles", "review `rounds` before the limit applies (default: the workflow's)")
	flags.Var(&opts.maxValidationRounds, "max-validation-rework-cycles", "validation `rounds` before the limit applies (default: the workflow's)")
}

// optionalRounds is a round limit flag that is sent only when given.
type optionalRounds struct {
	value int
	set   bool
}

func (o *optionalRounds) String() string {
	if o == nil || !o.set {
		return ""
	}
	return strconv.Itoa(o.value)
}

func (o *optionalRounds) Set(raw string) error {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < 1 {
		return fmt.Errorf("must be a whole number of at least 1")
	}
	o.value = value
	o.set = true
	return nil
}

func bindRunStatusFlags(flags *flag.FlagSet, opts *runStatusOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
}

func bindRunArtifactsExportFlags(flags *flag.FlagSet, opts *runArtifactsExportOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
	flags.StringVar(&opts.outputPath, "output", "", "output zip file `path` (default: <run-id>-artifacts.zip)")
}

func bindGraphShowFlags(flags *flag.FlagSet, opts *graphShowOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
	flags.BoolVar(&opts.asMermaid, "mermaid", false, "print Mermaid graph output")
	flags.BoolVar(&opts.asASCII, "ascii", false, "print ASCII graph output")
}

func bindRunResumeFlags(flags *flag.FlagSet, opts *runResumeOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
	flags.StringVar(&opts.reason, "reason", "", "resume reason `text`")
}

func bindNodeMutationFlags(flags *flag.FlagSet, opts *nodeMutationOptions, reasonLabel string) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
	flags.StringVar(&opts.nodeKey, "node-key", "", "node `key`")
	flags.StringVar(&opts.reason, "reason", "", reasonLabel+" `text`")
}

func bindTimelineFollowFlags(flags *flag.FlagSet, opts *timelineFollowOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
}

func bindApprovalsListFlags(flags *flag.FlagSet, opts *approvalsListOptions) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
	flags.IntVar(&opts.limit, "limit", 50, "timeline page `size`")
	flags.StringVar(&opts.cursor, "cursor", "", "timeline pagination `cursor`")
}

func bindApprovalDecisionFlags(flags *flag.FlagSet, opts *approvalDecisionOptions, actionDescription string) {
	if flags == nil || opts == nil {
		return
	}
	flags.StringVar(&opts.runID, "run-id", "", "run `id`")
	flags.StringVar(&opts.action, "action", "", actionDescription)
	flags.StringVar(&opts.reason, "reason", "", "decision rationale `text`")
}
