package orientation

import (
	"fmt"
	"slices"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
	"github.com/hackelia-micrantha/calathea-community/internal/policy"
)

type selectionTrace struct {
	refs      []domain.TraceReference
	entries   []domain.TraceEntry
	decisions []domain.PolicyDecision
}

// SetDecisions returns all evaluated proposed-set records in canonical order.
func (r OrientationRun) SetDecisions() []domain.PolicyDecision {
	return slices.Clone(r.selection.decisions)
}

// Select constructs a complete run or returns the zero value on failure.
// Orders are identical for both queues. No v1 rule recommends kill.
func Select(id domain.OrientationRunID, s Snapshot, completed time.Time, starvation StarvationPolicy) (OrientationRun, error) {
	if s.context.Ordering != OrderingV1 {
		return OrientationRun{}, fmt.Errorf("unsupported ordering")
	}
	history, err := starvation.resolve(s, id)
	if err != nil {
		return OrientationRun{}, err
	}
	keys, err := rank(s, history.prior)
	if err != nil {
		return OrientationRun{}, err
	}
	trace := selectionTrace{refs: history.refs}
	config, err := domain.NewTraceEntry("ordering_v1", "Apply canonical ranking and bounded selection.", nil)
	if err != nil {
		return OrientationRun{}, err
	}
	trace.entries = append(trace.entries, config.WithOrientation(domain.OrientationDetail{Starvation: history.status}))
	var placements []domain.PlacementRecommendation
	now, next := 0, 0
	for i, k := range keys {
		if err := trace.recordRank(keys, i, history.status); err != nil {
			return OrientationRun{}, err
		}
		project := k.subject.project.ID()
		placement := domain.PlacementLater
		allowed, err := trace.propose(s, project, domain.PlacementNow, now, s.maxNow)
		if err != nil {
			return OrientationRun{}, err
		}
		if allowed {
			placement = domain.PlacementNow
			now++
		} else {
			allowed, err = trace.propose(s, project, domain.PlacementNext, next, s.maxNext)
			if err != nil {
				return OrientationRun{}, err
			}
			if allowed {
				placement = domain.PlacementNext
				next++
			}
		}
		rec, err := domain.NewPlacementRecommendation(project, placement)
		if err != nil {
			return OrientationRun{}, err
		}
		placements = append(placements, rec)
	}
	return buildRun(id, s, placements, completed, trace)
}

func (t *selectionTrace) recordRank(keys []rankKey, i int, status string) error {
	k := keys[i]
	sub := k.subject
	e := sub.evaluation
	detail := domain.OrientationDetail{
		Evaluation: e.ID(), Base: e.BaseScore().String(), Multiplier: sub.composition.ScoreMultiplier().String(), Effective: k.score.value.RatString(),
		Confidence: k.confidence, EvidenceAsOf: k.fresh, RiskReduction: k.risk, Effort: k.effort,
		Starvation: status, LastActive: k.prior.at, PriorRun: k.prior.run, PriorDisposition: k.prior.disposition,
	}
	if i > 0 {
		detail.Predecessor = keys[i-1].subject.project.ID()
		detail.Decisive = compare(keys[i-1], k).reason
	}
	for _, step := range sub.composition.Steps() {
		if step.ScoreMultiplierFactor == "" || step.SuppressedByHardPolicy {
			continue
		}
		entry, err := domain.NewSubjectTraceEntry(sub.project.ID(), step.DecisionID, "score_factor", "Apply composed score factor.", nil)
		if err != nil {
			return err
		}
		t.entries = append(t.entries, entry.WithOrientation(domain.OrientationDetail{Multiplier: step.ScoreMultiplierFactor}))
	}
	entry, err := domain.NewSubjectTraceEntry(sub.project.ID(), "", "rank", "Canonical ordering key.", nil)
	if err != nil {
		return err
	}
	t.entries = append(t.entries, entry.WithOrientation(detail))
	return nil
}

// In the current policy vocabulary the proposed count is the entire set
// input. Compose every instance, including explicit non-applicable records.
func (t *selectionTrace) propose(s Snapshot, project domain.ProjectID, queue domain.Placement, before, limit int) (bool, error) {
	ctx := s.context
	subject, err := domain.NewPlacementSetPolicySubject(queue)
	if err != nil {
		return false, err
	}
	count := before + 1
	req := policy.ComposeBaselineRequest{PolicySet: ctx.PolicySet, OperationID: ctx.Operation, Subject: subject}
	records := make(map[domain.PolicyDecisionID]domain.PolicyDecision)
	for _, instance := range ctx.PolicySet.Instances() {
		id := domain.PolicyDecisionID(fmt.Sprintf("selection/%q/%q/%q/%q", ctx.Operation, queue, project, instance.ID()))
		d, err := policy.Evaluate(policy.Request{DecisionID: id, PolicySet: ctx.PolicySet, InstanceID: instance.ID(), OperationID: ctx.Operation, CreatedAt: ctx.AsOf, Context: policy.Context{Subject: subject, SelectedCount: &count, AsOf: ctx.AsOf}})
		if err != nil {
			return false, err
		}
		records[id] = d
		req.Decisions = append(req.Decisions, d)
	}
	result, err := policy.ComposeBaseline(req)
	if err != nil {
		return false, err
	}
	switch result.Outcome() {
	case policy.CompositionAllowed, policy.CompositionDenied, policy.CompositionExcluded:
	default:
		return false, fmt.Errorf("unresolved %s set outcome %q", queue, result.Outcome())
	}
	for _, step := range result.Steps() {
		t.decisions = append(t.decisions, records[step.DecisionID])
		t.refs = append(t.refs, domain.TraceReference{Kind: "policy_decision", ID: string(step.DecisionID)})
		if step.Result == domain.PolicyDecisionNotApplicable {
			continue
		}
		entry, err := domain.NewSubjectTraceEntry(project, step.DecisionID, step.ReasonCode, step.Interpretation, nil)
		if err != nil {
			return false, err
		}
		t.entries = append(t.entries, entry.WithPolicy(step.TraceDetail(), nil).WithOrientation(domain.OrientationDetail{Queue: queue, Before: before, Proposed: count, Limit: limit}))
	}
	return result.Outcome() == policy.CompositionAllowed, nil
}
