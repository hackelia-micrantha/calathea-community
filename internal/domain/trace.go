package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// TraceReference names a versioned input or output. IDs are scoped by kind.
type TraceReference struct {
	Kind, ID string
}

// TraceMetadata describes the original operation. Replay results belong to
// separate operations. A legacy trace has no metadata and is never complete.
type TraceMetadata struct {
	Type                       string
	PlanningHorizon            string
	Portfolio                  PortfolioID
	Requester                  ActorID
	Parent                     OperationID
	Started, Completed         time.Time
	Semantic, Schema, Ordering string
	ReplayClass                string
	Inputs                     []TraceReference
	Output                     TraceReference
}

func (t OperationTrace) Metadata() (TraceMetadata, bool) {
	if t.metadata == nil {
		return TraceMetadata{}, false
	}
	m := *t.metadata
	m.Inputs = slices.Clone(m.Inputs)
	return m, true
}

// NewCompleteTrace validates common structure. The operation owner supplies
// canonical references and validates their meaning against the source records.
func NewCompleteTrace(id OperationID, m TraceMetadata, entries []TraceEntry) (OperationTrace, error) {
	if m.Started.IsZero() || m.Completed.IsZero() || m.Completed.Before(m.Started) || m.Parent == id ||
		len(m.Inputs) == 0 || len(entries) == 0 || (m.ReplayClass != "deterministic" && m.ReplayClass != "nondeterministic") {
		return OperationTrace{}, fmt.Errorf("invalid operation scope, timing or replay class")
	}
	for _, field := range []string{m.Type, string(m.Portfolio), m.Semantic, m.Schema, m.Ordering, m.Output.Kind, m.Output.ID} {
		if strings.TrimSpace(field) == "" {
			return OperationTrace{}, fmt.Errorf("incomplete trace metadata")
		}
	}
	if (m.Parent != "" && strings.TrimSpace(string(m.Parent)) == "") || (m.Requester != "" && strings.TrimSpace(string(m.Requester)) == "") {
		return OperationTrace{}, fmt.Errorf("blank trace identity")
	}
	seen := make(map[TraceReference]bool)
	for _, ref := range m.Inputs {
		if strings.TrimSpace(ref.Kind) == "" || strings.TrimSpace(ref.ID) == "" || ref == m.Output || seen[ref] {
			return OperationTrace{}, fmt.Errorf("invalid or duplicate trace input %v", ref)
		}
		seen[ref] = true
	}
	for _, entry := range entries {
		if entry.Code() == "" {
			return OperationTrace{}, fmt.Errorf("empty trace entry")
		}
	}
	t, err := NewOperationTrace(id, entries)
	if err != nil {
		return OperationTrace{}, err
	}
	m.Inputs = slices.Clone(m.Inputs)
	t.metadata = &m
	return t, nil
}

// OrientationDetail is value-only machine data on a shared trace entry.
// The entry code distinguishes rank, factor and proposed-set records.
type OrientationDetail struct {
	Evaluation                  EvaluationVersionID
	Base, Multiplier, Effective string
	Confidence                  uint16
	EvidenceAsOf                time.Time
	RiskReduction, Effort       AxisScore
	Starvation                  string
	LastActive                  time.Time
	PriorRun                    OrientationRunID
	PriorDisposition            OrientationDispositionID
	Predecessor                 ProjectID
	Decisive                    string
	Queue                       Placement
	Before, Proposed, Limit     int
}

func (e TraceEntry) WithOrientation(detail OrientationDetail) TraceEntry {
	e.detail = detail
	return e
}
func (e TraceEntry) Orientation() OrientationDetail { return e.detail }
