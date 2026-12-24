// Package orientation derives deterministic candidates from exact records.
// It composes existing policy decisions once and never evaluates policy truth.
package orientation

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
	"github.com/hackelia-micrantha/calathea-community/internal/policy"
)

// Context fixes the snapshot instant. Completion time cannot extend this cutoff.
type Context struct {
	Portfolio                  domain.PortfolioID
	Operation                  domain.OperationID
	AsOf                       time.Time
	Horizon                    string
	PolicySet                  domain.PolicySetVersion
	Semantic, Schema, Ordering string
	Requester                  domain.ActorID
	Parent                     domain.OperationID
}

type Input struct {
	Project    domain.Project
	Version    domain.ProjectVersion
	Lifecycle  domain.LifecycleDecision
	Evaluation *domain.EvaluationVersion // nil explicitly means no accepted evaluation
	Decisions  []domain.PolicyDecision
}

type Diagnostic struct {
	Code, Message string
	Project       domain.ProjectID
	Lifecycle     domain.LifecycleDecisionID
	Evaluation    domain.EvaluationVersionID
	Decision      domain.PolicyDecisionID
}

// Subject is returned by value. All slices are private or defensive copies.
type Subject struct {
	project     domain.Project
	version     domain.ProjectVersion
	lifecycle   domain.LifecycleDecision
	evaluation  domain.EvaluationVersion
	composition policy.Composition
	diagnostics []Diagnostic
	evidence    []domain.EvidenceReferenceID
	eligible    bool
}

func (s Subject) Project() domain.Project             { return s.project }
func (s Subject) Version() domain.ProjectVersion      { return s.version }
func (s Subject) Lifecycle() domain.LifecycleDecision { return s.lifecycle }
func (s Subject) Evaluation() (domain.EvaluationVersion, bool) {
	return s.evaluation, s.evaluation.ID() != ""
}
func (s Subject) Composition() policy.Composition           { return s.composition }
func (s Subject) Diagnostics() []Diagnostic                 { return slices.Clone(s.diagnostics) }
func (s Subject) EvidenceIDs() []domain.EvidenceReferenceID { return slices.Clone(s.evidence) }
func (s Subject) Eligible() bool                            { return s.eligible }

type Snapshot struct {
	context         Context
	subjects        []Subject
	maxNow, maxNext int
}

func (s Snapshot) Context() Context      { return s.context }
func (s Snapshot) Considered() []Subject { return slices.Clone(s.subjects) }
func (s Snapshot) Bounds() (int, int)    { return s.maxNow, s.maxNext }
func (s Snapshot) Candidates() []Subject {
	var result []Subject
	for _, sub := range s.subjects {
		if sub.eligible {
			result = append(result, sub)
		}
	}
	return result
}

type InputError struct {
	// Failed composition retains diagnostics only, never an eligible snapshot.
	Failed policy.Composition
	Diagnostic
	Cause error
}

func (e *InputError) Error() string {
	return fmt.Sprintf("%s: project %q decision %q: %s", e.Code, e.Project, e.Decision, e.Message)
}
func (e *InputError) Unwrap() error { return e.Cause }

// Derive returns candidates in canonical project identity order, never score order.
func Derive(ctx Context, inputs []Input) (Snapshot, error) {
	if ctx.Semantic != "1" || ctx.Schema != "1" || ctx.Ordering != OrderingV1 || ctx.AsOf.IsZero() ||
		strings.TrimSpace(string(ctx.Portfolio)) == "" || strings.TrimSpace(string(ctx.Operation)) == "" ||
		strings.TrimSpace(ctx.Horizon) == "" || ctx.Parent == ctx.Operation || ctx.PolicySet.CreatedAt().After(ctx.AsOf) {
		return Snapshot{}, fmt.Errorf("invalid orientation context or unsupported version")
	}
	if err := policy.ValidateForActivation(ctx.PolicySet); err != nil {
		return Snapshot{}, err
	}
	out := Snapshot{context: ctx}
	for _, instance := range ctx.PolicySet.Instances() {
		switch instance.PolicyID() {
		case policy.PolicyCapacityNow:
			out.maxNow, _ = instance.Parameters().Maximum()
		case policy.PolicyCapacityNext:
			out.maxNext, _ = instance.Parameters().Maximum()
		}
	}
	ordered := slices.Clone(inputs)
	slices.SortFunc(ordered, func(a, b Input) int { return cmp.Compare(a.Project.ID(), b.Project.ID()) })
	seen := make(map[domain.TraceReference]bool)
	for _, in := range ordered {
		sub, err := deriveSubject(ctx, in)
		if err != nil {
			return Snapshot{}, err
		}
		for _, ref := range sub.references() {
			if seen[ref] {
				return Snapshot{}, sub.failure("", fmt.Errorf("duplicate %s %q", ref.Kind, ref.ID))
			}
			seen[ref] = true
		}
		out.subjects = append(out.subjects, sub)
	}
	return out, nil
}

func (s Subject) diagnostic(code, msg string, id domain.PolicyDecisionID) Diagnostic {
	return Diagnostic{Code: code, Message: msg, Project: s.project.ID(), Lifecycle: s.lifecycle.ID(), Evaluation: s.evaluation.ID(), Decision: id}
}
func (s Subject) failure(id domain.PolicyDecisionID, err error) error {
	return &InputError{Diagnostic: s.diagnostic("invalid_input", err.Error(), id), Cause: err}
}
func (s Subject) references() []domain.TraceReference {
	refs := []domain.TraceReference{
		{Kind: "project", ID: string(s.project.ID())},
		{Kind: "project_version", ID: string(s.version.ID())},
		{Kind: "lifecycle_decision", ID: string(s.lifecycle.ID())},
	}
	if s.evaluation.ID() != "" {
		refs = append(refs, domain.TraceReference{Kind: "evaluation_version", ID: string(s.evaluation.ID())})
	}
	for _, step := range s.composition.Steps() {
		refs = append(refs, domain.TraceReference{Kind: "policy_decision", ID: string(step.DecisionID)})
	}
	return refs
}

func deriveSubject(ctx Context, in Input) (Subject, error) {
	s := Subject{project: in.Project, version: in.Version, lifecycle: in.Lifecycle}
	if in.Evaluation != nil {
		s.evaluation = *in.Evaluation
	}
	id := s.project.ID()
	life := s.lifecycle
	if id == "" || s.project.PortfolioID() != ctx.Portfolio || s.version.ProjectID() != id || s.version.CreatedAt().After(ctx.AsOf) ||
		life.ProjectID() != id || life.DecidedAt().After(ctx.AsOf) || !life.RequestedState().Valid() {
		return Subject{}, s.failure("", fmt.Errorf("inconsistent membership, version or lifecycle snapshot"))
	}
	if v := life.ProjectVersionID(); v != nil && (*v != s.version.ID() || life.DecidedAt().Before(s.version.CreatedAt())) {
		return Subject{}, s.failure("", fmt.Errorf("lifecycle version mismatch"))
	}
	if e := in.Evaluation; e != nil {
		if e.ProjectID() != id || e.ProjectVersionID() != s.version.ID() || e.EvaluatedAt().Before(s.version.CreatedAt()) || e.AcceptedAt().After(ctx.AsOf) || e.PlanningHorizon() != ctx.Horizon {
			return Subject{}, s.failure("", fmt.Errorf("evaluation does not match project snapshot, time or horizon"))
		}
		s.evidence = e.EvidenceIDs()
	}
	subject, err := domain.NewProjectPolicySubject(id)
	if err != nil {
		return Subject{}, s.failure("", err)
	}
	for _, d := range in.Decisions {
		if err := s.checkInputs(ctx, d); err != nil {
			return Subject{}, s.failure(d.ID(), err)
		}
		s.evidence = append(s.evidence, d.EvidenceIDs()...)
	}
	slices.Sort(s.evidence)
	s.evidence = slices.Compact(s.evidence)
	s.composition, err = policy.ComposeBaseline(policy.ComposeBaselineRequest{
		PolicySet: ctx.PolicySet, OperationID: ctx.Operation, Subject: subject, Decisions: in.Decisions,
	})
	if err != nil {
		return Subject{}, s.failure("", err)
	}
	if err := s.classify(ctx.PolicySet); err != nil {
		return Subject{}, err
	}
	return s, nil
}

// Composition checks declared kinds and identities. Only this layer knows the
// actual records that those references must denote.
func (s Subject) checkInputs(ctx Context, d domain.PolicyDecision) error {
	if d.CreatedAt().After(ctx.AsOf) {
		return fmt.Errorf("decision postdates operation")
	}
	for _, ref := range d.InputReferences() {
		switch ref.Kind() {
		case domain.PolicyInputAcceptedEvaluation:
			if ref.Value() != string(s.evaluation.ID()) || s.evaluation.AcceptedAt().After(d.CreatedAt()) {
				return fmt.Errorf("wrong or unavailable evaluation version")
			}
		case domain.PolicyInputLifecycleState:
			if ref.Value() != string(s.lifecycle.RequestedState()) || s.lifecycle.DecidedAt().After(d.CreatedAt()) {
				return fmt.Errorf("wrong or unavailable lifecycle state")
			}
		case domain.PolicyInputAsOfTime:
			if ref.Value() != ctx.AsOf.UTC().Format(time.RFC3339Nano) {
				return fmt.Errorf("wrong as-of time")
			}
		default:
			return fmt.Errorf("unexpected project input %q", ref.Kind())
		}
	}
	for _, kind := range d.MissingInputs() {
		if kind != domain.PolicyInputAcceptedEvaluation || s.evaluation.ID() != "" {
			return fmt.Errorf("incorrectly missing %q", kind)
		}
	}
	return nil
}

func eligibleState(state domain.LifecycleState, set domain.PolicySetVersion) bool {
	switch state {
	case domain.LifecycleApproved, domain.LifecycleActive, domain.LifecyclePaused:
		return true
	case domain.LifecycleProposed:
		for _, p := range set.Instances() {
			if p.PolicyID() == policy.PolicyLifecycleEligibility {
				allow, _ := p.Parameters().AllowProposed()
				return allow
			}
		}
	}
	return false
}

func (s *Subject) classify(set domain.PolicySetVersion) error {
	add := func(code, msg string, id domain.PolicyDecisionID) {
		s.diagnostics = append(s.diagnostics, s.diagnostic(code, msg, id))
	}
	if !eligibleState(s.lifecycle.RequestedState(), set) {
		add("lifecycle_excluded", "Lifecycle does not permit active orientation.", "")
	}
	if s.evaluation.ID() == "" {
		add("missing_evaluation", "No accepted evaluation at the snapshot time.", "")
	}
	blocked := len(s.diagnostics) > 0
	for _, step := range s.composition.Steps() {
		switch step.Result {
		case domain.PolicyDecisionDeny:
			add("policy_denied", "A hard policy denied this subject.", step.DecisionID)
		case domain.PolicyDecisionIndeterminate:
			add(step.Interpretation, "Required policy input is unavailable.", step.DecisionID)
		case domain.PolicyDecisionRequireReview:
			add("review_required", "Review is required before acceptance.", step.DecisionID)
		}
	}
	switch s.composition.Outcome() {
	case policy.CompositionFailed:
		for _, diag := range s.diagnostics {
			if diag.Code == "missing_input_fail_operation" {
				return &InputError{Diagnostic: diag, Failed: s.composition}
			}
		}
		return s.failure("", fmt.Errorf("policy composition failed"))
	case policy.CompositionDenied, policy.CompositionExcluded:
		blocked = true
	case policy.CompositionAllowed, policy.CompositionReviewNeeded: // Review remains visible and never grants authority.
	default:
		return s.failure("", fmt.Errorf("no applicable policy outcome"))
	}
	s.eligible = !blocked
	if blocked {
		add("candidate_skipped", "A prerequisite for candidate selection failed.", "")
	}
	return nil
}
