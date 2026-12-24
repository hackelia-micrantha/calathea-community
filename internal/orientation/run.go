package orientation

import (
	"fmt"
	"slices"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
)

// OrientationRun retains the exact validated snapshot. The ranking owner
// supplies placements in meaningful queue order. We never sort by score here.
type OrientationRun struct {
	selection       selectionTrace
	snapshot        Snapshot
	id              domain.OrientationRunID
	recommendations []domain.PlacementRecommendation
	trace           domain.OperationTrace
}

func (r OrientationRun) ID() domain.OrientationRunID { return r.id }
func (r OrientationRun) Snapshot() Snapshot          { return r.snapshot }
func (r OrientationRun) Recommendations() []domain.PlacementRecommendation {
	return slices.Clone(r.recommendations)
}
func (r OrientationRun) Trace() domain.OperationTrace    { return r.trace }
func (r OrientationRun) OperationID() domain.OperationID { return r.snapshot.context.Operation }
func (r OrientationRun) PortfolioID() domain.PortfolioID { return r.snapshot.context.Portfolio }
func (r OrientationRun) PolicySetVersionID() domain.PolicySetVersionID {
	return r.snapshot.context.PolicySet.ID()
}
func (r OrientationRun) CreatedAt() time.Time   { return r.snapshot.context.AsOf }
func (r OrientationRun) CompletedAt() time.Time { m, _ := r.trace.Metadata(); return m.Completed }

// Only Select supplies placements and the corresponding selection evidence.
func buildRun(id domain.OrientationRunID, snapshot Snapshot, placements []domain.PlacementRecommendation, completed time.Time, selection selectionTrace) (OrientationRun, error) {
	if snapshot.context.Operation == "" {
		return OrientationRun{}, fmt.Errorf("uninitialized snapshot")
	}
	remaining := make(map[domain.ProjectID]bool)
	for _, sub := range snapshot.subjects {
		if sub.eligible {
			if sub.evaluation.ID() == "" || !eligibleState(sub.lifecycle.RequestedState(), snapshot.context.PolicySet) {
				return OrientationRun{}, fmt.Errorf("invalid candidate %q", sub.project.ID())
			}
			remaining[sub.project.ID()] = true
		}
	}
	now, next := 0, 0
	for _, rec := range placements {
		if !remaining[rec.ProjectID()] {
			return OrientationRun{}, fmt.Errorf("unknown, excluded or duplicate project %q", rec.ProjectID())
		}
		delete(remaining, rec.ProjectID())
		switch rec.Placement() {
		case domain.PlacementNow:
			now++
		case domain.PlacementNext:
			next++
		case domain.PlacementLater:
		case domain.PlacementKill:
			return OrientationRun{}, fmt.Errorf("no versioned kill marker supported in v1")
		default:
			return OrientationRun{}, fmt.Errorf("invalid placement")
		}
	}
	if len(remaining) != 0 || now > snapshot.maxNow || next > snapshot.maxNext {
		return OrientationRun{}, fmt.Errorf("incomplete placement or exceeded capacity")
	}
	r := OrientationRun{selection: selection, id: id, snapshot: snapshot, recommendations: slices.Clone(placements)}
	trace, err := r.buildTrace(completed)
	if err != nil {
		return OrientationRun{}, err
	}
	r.trace = trace
	return r, nil
}

func (r OrientationRun) buildTrace(completed time.Time) (domain.OperationTrace, error) {
	ctx := r.snapshot.context
	m := domain.TraceMetadata{
		Type: "orientation", PlanningHorizon: ctx.Horizon, Portfolio: ctx.Portfolio, Requester: ctx.Requester, Parent: ctx.Parent,
		Started: ctx.AsOf, Completed: completed, Semantic: ctx.Semantic, Schema: ctx.Schema, Ordering: ctx.Ordering,
		ReplayClass: "deterministic", Output: domain.TraceReference{Kind: "orientation_run", ID: string(r.id)},
		Inputs: []domain.TraceReference{{Kind: "policy_set_version", ID: string(ctx.PolicySet.ID())}},
	}
	var entries []domain.TraceEntry
	evidence := make(map[domain.EvidenceReferenceID]bool)
	for _, s := range r.snapshot.subjects {
		m.Inputs = append(m.Inputs, s.references()...)
		for _, id := range s.evidence {
			if !evidence[id] {
				m.Inputs = append(m.Inputs, domain.TraceReference{Kind: "evidence", ID: string(id)})
				evidence[id] = true
			}
		}
		blockers := s.composition.BlockingDecisionIDs()
		for _, step := range s.composition.Steps() {
			item, err := domain.NewSubjectTraceEntry(s.project.ID(), step.DecisionID, step.ReasonCode, step.Interpretation, nil)
			if err != nil {
				return domain.OperationTrace{}, err
			}
			var causes []domain.PolicyDecisionID
			if step.SuppressedByHardPolicy {
				causes = blockers
			}
			entries = append(entries, item.WithPolicy(step.TraceDetail(), causes))
		}
		for _, d := range s.diagnostics {
			var refs []domain.EvidenceReferenceID
			if d.Code == "candidate_skipped" {
				refs = s.evidence
			}
			item, err := domain.NewSubjectTraceEntry(d.Project, d.Decision, d.Code, d.Message, refs)
			if err != nil {
				return domain.OperationTrace{}, err
			}
			if d.Code == "candidate_skipped" {
				item = item.WithPolicy(domain.PolicyTraceDetail{Version: domain.PolicyTraceDetailV1, Status: "skipped"}, blockers)
			}
			entries = append(entries, item)
		}
		if s.eligible {
			item, err := domain.NewSubjectTraceEntry(s.project.ID(), "", "candidate", "Eligible for selection.", s.evidence)
			if err != nil {
				return domain.OperationTrace{}, err
			}
			entries = append(entries, item)
		}
	}
	m.Inputs = append(m.Inputs, r.selection.refs...)
	entries = append(entries, r.selection.entries...)
	if len(r.recommendations) == 0 {
		item, err := domain.NewTraceEntry("no_eligible_candidates", "No considered project is eligible.", nil)
		if err != nil {
			return domain.OperationTrace{}, err
		}
		entries = append(entries, item)
	}
	for _, rec := range r.recommendations {
		item, err := domain.NewSubjectTraceEntry(rec.ProjectID(), "", "placement_"+string(rec.Placement()), "Recommended placement.", nil)
		if err != nil {
			return domain.OperationTrace{}, err
		}
		entries = append(entries, item)
	}
	return domain.NewCompleteTrace(ctx.Operation, m, entries)
}

// ValidateTrace compares identity and ordered semantics for a retained trace.
// Wording changes to explanations do not change their machine meaning.
func (r OrientationRun) ValidateTrace(other domain.OperationTrace) error {
	got, complete := other.Metadata()
	want, valid := r.trace.Metadata()
	if !complete || !valid || other.OperationID() != r.OperationID() || got.PlanningHorizon != want.PlanningHorizon || got.Type != want.Type || got.Portfolio != want.Portfolio ||
		got.Parent != want.Parent || got.Requester != want.Requester || !got.Started.Equal(want.Started) || !got.Completed.Equal(want.Completed) ||
		got.Semantic != want.Semantic || got.Schema != want.Schema || got.Ordering != want.Ordering ||
		got.Output != want.Output || got.ReplayClass != want.ReplayClass || !slices.Equal(got.Inputs, want.Inputs) {
		return fmt.Errorf("trace scope or inputs differ from orientation run")
	}
	if !slices.EqualFunc(other.Entries(), r.trace.Entries(), func(a, b domain.TraceEntry) bool {
		return a.Policy() == b.Policy() && slices.Equal(a.BlockingDecisionIDs(), b.BlockingDecisionIDs()) && a.Orientation() == b.Orientation() && a.Code() == b.Code() && a.ProjectID() == b.ProjectID() && a.DecisionID() == b.DecisionID() && slices.Equal(a.EvidenceIDs(), b.EvidenceIDs())
	}) {
		return fmt.Errorf("trace entries differ from orientation run")
	}
	return nil
}
