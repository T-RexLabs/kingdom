package rexy

import (
	"context"
	"fmt"
	"slices"
)

// Bound both model requests and local operations independently. The final
// model turn can answer, but cannot start work it would never get to see.
const (
	workflowMaxTurns = 32
	workflowMaxCalls = 128
)

type workflowModelTurn func(context.Context, workflowTurn, func(string)) (workflowEvent, error)

// The host must return a result only when no operation is outstanding and any
// required receipt is durable. An error stops the loop rather than becoming a
// synthetic tool result, since the outcome may be unknown.
type workflowToolRunner func(context.Context, workflowCall) (text string, truncated bool, err error)

type workflowCursor struct {
	source, checkpoint string
	history            workflowHistory
	nextTurn           int
	remaining          int
}

type workflowBoundaryJournal interface {
	begin(context.Context, int) error
	complete(context.Context, int, workflowCursor) error
}

func freshWorkflowCursor(prompt string) workflowCursor {
	return workflowCursor{history: newWorkflowHistory(prompt), nextTurn: 1, remaining: workflowMaxCalls}
}

func runWorkflowLoop(ctx context.Context, turn workflowTurn, cursor workflowCursor, model workflowModelTurn, tool workflowToolRunner, progress func(string), journal workflowBoundaryJournal) (workflowEvent, error) {
	invocation := turn.Invocation
	for index := cursor.nextTurn; index <= workflowMaxTurns; index++ {
		if err := ctx.Err(); err != nil {
			return workflowEvent{}, err
		}
		turn.Invocation = fmt.Sprintf("%s-turn-%d", invocation, index)
		turn.Messages = cursor.history.messages
		if index == workflowMaxTurns || cursor.remaining == 0 {
			turn.Tools = nil
		}
		event, err := model(ctx, turn, progress)
		if err != nil {
			return workflowEvent{}, err
		}
		if err := ctx.Err(); err != nil {
			return workflowEvent{}, err
		}
		switch event.Kind {
		case "reply":
			if journal != nil {
				if err := journal.begin(ctx, index); err != nil {
					return workflowEvent{}, err
				}
			}
			return event, nil
		case "proposals":
			if len(turn.Tools) == 0 || tool == nil || len(event.Calls) == 0 || len(event.Calls) > cursor.remaining {
				return workflowEvent{}, fmt.Errorf("Rexy workflow cannot execute the proposed tool batch")
			}
			if err := requireWorkflowOffers(turn.Tools, event.Calls); err != nil {
				return workflowEvent{}, err
			}
			if journal != nil {
				if err := journal.begin(ctx, index); err != nil {
					return workflowEvent{}, err
				}
			}
			calls := cursor.history.bindCalls(event.Calls)
			if err := completeWorkflowBatch(ctx, &cursor.history, calls, tool); err != nil {
				return workflowEvent{}, err
			}
			cursor.remaining -= len(calls)
			cursor.nextTurn = index + 1
			if journal != nil {
				if err := journal.complete(ctx, index, cursor); err != nil {
					return workflowEvent{}, err
				}
			}
		default:
			return workflowEvent{}, fmt.Errorf("invalid terminal Rexy workflow event")
		}
	}
	return workflowEvent{}, fmt.Errorf("Rexy workflow did not finish in %d turns", workflowMaxTurns)
}

func requireWorkflowOffers(offers []workflowTool, proposals []workflowProposal) error {
	for _, proposal := range proposals {
		if !slices.ContainsFunc(offers, func(offer workflowTool) bool { return offer.Name == proposal.Name }) {
			return fmt.Errorf("Rexy workflow proposed a tool the host did not offer")
		}
	}
	return nil
}

func completeWorkflowBatch(ctx context.Context, history *workflowHistory, calls []workflowCall, run workflowToolRunner) error {
	results := make([]workflowCallResult, 0, len(calls))
	for _, call := range calls {
		if err := ctx.Err(); err != nil {
			return err
		}
		text, truncated, err := run(ctx, call)
		if err != nil {
			return err
		}
		results = append(results, workflowCallResult{Call: call, Text: text, Truncated: truncated})
	}
	return history.appendCompleted(len(calls), results)
}
