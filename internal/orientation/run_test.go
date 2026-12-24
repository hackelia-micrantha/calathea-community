package orientation

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
	"github.com/hackelia-micrantha/calathea-community/internal/policy"
)

func must[T any](x T, err error) T {
	if err != nil {
		panic(err)
	}
	return x
}

func fixtureContext() Context { return boundedContext(1, 1) }
func boundedContext(now, next int) Context {
	return configuredContext(now, next, false, domain.PolicyMissingInputExcludeSubject)
}
func configuredContext(now, next int, allowProposed bool, missing domain.PolicyMissingInputBehavior) Context {
	at := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	var instances []domain.PolicyInstance
	add := func(id domain.PolicyID, evaluator domain.PolicyEvaluatorType, params domain.PolicyParameters, inputs ...domain.PolicyInputKind) {
		p := domain.PolicyInstanceInput{
			ID: domain.PolicyInstanceID(id), PolicyID: id, EvaluatorType: evaluator, EvaluatorVersion: policy.EvaluatorSemanticVersionV1,
			Phase: domain.PolicyPhaseCandidateEligibility, EffectClass: domain.PolicyEffectHard, SubjectType: domain.PolicySubjectProject,
			RequiredInputs: inputs, MissingInputBehavior: domain.PolicyMissingInputExcludeSubject,
			Priority: len(instances) + 1, Exceptionability: domain.PolicyNotExceptionable, Parameters: params, Rationale: "synthetic orientation case",
		}
		switch id {
		case policy.PolicyRequiredEvaluation:
			p.MissingInputBehavior = missing
		case policy.PolicyCapacityNow, policy.PolicyCapacityNext:
			p.Phase = domain.PolicyPhaseSetConstraints
			p.SubjectType = domain.PolicySubjectPlacementSet
			p.MissingInputBehavior = domain.PolicyMissingInputFailOperation
		case policy.PolicyConfidence, policy.PolicyFreshness:
			p.Phase = domain.PolicyPhaseCandidateAdjustment
			p.EffectClass = domain.PolicyEffectReviewRequired
			p.MissingInputBehavior = domain.PolicyMissingInputRequireReview
		}
		instances = append(instances, must(domain.NewPolicyInstance(p)))
	}
	add(policy.PolicyLifecycleEligibility, domain.PolicyEvaluatorLifecycleEligibility, domain.NewLifecycleEligibilityParameters(allowProposed), domain.PolicyInputLifecycleState)
	add(policy.PolicyRequiredEvaluation, domain.PolicyEvaluatorRequiredEvaluation, domain.NewNoPolicyParameters(), domain.PolicyInputAcceptedEvaluation)
	add(policy.PolicyCapacityNow, domain.PolicyEvaluatorCapacityLimit, must(domain.NewCapacityLimitParameters(domain.PlacementNow, now)), domain.PolicyInputSelectedCount)
	add(policy.PolicyCapacityNext, domain.PolicyEvaluatorCapacityLimit, must(domain.NewCapacityLimitParameters(domain.PlacementNext, next)), domain.PolicyInputSelectedCount)
	add(policy.PolicyConfidence, domain.PolicyEvaluatorConfidenceGate, must(domain.NewConfidenceGateParameters(4000)), domain.PolicyInputAcceptedEvaluation)
	add(policy.PolicyFreshness, domain.PolicyEvaluatorFreshnessRule, must(domain.NewFreshnessRuleParameters(90)), domain.PolicyInputAcceptedEvaluation, domain.PolicyInputAsOfTime)
	return Context{Portfolio: "portfolio", Operation: "operation", AsOf: at, Horizon: "quarter",
		PolicySet: must(domain.NewPolicySetVersion("set-v1", "set", at, instances...)), Semantic: "1", Schema: "1", Ordering: "1", Parent: "parent", Requester: "actor"}
}

func evaluation(ctx Context, in Input, id domain.EvaluationVersionID, confidence int, accepted time.Time) *domain.EvaluationVersion {
	return scoredEvaluation(ctx, in, id, confidence, accepted, ctx.AsOf, 3, 3, 3)
}
func scoredEvaluation(ctx Context, in Input, id domain.EvaluationVersionID, confidence int, accepted, fresh time.Time, impact, effort, risk int) *domain.EvaluationVersion {
	axis := func(n int) domain.AxisAssessment { return must(domain.NewAxisAssessment(n, "synthetic")) }
	e := must(domain.NewEvaluationVersion(domain.EvaluationVersionInput{
		ID: id, Evaluation: must(domain.NewEvaluation(domain.EvaluationID(in.Project.ID()), in.Project.ID())), ProjectVersion: in.Version,
		EvaluatedAt: ctx.AsOf, PlanningHorizon: ctx.Horizon, Freshness: must(domain.NewFreshnessMetadata(fresh)),
		Axes:       must(domain.NewEvaluationAxes(axis(impact), axis(effort), axis(risk), axis(1), axis(3), nil)),
		Confidence: must(domain.NewConfidence(confidence, "synthetic")), Derivation: domain.EvaluationDerivationAuthored,
		EvidenceIDs: []domain.EvidenceReferenceID{"ref-b", "ref-a"}, SemanticVersion: domain.EvaluationSemanticVersionV1,
		FormulaSemanticVersion: domain.BaseScoreFormulaSemanticVersionV1, AcceptedBy: must(domain.NewMaintainerActor("actor")), AcceptedAt: accepted,
	}))
	return &e
}

func input(ctx Context, id domain.ProjectID) Input {
	in := Input{Project: must(domain.NewProject(id, ctx.Portfolio)), Version: must(domain.NewProjectVersion(domain.ProjectVersionID(id), id, "Synthetic", ctx.AsOf, nil))}
	in.Lifecycle = must(domain.NewApprovedBootstrapLifecycleDecision(domain.LifecycleDecisionID(id), id, in.Version, must(domain.NewMaintainerActor("actor")), "bootstrap", ctx.AsOf, "approved", "bootstrap"))
	in.Evaluation = evaluation(ctx, in, domain.EvaluationVersionID(id), 9000, ctx.AsOf)
	in.Decisions = decisions(ctx, in, ctx.AsOf)
	return in
}

func decisions(ctx Context, in Input, created time.Time) []domain.PolicyDecision {
	var ds []domain.PolicyDecision
	state := in.Lifecycle.RequestedState()
	for _, instance := range ctx.PolicySet.Instances() {
		ds = append(ds, must(policy.Evaluate(policy.Request{
			DecisionID: domain.PolicyDecisionID(string(in.Project.ID()) + "-" + string(instance.ID())),
			PolicySet:  ctx.PolicySet, InstanceID: instance.ID(), OperationID: ctx.Operation, CreatedAt: created,
			Context: policy.Context{Subject: must(domain.NewProjectPolicySubject(in.Project.ID())), LifecycleState: &state, Evaluation: in.Evaluation, AsOf: ctx.AsOf},
		})))
	}
	return ds
}

func TestSnapshotRejectsForeignOrFutureInputs(t *testing.T) {
	ctx := fixtureContext()
	other := input(ctx, "b")
	for name, mutate := range map[string]func(*Input){
		"lifecycle before version": func(x *Input) {
			x.Lifecycle = must(domain.NewApprovedBootstrapLifecycleDecision("life", "a", x.Version, must(domain.NewMaintainerActor("actor")), "bootstrap", ctx.AsOf.Add(-time.Second), "approved", "bootstrap"))
		},
		"evaluation before version": func(x *Input) {
			early := ctx
			early.AsOf = ctx.AsOf.Add(-time.Second)
			x.Evaluation = evaluation(early, *x, "a", 9000, ctx.AsOf)
		},
		"portfolio": func(x *Input) { x.Project = must(domain.NewProject("a", "other")) },
		"version":   func(x *Input) { x.Version = other.Version },
		"lifecycle": func(x *Input) { x.Lifecycle = other.Lifecycle },
		"state": func(x *Input) {
			x.Lifecycle = must(domain.NewRegistrationLifecycleDecision("life", "a", must(domain.NewMaintainerActor("actor")), "register", ctx.AsOf))
		},
		"evaluation":         func(x *Input) { x.Evaluation = other.Evaluation },
		"future acceptance":  func(x *Input) { x.Evaluation = evaluation(ctx, *x, "a", 9000, ctx.AsOf.Add(time.Second)) },
		"omitted evaluation": func(x *Input) { x.Evaluation = nil },
		"subject":            func(x *Input) { x.Decisions = other.Decisions },
		"operation":          func(x *Input) { c := ctx; c.Operation = "other"; x.Decisions = decisions(c, *x, ctx.AsOf) },
		"policy set": func(x *Input) {
			c := ctx
			c.PolicySet = must(domain.NewPolicySetVersion("other", "set", ctx.AsOf, ctx.PolicySet.Instances()...))
			x.Decisions = decisions(c, *x, ctx.AsOf)
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := input(ctx, "a")
			mutate(&x)
			if _, err := Derive(ctx, []Input{x}); err == nil {
				t.Fatal("accepted invalid subject")
			}
		})
	}
}

func TestDecisionMustMatchExactSnapshot(t *testing.T) {
	ctx := fixtureContext()
	for _, name := range []string{"other evaluation version", "future decision"} {
		t.Run(name, func(t *testing.T) {
			x := input(ctx, "a")
			changed := x
			at := ctx.AsOf
			if name == "future decision" {
				at = at.Add(time.Hour)
			} else {
				changed.Evaluation = evaluation(ctx, x, "other", 9000, ctx.AsOf)
			}
			foreign := decisions(ctx, changed, at)
			for i, d := range foreign {
				if d.PolicyID() == policy.PolicyConfidence {
					x.Decisions[i] = d
				}
			}
			_, err := Derive(ctx, []Input{x})
			var invalid *InputError
			if !errors.As(err, &invalid) || invalid.Code != "invalid_input" || invalid.Project != "a" || invalid.Decision == "" {
				t.Fatalf("expected attributed rejection, got %v", err)
			}
		})
	}
}

func TestTerminalAndReviewDiagnostics(t *testing.T) {
	c := fixtureContext()
	x := input(c, "a")
	x.Evaluation = nil
	x.Decisions = decisions(c, x, c.AsOf)
	snapshot := must(Derive(c, []Input{x}))
	run := must(buildRun("run", snapshot, nil, c.AsOf, selectionTrace{}))
	if len(snapshot.Candidates()) != 0 || snapshot.Considered()[0].Diagnostics()[0].Code != "missing_evaluation" {
		t.Fatal("missing evaluation not retained")
	}
	entries := run.Trace().Entries()
	if entries[len(entries)-1].Code() != "no_eligible_candidates" {
		t.Fatal("empty set not explained")
	}
	if _, err := buildRun("run", snapshot, []domain.PlacementRecommendation{must(domain.NewPlacementRecommendation("a", domain.PlacementNow))}, c.AsOf, selectionTrace{}); err == nil {
		t.Fatal("placed excluded project")
	}
	x = input(c, "a")
	x.Evaluation = evaluation(c, x, "weak", 100, c.AsOf)
	x.Decisions = decisions(c, x, c.AsOf)
	snapshot = must(Derive(c, []Input{x}))
	review := snapshot.Candidates()[0].Diagnostics()[0]
	if review.Code != "review_required" || review.Decision == "" {
		t.Fatal("lost review")
	}
	x.Lifecycle = must(domain.NewRegistrationLifecycleDecision("candidate", "a", must(domain.NewMaintainerActor("actor")), "register", c.AsOf))
	x.Decisions = decisions(c, x, c.AsOf)
	denied := must(Derive(c, []Input{x})).Considered()[0]
	if denied.Eligible() || !slices.ContainsFunc(denied.Diagnostics(), func(d Diagnostic) bool { return d.Code == "policy_denied" && d.Decision != "" }) {
		t.Fatal("missing denial identity")
	}
}

func TestRunInvariants(t *testing.T) {
	ctx := fixtureContext()
	a, b := input(ctx, "a"), input(ctx, "b")
	if _, err := Derive(ctx, []Input{a, a}); err == nil {
		t.Fatal("duplicate project")
	}
	for _, field := range []string{"semantic", "schema", "ordering"} {
		c := ctx
		switch field {
		case "semantic":
			c.Semantic = "2"
		case "schema":
			c.Schema = "2"
		case "ordering":
			c.Ordering = "2"
		}
		if _, err := Derive(c, []Input{a}); err == nil {
			t.Fatal(field)
		}
	}
	for _, state := range []domain.LifecycleState{domain.LifecycleCandidate, domain.LifecycleCompleted, domain.LifecycleCancelled, domain.LifecycleArchived, domain.LifecycleProposed} {
		if eligibleState(state, ctx.PolicySet) {
			t.Fatalf("eligible %s", state)
		}
	}
	snap := must(Derive(ctx, []Input{b, a}))
	place := func(id domain.ProjectID, p domain.Placement) domain.PlacementRecommendation {
		return must(domain.NewPlacementRecommendation(id, p))
	}
	now, next := place("a", domain.PlacementNow), place("b", domain.PlacementNext)
	for _, bad := range [][]domain.PlacementRecommendation{
		{now}, {now, now}, {now, place("x", domain.PlacementLater)}, {now, place("b", domain.PlacementKill)},
		{now, place("b", domain.PlacementNow)}, {place("a", domain.PlacementNext), next},
	} {
		if _, err := buildRun("run", snap, bad, ctx.AsOf, selectionTrace{}); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	placements := []domain.PlacementRecommendation{now, next}
	r := must(buildRun("run", snap, placements, ctx.AsOf, selectionTrace{}))
	slices.Reverse(a.Decisions)
	again := must(buildRun("run", must(Derive(ctx, []Input{a, b})), placements, ctx.AsOf, selectionTrace{}))
	if err := r.ValidateTrace(again.Trace()); err != nil {
		t.Fatal(err)
	}
	placements[0] = next
	r.Recommendations()[0] = next
	snap.Considered()[0] = Subject{}
	snap.Considered()[0].EvidenceIDs()[0] = "changed"
	a.Decisions[0] = domain.PolicyDecision{}
	*a.Evaluation = domain.EvaluationVersion{}
	s := r.Snapshot().Considered()[0]
	e, ok := s.Evaluation()
	if r.Recommendations()[0] != now || s.Project().ID() != "a" || !ok || e.ID() != "a" || s.EvidenceIDs()[0] != "ref-a" {
		t.Fatal("mutable run")
	}
}

func TestTraceValidation(t *testing.T) {
	c := fixtureContext()
	x := input(c, "a")
	run := must(buildRun("run", must(Derive(c, []Input{x})), []domain.PlacementRecommendation{must(domain.NewPlacementRecommendation("a", domain.PlacementLater))}, c.AsOf, selectionTrace{}))
	trace := run.Trace()
	m, ok := trace.Metadata()
	if !ok || m.ReplayClass != "deterministic" || m.Output.ID != "run" {
		t.Fatal("incomplete trace")
	}
	entries := trace.Entries()
	legacy := must(domain.NewOperationTrace(c.Operation, entries))
	wrong := must(domain.NewCompleteTrace("wrong", m, entries))
	m.Inputs = m.Inputs[1:]
	missing := must(domain.NewCompleteTrace(c.Operation, m, entries))
	m.Inputs[0].ID = "changed"
	entries[0] = domain.TraceEntry{}
	for _, bad := range []domain.OperationTrace{legacy, wrong, missing} {
		if err := run.ValidateTrace(bad); err == nil || !strings.Contains(err.Error(), "trace") {
			t.Fatal("accepted foreign trace")
		}
	}
	if err := run.ValidateTrace(trace); err != nil {
		t.Fatal(err)
	}
	fresh, _ := trace.Metadata()
	if fresh.Inputs[1].ID == "changed" || trace.Entries()[0].Code() == "" {
		t.Fatal("mutable trace")
	}
}

func TestTraceBindsHorizonWithoutEvaluations(t *testing.T) {
	c := fixtureContext()
	first := must(buildRun("run", must(Derive(c, nil)), nil, c.AsOf, selectionTrace{}))
	c.Horizon = "year"
	second := must(buildRun("run", must(Derive(c, nil)), nil, c.AsOf, selectionTrace{}))
	if first.ValidateTrace(second.Trace()) == nil {
		t.Fatal("accepted a different planning horizon")
	}
}
