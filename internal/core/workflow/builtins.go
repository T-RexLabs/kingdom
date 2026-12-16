package workflow

import "strings"

// DefaultWorkflowID is the bundled work order workflow. Runs with reviews or
// validations switched off use a variant derived from it by GateVariants.
const DefaultWorkflowID = "work-order-v1"

// BuiltInWorkflowID names the bundled workflow variant with the chosen gates.
func BuiltInWorkflowID(reviews, validations bool) string {
	return gateVariantID(DefaultWorkflowID, reviews, validations)
}

// gateVariantID inserts the variant's name before the version suffix that
// every workflow ID ends with, as in work-order-without-review-v1.
func gateVariantID(baseID string, reviews, validations bool) string {
	var suffix string
	switch {
	case !reviews && !validations:
		suffix = "-without-review-validation"
	case !reviews:
		suffix = "-without-review"
	case !validations:
		suffix = "-without-validation"
	default:
		return baseID
	}
	name, version := baseID, ""
	if index := strings.LastIndex(baseID, "-v"); index > 0 {
		name, version = baseID[:index], baseID[index:]
	}
	return name + suffix + version
}

// GateVariants derives from base the variants without its review gates,
// without its validation gates, and without both. Base itself is not included.
func GateVariants(base Definition) []Definition {
	variants := make([]Definition, 0, 3)
	for _, gates := range []struct{ reviews, validations bool }{{false, true}, {true, false}, {false, false}} {
		var removed []string
		var names []string
		if !gates.reviews {
			removed = append(removed, NodeClassExecutionReview)
			names = append(names, "Review")
		}
		if !gates.validations {
			removed = append(removed, NodeClassValidationGates)
			names = append(names, "Validation")
		}
		variant := WithoutNodeClasses(base, removed...)
		variant.WorkflowID = gateVariantID(base.WorkflowID, gates.reviews, gates.validations)
		if base.Name != "" {
			variant.Name = base.Name + " Without " + strings.Join(names, " or ")
		}
		variants = append(variants, variant)
	}
	return variants
}

// WithoutNodeClasses returns definition without its nodes of the given
// classes. Each removed node's predecessors lead straight to its successors,
// on the predecessor's edge condition, and the round limit of a removed gate
// class is dropped.
func WithoutNodeClasses(definition Definition, nodeClasses ...string) Definition {
	remove := make(map[string]bool, len(nodeClasses))
	for _, nodeClass := range nodeClasses {
		remove[nodeClass] = true
	}
	result := Definition{
		Version:    definition.Version,
		WorkflowID: definition.WorkflowID,
		Name:       definition.Name,
		Metadata:   definition.Metadata,
	}
	var removedNodeIDs []string
	for _, node := range definition.Nodes {
		if remove[ResolveNodeClass(node.NodeID, node.NodeClass)] {
			removedNodeIDs = append(removedNodeIDs, node.NodeID)
			continue
		}
		result.Nodes = append(result.Nodes, node)
	}
	edges := append([]Edge(nil), definition.Edges...)
	for _, nodeID := range removedNodeIDs {
		edges = bypassNode(edges, nodeID)
	}
	seen := make(map[Edge]bool, len(edges))
	for _, edge := range edges {
		if !seen[edge] {
			seen[edge] = true
			result.Edges = append(result.Edges, edge)
		}
	}
	if remove[NodeClassExecutionReview] {
		result.Metadata.MaxExecutionReviewCycles = nil
	}
	if remove[NodeClassValidationGates] {
		result.Metadata.MaxValidationReworkCycles = nil
	}
	return result
}

func bypassNode(edges []Edge, nodeID string) []Edge {
	var incoming, outgoing, kept []Edge
	for _, edge := range edges {
		switch {
		case edge.To == nodeID:
			incoming = append(incoming, edge)
		case edge.From == nodeID:
			outgoing = append(outgoing, edge)
		default:
			kept = append(kept, edge)
		}
	}
	for _, in := range incoming {
		for _, out := range outgoing {
			kept = append(kept, Edge{From: in.From, To: out.To, On: in.On})
		}
	}
	return kept
}
