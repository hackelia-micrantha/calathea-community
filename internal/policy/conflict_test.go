package policy

import (
	"errors"
	"slices"
	"testing"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
)

func TestActivationConflictIsNotRuntimeDenial(t *testing.T) {
	instances := baselineInstances(t)
	other := instances[2]
	capZero, err := domain.NewCapacityLimitParameters(domain.PlacementNow, 0)
	if err != nil {
		t.Fatal(err)
	}
	instances = append(instances, mustPolicyInstance(t, domain.PolicyInstanceInput{
		ID: "second-now", PolicyID: PolicyCapacityNow, EvaluatorType: other.EvaluatorType(), EvaluatorVersion: other.EvaluatorVersion(), Phase: other.Phase(), EffectClass: other.EffectClass(),
		SubjectType: other.SubjectType(), RequiredInputs: other.RequiredInputs(), MissingInputBehavior: other.MissingInputBehavior(), Priority: other.Priority(),
		Exceptionability: domain.PolicyNotExceptionable, Parameters: capZero, Rationale: "competing now limit",
	}))
	for range 2 {
		slices.Reverse(instances)
		set, err := domain.NewPolicySetVersion("conflict", "set", policyTestTime(), instances...)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ComposeBaseline(ComposeBaselineRequest{PolicySet: set})
		requireCompositionFailure(t, err, "invalid_policy_set")
		var conflict *ActivationFailure
		if !errors.As(err, &conflict) || conflict.Code != "configuration_conflict" || conflict.Set != set.ID() || conflict.Policy != PolicyCapacityNow || conflict.Instance != "second-now" || conflict.ConflictsWith != "capacity-now-default" {
			t.Fatalf("activation conflict: %+v", conflict)
		}
	}
}

func TestActivationProtectsInvariants(t *testing.T) {
	for _, original := range baselineInstances(t) {
		ins := baselineInstances(t)
		mode := domain.PolicyExceptionableWithReview
		if original.EffectClass() != domain.PolicyEffectHard {
			mode = domain.PolicyExceptionableWithConstraints
		}
		for i, x := range ins {
			if x.ID() != original.ID() {
				continue
			}
			ins[i] = mustPolicyInstance(t, domain.PolicyInstanceInput{ID: x.ID(), PolicyID: x.PolicyID(), EvaluatorType: x.EvaluatorType(), EvaluatorVersion: x.EvaluatorVersion(),
				Phase: x.Phase(), EffectClass: x.EffectClass(), SubjectType: x.SubjectType(), RequiredInputs: x.RequiredInputs(), MissingInputBehavior: x.MissingInputBehavior(),
				Priority: x.Priority(), Exceptionability: mode, Parameters: x.Parameters(), Rationale: x.Rationale()})
		}
		set, err := domain.NewPolicySetVersion("invalid", "set", policyTestTime(), ins...)
		if err != nil {
			t.Fatal(err)
		}
		var invalid *ActivationFailure
		if !errors.As(ValidateForActivation(set), &invalid) || invalid.Instance != original.ID() || invalid.Code != "invalid_policy_configuration" {
			t.Fatal(original.ID())
		}
		req := request(t, set, original.ID(), projectSubject(t))
		d, err := Evaluate(req)
		var failure *EvaluationFailure
		if d.ID() != "" || !errors.As(err, &failure) || failure.Code != "invalid_policy_configuration" || failure.Set != set.ID() || failure.Operation != req.OperationID || failure.Subject != req.Context.Subject || failure.Attempt != req.DecisionID {
			t.Fatalf("lost failed attempt: %+v", failure)
		}
	}
}

func TestFailedCompositionTraceV1(t *testing.T) {
	for _, tc := range []struct {
		factor   int
		proposed string
	}{{15000, "9/4"}, {6000, "9/25"}} {
		set := softPolicySet(t, 5000, 20000, tc.factor, tc.factor, 10000)
		req := projectRequest(t, set, domain.LifecycleApproved, 9000)
		var prior []CompositionStep
		for range 2 {
			slices.Reverse(req.Decisions)
			got, err := ComposeBaseline(req)
			var failure *CompositionFailure
			if got.Outcome() != "" || !errors.As(err, &failure) || failure.Code != "soft_effect_bounds" || failure.Set != set.ID() || failure.Subject != req.Subject || failure.Operation != req.OperationID || failure.Decision != "decision-score-multiplier-b" {
				t.Fatalf("bounds error: %+v", failure)
			}
			steps := failure.Steps()
			if len(steps) != len(req.Decisions) || prior != nil && !slices.Equal(prior, steps) {
				t.Fatal("incomplete or order-dependent trace")
			}
			prior = steps
			for _, s := range steps {
				if s.ScoreMultiplierEffectiveAfter != "" {
					t.Fatal("failed composition applied a factor")
				}
				switch s.InstanceID {
				case "score-multiplier-b":
					if s.Status() != "failed" || s.ScoreMultiplierProposedAfter != tc.proposed || s.FailureCode != failure.Code {
						t.Fatal(s)
					}
				case "score-multiplier-c":
					if s.Status() != "skipped" || s.SkippedBy != failure.Decision || s.ScoreMultiplierFactor != "1" || s.ScoreMultiplierProposedAfter != "" {
						t.Fatal(s)
					}
				default:
					if s.Status() != "evaluated" {
						t.Fatal(s)
					}
				}
			}
			failure.Steps()[0] = CompositionStep{}
			if !slices.Equal(failure.Steps(), steps) {
				t.Fatal("mutable failure trace")
			}
		}
	}
}

func TestDuplicateFailurePrecedesContentValidation(t *testing.T) {
	state := domain.LifecycleApproved
	req := baselineComposeFixture(t, projectSubject(t), &state, nil)
	duplicate := decisionInputFrom(req.Decisions[0])
	duplicate.OperationID = "foreign"
	d, err := domain.NewPolicyDecision(duplicate)
	if err != nil {
		t.Fatal(err)
	}
	req.Decisions[1] = d
	for range 2 {
		slices.Reverse(req.Decisions)
		_, err := ComposeBaseline(req)
		var failure *CompositionFailure
		if !errors.As(err, &failure) || failure.Code != "duplicate_decision" || failure.Decision != duplicate.ID || failure.Instance != duplicate.PolicyInstanceID {
			t.Fatalf("ambiguous decision: %+v", failure)
		}
	}
}
