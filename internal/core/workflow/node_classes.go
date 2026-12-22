package workflow

const CodeInvalidNodeClass = "invalid_node_class"

// ReasonCodeNoOpenItemsRaised settles the Open Items step without running it
// when no step raised an Open Item.
const ReasonCodeNoOpenItemsRaised = "no_open_items_raised"

const (
	NodeClassWorkIntake          = "work_intake"
	NodeClassAdvisorConsultation = "advisor_consultation"
	NodeClassAdvisorySynthesis   = "advisory_synthesis"
	NodeClassPlanDrafting        = "plan_drafting"
	NodeClassPlanDecision        = "plan_decision"
	NodeClassExecutionKickoff    = "execution_kickoff"
	NodeClassDelegatedExecution  = "delegated_execution"
	NodeClassExecutionReview     = "execution_review"
	NodeClassValidationGates     = "validation_gates"
	NodeClassOpenItems           = "open_items"
	NodeClassCompletion          = "completion"
)

var canonicalNodeClasses = []string{
	NodeClassWorkIntake,
	NodeClassAdvisorConsultation,
	NodeClassAdvisorySynthesis,
	NodeClassPlanDrafting,
	NodeClassPlanDecision,
	NodeClassExecutionKickoff,
	NodeClassDelegatedExecution,
	NodeClassExecutionReview,
	NodeClassValidationGates,
	NodeClassOpenItems,
	NodeClassCompletion,
}

var canonicalNodeClassSet = func() map[string]struct{} {
	allowed := make(map[string]struct{}, len(canonicalNodeClasses))
	for _, nodeClass := range canonicalNodeClasses {
		allowed[nodeClass] = struct{}{}
	}
	return allowed
}()

func CanonicalNodeClasses() []string {
	return append([]string(nil), canonicalNodeClasses...)
}

func IsCanonicalNodeClass(nodeClass string) bool {
	_, ok := canonicalNodeClassSet[nodeClass]
	return ok
}
