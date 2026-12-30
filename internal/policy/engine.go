// Package policy owns deterministic built-in policy evaluation for Calathea.
//
// It depends only on domain contracts and the standard library. Persistence,
// network, provider, CLI, and external-governance concerns remain outside this package.
package policy

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
)

const EvaluatorSemanticVersionV1 = "1"

const (
	PolicyLifecycleEligibility domain.PolicyID = "orientation.lifecycle.eligibility"
	PolicyRequiredEvaluation   domain.PolicyID = "orientation.evaluation.required"
	PolicyCapacityNow          domain.PolicyID = "orientation.capacity.now"
	PolicyCapacityNext         domain.PolicyID = "orientation.capacity.next"
	PolicyConfidence           domain.PolicyID = "orientation.evaluation.confidence"
	PolicyFreshness            domain.PolicyID = "orientation.evaluation.freshness"
)

// EvaluationFailure is an operational evaluator failure. It is deliberately
// distinct from a valid PolicyDecision with result indeterminate.
type EvaluationFailure struct {
	Set        domain.PolicySetVersionID
	Operation  domain.OperationID
	Subject    domain.PolicySubject
	Attempt    domain.PolicyDecisionID
	PolicyID   domain.PolicyID
	InstanceID domain.PolicyInstanceID
	Code       string
	Err        error
}

func (e *EvaluationFailure) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("policy %q instance %q evaluation failed: %s", e.PolicyID, e.InstanceID, e.Code)
	}
	return fmt.Sprintf("policy %q instance %q evaluation failed: %s: %v", e.PolicyID, e.InstanceID, e.Code, e.Err)
}

func (e *EvaluationFailure) Unwrap() error { return e.Err }

// Context contains operation inputs required by the built-in UC-01 evaluators.
// Nil pointers represent unavailable input and therefore produce an indeterminate
// policy decision when the policy is applicable.
type Context struct {
	Subject        domain.PolicySubject
	LifecycleState *domain.LifecycleState
	Evaluation     *domain.EvaluationVersion
	SelectedCount  *int
	AsOf           time.Time
	EvidenceIDs    []domain.EvidenceReferenceID
}

// Request identifies one exact configured policy instance within an immutable
// policy-set version and supplies operation-owned decision identity/time.
type Request struct {
	DecisionID  domain.PolicyDecisionID
	PolicySet   domain.PolicySetVersion
	InstanceID  domain.PolicyInstanceID
	OperationID domain.OperationID
	CreatedAt   time.Time
	Context     Context
}

type baselineSpec struct {
	policyID       domain.PolicyID
	evaluator      domain.PolicyEvaluatorType
	phase          domain.PolicyPhase
	effectClass    domain.PolicyEffectClass
	subjectType    domain.PolicySubjectType
	requiredInputs []domain.PolicyInputKind
}

var baselineSpecs = map[domain.PolicyID]baselineSpec{
	PolicyLifecycleEligibility: {
		policyID:       PolicyLifecycleEligibility,
		evaluator:      domain.PolicyEvaluatorLifecycleEligibility,
		phase:          domain.PolicyPhaseCandidateEligibility,
		effectClass:    domain.PolicyEffectHard,
		subjectType:    domain.PolicySubjectProject,
		requiredInputs: []domain.PolicyInputKind{domain.PolicyInputLifecycleState},
	},
	PolicyRequiredEvaluation: {
		policyID:       PolicyRequiredEvaluation,
		evaluator:      domain.PolicyEvaluatorRequiredEvaluation,
		phase:          domain.PolicyPhaseCandidateEligibility,
		effectClass:    domain.PolicyEffectHard,
		subjectType:    domain.PolicySubjectProject,
		requiredInputs: []domain.PolicyInputKind{domain.PolicyInputAcceptedEvaluation},
	},
	PolicyCapacityNow: {
		policyID:       PolicyCapacityNow,
		evaluator:      domain.PolicyEvaluatorCapacityLimit,
		phase:          domain.PolicyPhaseSetConstraints,
		effectClass:    domain.PolicyEffectHard,
		subjectType:    domain.PolicySubjectPlacementSet,
		requiredInputs: []domain.PolicyInputKind{domain.PolicyInputSelectedCount},
	},
	PolicyCapacityNext: {
		policyID:       PolicyCapacityNext,
		evaluator:      domain.PolicyEvaluatorCapacityLimit,
		phase:          domain.PolicyPhaseSetConstraints,
		effectClass:    domain.PolicyEffectHard,
		subjectType:    domain.PolicySubjectPlacementSet,
		requiredInputs: []domain.PolicyInputKind{domain.PolicyInputSelectedCount},
	},
	PolicyConfidence: {
		policyID:       PolicyConfidence,
		evaluator:      domain.PolicyEvaluatorConfidenceGate,
		phase:          domain.PolicyPhaseCandidateAdjustment,
		effectClass:    domain.PolicyEffectReviewRequired,
		subjectType:    domain.PolicySubjectProject,
		requiredInputs: []domain.PolicyInputKind{domain.PolicyInputAcceptedEvaluation},
	},
	PolicyFreshness: {
		policyID:       PolicyFreshness,
		evaluator:      domain.PolicyEvaluatorFreshnessRule,
		phase:          domain.PolicyPhaseCandidateAdjustment,
		effectClass:    domain.PolicyEffectReviewRequired,
		subjectType:    domain.PolicySubjectProject,
		requiredInputs: []domain.PolicyInputKind{domain.PolicyInputAcceptedEvaluation, domain.PolicyInputAsOfTime},
	},
}

// ActivationFailure identifies a configuration error before any operation
// decisions exist. Policy IDs are exclusive keys in the UC-01 registry.
type ActivationFailure struct {
	Code                    string
	Set                     domain.PolicySetVersionID
	Policy                  domain.PolicyID
	Instance, ConflictsWith domain.PolicyInstanceID
	Err                     error
}

func (e *ActivationFailure) Error() string { return e.Code + ": " + e.Err.Error() }
func (e *ActivationFailure) Unwrap() error { return e.Err }

// ValidateForActivation proves that a PolicySetVersion contains exactly one
// correctly wired instance of every UC-01 baseline policy plus only supported
// explicitly contracted optional policies. It does not perform runtime composition.
func ValidateForActivation(version domain.PolicySetVersion) error {
	invalid := func(instance domain.PolicyInstance, code string, err error) *ActivationFailure {
		return &ActivationFailure{Code: code, Set: version.ID(), Policy: instance.PolicyID(), Instance: instance.ID(), Err: err}
	}
	if strings.TrimSpace(string(version.ID())) == "" || len(version.Instances()) == 0 {
		return invalid(domain.PolicyInstance{}, "invalid_policy_set", errors.New("missing policy version or instances"))
	}
	seenPolicy := make(map[domain.PolicyID]domain.PolicyInstanceID)
	for _, instance := range version.Instances() {
		if prior, ok := seenPolicy[instance.PolicyID()]; ok {
			conflict := invalid(instance, "configuration_conflict", fmt.Errorf("policy %q appears in both instances %q and %q", instance.PolicyID(), prior, instance.ID()))
			conflict.ConflictsWith = prior
			return conflict
		}
		seenPolicy[instance.PolicyID()] = instance.ID()
		if instance.EvaluatorVersion() != EvaluatorSemanticVersionV1 {
			return invalid(instance, "unsupported_evaluator_version", fmt.Errorf("policy %q uses unsupported evaluator version %q", instance.PolicyID(), instance.EvaluatorVersion()))
		}
		if instance.MissingInputBehavior() == domain.PolicyMissingInputDiagnosticOnly && instance.EffectClass() != domain.PolicyEffectAdvisory {
			return invalid(instance, "invalid_missing_behavior", fmt.Errorf("policy %q uses diagnostic_only outside advisory effect class", instance.PolicyID()))
		}
		if spec, required := baselineSpecs[instance.PolicyID()]; required {
			if err := validateInstanceAgainstSpec(instance, spec); err != nil {
				return invalid(instance, "invalid_policy_configuration", err)
			}
		} else if instance.EvaluatorType() == domain.PolicyEvaluatorScoreMultiplier {
			if err := validateScoreMultiplierInstance(version, instance); err != nil {
				return invalid(instance, "invalid_multiplier_configuration", err)
			}
		} else {
			return invalid(instance, "unsupported_policy", fmt.Errorf("policy %q is not supported by the UC-01 baseline", instance.PolicyID()))
		}
	}
	var missing []string
	for id := range baselineSpecs {
		if _, ok := seenPolicy[id]; !ok {
			missing = append(missing, string(id))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return invalid(domain.PolicyInstance{}, "missing_policy", fmt.Errorf("policy set version is missing required baseline policies: %s", strings.Join(missing, ", ")))
	}
	return nil
}

func validateInstanceAgainstSpec(instance domain.PolicyInstance, spec baselineSpec) error {
	// The three baseline hard evaluators enforce system invariants. Only
	// review gates support reviewed exceptions. No constrained mode exists.
	if instance.Exceptionability() == domain.PolicyExceptionableWithConstraints ||
		(spec.effectClass == domain.PolicyEffectHard && instance.Exceptionability() != domain.PolicyNotExceptionable) {
		return fmt.Errorf("policy %q cannot use exception mode %q", instance.PolicyID(), instance.Exceptionability())
	}
	if instance.EvaluatorType() != spec.evaluator {
		return fmt.Errorf("policy %q uses evaluator %q, want %q", instance.PolicyID(), instance.EvaluatorType(), spec.evaluator)
	}
	if instance.Phase() != spec.phase {
		return fmt.Errorf("policy %q uses phase %q, want %q", instance.PolicyID(), instance.Phase(), spec.phase)
	}
	if instance.EffectClass() != spec.effectClass {
		return fmt.Errorf("policy %q uses effect class %q, want %q", instance.PolicyID(), instance.EffectClass(), spec.effectClass)
	}
	if instance.SubjectType() != spec.subjectType {
		return fmt.Errorf("policy %q uses subject type %q, want %q", instance.PolicyID(), instance.SubjectType(), spec.subjectType)
	}
	if !sameInputKinds(instance.RequiredInputs(), spec.requiredInputs) {
		return fmt.Errorf("policy %q required inputs do not match evaluator contract", instance.PolicyID())
	}
	if instance.PolicyID() == PolicyCapacityNow {
		placement, ok := instance.Parameters().Placement()
		if !ok || placement != domain.PlacementNow {
			return fmt.Errorf("policy %q must constrain now placement", instance.PolicyID())
		}
	}
	if instance.PolicyID() == PolicyCapacityNext {
		placement, ok := instance.Parameters().Placement()
		if !ok || placement != domain.PlacementNext {
			return fmt.Errorf("policy %q must constrain next placement", instance.PolicyID())
		}
	}
	return nil
}

func validateScoreMultiplierInstance(version domain.PolicySetVersion, instance domain.PolicyInstance) error {
	contract, ok := version.ScoreMultiplierContract()
	if !ok {
		return fmt.Errorf("policy %q requires an explicit score multiplier composition contract", instance.PolicyID())
	}
	if contract.Combinator() != domain.PolicySoftCombinatorMultiplyV1 {
		return fmt.Errorf("policy %q uses unsupported score multiplier combinator %q", instance.PolicyID(), contract.Combinator())
	}
	if instance.Phase() != domain.PolicyPhaseCandidateAdjustment ||
		instance.EffectClass() != domain.PolicyEffectSoft ||
		instance.SubjectType() != domain.PolicySubjectProject ||
		len(instance.RequiredInputs()) != 0 ||
		instance.MissingInputBehavior() != domain.PolicyMissingInputFailOperation ||
		instance.Exceptionability() != domain.PolicyNotExceptionable {
		return fmt.Errorf("policy %q has invalid score multiplier evaluator wiring", instance.PolicyID())
	}
	factor, ok := instance.Parameters().ScoreMultiplierBasisPoints()
	if !ok || factor < contract.PerEffectMinBasisPoints() || factor > contract.PerEffectMaxBasisPoints() {
		return fmt.Errorf("policy %q score multiplier factor is outside declared per-effect bounds", instance.PolicyID())
	}
	return nil
}

func sameInputKinds(left, right []domain.PolicyInputKind) bool {
	if len(left) != len(right) {
		return false
	}
	leftCopy := append([]domain.PolicyInputKind(nil), left...)
	rightCopy := append([]domain.PolicyInputKind(nil), right...)
	sort.Slice(leftCopy, func(i, j int) bool { return leftCopy[i] < leftCopy[j] })
	sort.Slice(rightCopy, func(i, j int) bool { return rightCopy[i] < rightCopy[j] })
	for i := range leftCopy {
		if leftCopy[i] != rightCopy[i] {
			return false
		}
	}
	return true
}

// Evaluate runs one exact configured policy instance. Valid missing input yields
// an indeterminate PolicyDecision; unsupported evaluator/runtime conditions return
// EvaluationFailure instead. Missing-input behavior is retained on the decision
// and interpreted only by deterministic composition.
func Evaluate(request Request) (domain.PolicyDecision, error) {
	decision, err := evaluate(request)
	if failed, ok := err.(*EvaluationFailure); ok {
		failed.Set = request.PolicySet.ID()
		failed.Operation = request.OperationID
		failed.Subject = request.Context.Subject
		failed.Attempt = request.DecisionID
	}
	return decision, err
}

func evaluate(request Request) (domain.PolicyDecision, error) {
	instance, err := findInstance(request.PolicySet, request.InstanceID)
	if err != nil {
		return domain.PolicyDecision{}, err
	}
	if instance.EvaluatorVersion() != EvaluatorSemanticVersionV1 {
		return domain.PolicyDecision{}, failure(instance, "unsupported_evaluator_version", nil)
	}
	spec, supported := baselineSpecs[instance.PolicyID()]
	if supported {
		if err := validateInstanceAgainstSpec(instance, spec); err != nil {
			return domain.PolicyDecision{}, failure(instance, "invalid_policy_configuration", err)
		}
	} else if instance.EvaluatorType() == domain.PolicyEvaluatorScoreMultiplier {
		if err := validateScoreMultiplierInstance(request.PolicySet, instance); err != nil {
			return domain.PolicyDecision{}, failure(instance, "invalid_policy_configuration", err)
		}
	} else {
		return domain.PolicyDecision{}, failure(instance, "unsupported_policy_configuration", fmt.Errorf("policy %q is not supported by the UC-01 baseline", instance.PolicyID()))
	}
	if instance.MissingInputBehavior() == domain.PolicyMissingInputDiagnosticOnly && instance.EffectClass() != domain.PolicyEffectAdvisory {
		return domain.PolicyDecision{}, failure(instance, "invalid_policy_configuration", fmt.Errorf("diagnostic_only missing-input behavior requires advisory effect class"))
	}
	if request.CreatedAt.IsZero() {
		return domain.PolicyDecision{}, failure(instance, "invalid_decision_time", nil)
	}
	if request.Context.Subject.Type() != instance.SubjectType() {
		return makeDecision(request, instance, domain.PolicyDecisionNotApplicable, "subject_type_not_applicable", nil)
	}
	if request.Context.Subject.Type() == domain.PolicySubjectProject && request.Context.Evaluation != nil {
		if domain.ProjectID(request.Context.Subject.ID()) != request.Context.Evaluation.ProjectID() {
			return domain.PolicyDecision{}, failure(instance, "evaluation_subject_mismatch", fmt.Errorf("evaluation %q belongs to project %q", request.Context.Evaluation.ID(), request.Context.Evaluation.ProjectID()))
		}
		if request.Context.Evaluation.AcceptedAt().After(request.CreatedAt) {
			return domain.PolicyDecision{}, failure(instance, "evaluation_not_yet_accepted", fmt.Errorf("evaluation %q was accepted after decision time", request.Context.Evaluation.ID()))
		}
	}

	switch instance.EvaluatorType() {
	case domain.PolicyEvaluatorLifecycleEligibility:
		return evaluateLifecycle(request, instance)
	case domain.PolicyEvaluatorRequiredEvaluation:
		return evaluateRequiredEvaluation(request, instance)
	case domain.PolicyEvaluatorCapacityLimit:
		return evaluateCapacity(request, instance)
	case domain.PolicyEvaluatorConfidenceGate:
		return evaluateConfidence(request, instance)
	case domain.PolicyEvaluatorFreshnessRule:
		return evaluateFreshness(request, instance)
	case domain.PolicyEvaluatorScoreMultiplier:
		return evaluateScoreMultiplier(request, instance)
	default:
		return domain.PolicyDecision{}, failure(instance, "unsupported_evaluator", nil)
	}
}

func findInstance(version domain.PolicySetVersion, instanceID domain.PolicyInstanceID) (domain.PolicyInstance, error) {
	for _, instance := range version.Instances() {
		if instance.ID() == instanceID {
			return instance, nil
		}
	}
	return domain.PolicyInstance{}, &EvaluationFailure{InstanceID: instanceID, Code: "policy_instance_not_found"}
}

func evaluateLifecycle(request Request, instance domain.PolicyInstance) (domain.PolicyDecision, error) {
	if request.Context.LifecycleState == nil {
		return makeDecision(request, instance, domain.PolicyDecisionIndeterminate, "missing_lifecycle_state", nil)
	}
	state := *request.Context.LifecycleState
	if !state.Valid() {
		return domain.PolicyDecision{}, failure(instance, "invalid_lifecycle_state", fmt.Errorf("state %q is invalid", state))
	}
	allowProposed, _ := instance.Parameters().AllowProposed()
	switch state {
	case domain.LifecycleApproved, domain.LifecycleActive, domain.LifecyclePaused:
		return makeDecision(request, instance, domain.PolicyDecisionAllow, "lifecycle_eligible", nil)
	case domain.LifecycleProposed:
		if allowProposed {
			return makeDecision(request, instance, domain.PolicyDecisionAllow, "proposed_lifecycle_allowed", nil)
		}
		return makeDecision(request, instance, domain.PolicyDecisionDeny, "proposed_lifecycle_not_allowed", nil)
	case domain.LifecycleCandidate, domain.LifecycleCompleted, domain.LifecycleCancelled, domain.LifecycleArchived:
		return makeDecision(request, instance, domain.PolicyDecisionDeny, "lifecycle_ineligible", nil)
	default:
		return domain.PolicyDecision{}, failure(instance, "invalid_lifecycle_state", fmt.Errorf("state %q is unsupported", state))
	}
}

func evaluateRequiredEvaluation(request Request, instance domain.PolicyInstance) (domain.PolicyDecision, error) {
	if request.Context.Evaluation == nil {
		return makeDecision(request, instance, domain.PolicyDecisionIndeterminate, "missing_accepted_evaluation", nil)
	}
	return makeDecision(request, instance, domain.PolicyDecisionAllow, "accepted_evaluation_present", nil)
}

func evaluateCapacity(request Request, instance domain.PolicyInstance) (domain.PolicyDecision, error) {
	placement, _ := instance.Parameters().Placement()
	if request.Context.Subject.ID() != string(placement) {
		return makeDecision(request, instance, domain.PolicyDecisionNotApplicable, "placement_set_not_applicable", nil)
	}
	if request.Context.SelectedCount == nil {
		return makeDecision(request, instance, domain.PolicyDecisionIndeterminate, "missing_selected_count", nil)
	}
	if *request.Context.SelectedCount < 0 {
		return domain.PolicyDecision{}, failure(instance, "invalid_selected_count", fmt.Errorf("selected count %d must not be negative", *request.Context.SelectedCount))
	}
	maximum, _ := instance.Parameters().Maximum()
	effect, err := domain.NewCapacityPolicyEffect(placement, maximum)
	if err != nil {
		return domain.PolicyDecision{}, failure(instance, "invalid_capacity_effect", err)
	}
	if *request.Context.SelectedCount > maximum {
		return makeDecision(request, instance, domain.PolicyDecisionDeny, "capacity_exceeded", []domain.PolicyEffect{effect})
	}
	return makeDecision(request, instance, domain.PolicyDecisionAllow, "capacity_satisfied", []domain.PolicyEffect{effect})
}

func evaluateConfidence(request Request, instance domain.PolicyInstance) (domain.PolicyDecision, error) {
	if request.Context.Evaluation == nil {
		return makeDecision(request, instance, domain.PolicyDecisionIndeterminate, "missing_accepted_evaluation", nil)
	}
	threshold, _ := instance.Parameters().ConfidenceReviewBelowBasisPoints()
	if int(request.Context.Evaluation.Confidence().BasisPoints()) < threshold {
		effect, err := domain.NewRequireReviewPolicyEffect("confidence_below_review_threshold")
		if err != nil {
			return domain.PolicyDecision{}, failure(instance, "invalid_review_effect", err)
		}
		return makeDecision(request, instance, domain.PolicyDecisionRequireReview, "confidence_below_review_threshold", []domain.PolicyEffect{effect})
	}
	return makeDecision(request, instance, domain.PolicyDecisionAllow, "confidence_sufficient", nil)
}

func evaluateScoreMultiplier(request Request, instance domain.PolicyInstance) (domain.PolicyDecision, error) {
	factor, ok := instance.Parameters().ScoreMultiplierBasisPoints()
	if !ok {
		return domain.PolicyDecision{}, failure(instance, "missing_score_multiplier_factor", nil)
	}
	effect, err := domain.NewScoreMultiplierPolicyEffect(factor)
	if err != nil {
		return domain.PolicyDecision{}, failure(instance, "invalid_score_multiplier_effect", err)
	}
	return makeDecision(request, instance, domain.PolicyDecisionAdjust, "score_multiplier_configured", []domain.PolicyEffect{effect})
}

func evaluateFreshness(request Request, instance domain.PolicyInstance) (domain.PolicyDecision, error) {
	if request.Context.Evaluation == nil {
		return makeDecision(request, instance, domain.PolicyDecisionIndeterminate, "missing_accepted_evaluation", nil)
	}
	if request.Context.AsOf.IsZero() {
		return makeDecision(request, instance, domain.PolicyDecisionIndeterminate, "missing_as_of_time", nil)
	}
	evidenceAsOf := request.Context.Evaluation.Freshness().EvidenceAsOf()
	if request.Context.AsOf.Before(evidenceAsOf) {
		return domain.PolicyDecision{}, failure(instance, "invalid_freshness_context", fmt.Errorf("as-of time precedes evaluation evidence time"))
	}
	maxAgeDays, _ := instance.Parameters().FreshnessMaxAgeDays()
	freshThrough := evidenceAsOf.AddDate(0, 0, maxAgeDays)
	if request.Context.AsOf.After(freshThrough) {
		effect, err := domain.NewRequireReviewPolicyEffect("evaluation_stale")
		if err != nil {
			return domain.PolicyDecision{}, failure(instance, "invalid_review_effect", err)
		}
		return makeDecision(request, instance, domain.PolicyDecisionRequireReview, "evaluation_stale", []domain.PolicyEffect{effect})
	}
	return makeDecision(request, instance, domain.PolicyDecisionAllow, "evaluation_fresh", nil)
}

func makeDecision(request Request, instance domain.PolicyInstance, result domain.PolicyDecisionResult, reasonCode string, effects []domain.PolicyEffect) (domain.PolicyDecision, error) {
	inputReferences, missingInputs, err := tracePolicyInputs(instance, request.Context, result == domain.PolicyDecisionNotApplicable)
	if err != nil {
		return domain.PolicyDecision{}, failure(instance, "invalid_input_trace", err)
	}
	decision, err := domain.NewPolicyDecision(domain.PolicyDecisionInput{
		ID:                   request.DecisionID,
		PolicySetVersionID:   request.PolicySet.ID(),
		PolicyID:             instance.PolicyID(),
		PolicyInstanceID:     instance.ID(),
		EvaluatorType:        instance.EvaluatorType(),
		EvaluatorVersion:     instance.EvaluatorVersion(),
		Phase:                instance.Phase(),
		EffectClass:          instance.EffectClass(),
		MissingInputBehavior: instance.MissingInputBehavior(),
		Subject:              request.Context.Subject,
		OperationID:          request.OperationID,
		Result:               result,
		ReasonCode:           reasonCode,
		RequiredInputs:       instance.RequiredInputs(),
		InputReferences:      inputReferences,
		MissingInputs:        missingInputs,
		EvidenceIDs:          decisionEvidenceIDs(request.Context),
		Effects:              effects,
		Priority:             instance.Priority(),
		Rationale:            instance.Rationale(),
		CreatedAt:            request.CreatedAt,
	})
	if err != nil {
		return domain.PolicyDecision{}, failure(instance, "invalid_decision_output", err)
	}
	return decision, nil
}

func tracePolicyInputs(instance domain.PolicyInstance, context Context, notApplicable bool) ([]domain.PolicyInputReference, []domain.PolicyInputKind, error) {
	if notApplicable {
		return nil, nil, nil
	}
	references := make([]domain.PolicyInputReference, 0, len(instance.RequiredInputs()))
	missing := make([]domain.PolicyInputKind, 0, len(instance.RequiredInputs()))
	for _, kind := range instance.RequiredInputs() {
		var value string
		switch kind {
		case domain.PolicyInputLifecycleState:
			if context.LifecycleState == nil {
				missing = append(missing, kind)
				continue
			}
			value = string(*context.LifecycleState)
		case domain.PolicyInputAcceptedEvaluation:
			if context.Evaluation == nil {
				missing = append(missing, kind)
				continue
			}
			value = string(context.Evaluation.ID())
		case domain.PolicyInputSelectedCount:
			if context.SelectedCount == nil {
				missing = append(missing, kind)
				continue
			}
			value = strconv.Itoa(*context.SelectedCount)
		case domain.PolicyInputAsOfTime:
			if context.AsOf.IsZero() {
				missing = append(missing, kind)
				continue
			}
			value = context.AsOf.UTC().Format(time.RFC3339Nano)
		default:
			return nil, nil, fmt.Errorf("unsupported required policy input %q", kind)
		}
		reference, err := domain.NewPolicyInputReference(kind, value)
		if err != nil {
			return nil, nil, err
		}
		references = append(references, reference)
	}
	return references, missing, nil
}

func decisionEvidenceIDs(context Context) []domain.EvidenceReferenceID {
	values := make([]domain.EvidenceReferenceID, 0, len(context.EvidenceIDs)+4)
	seen := make(map[domain.EvidenceReferenceID]struct{}, len(context.EvidenceIDs)+4)
	appendUnique := func(value domain.EvidenceReferenceID) {
		if _, exists := seen[value]; exists {
			return
		}
		seen[value] = struct{}{}
		values = append(values, value)
	}
	for _, value := range context.EvidenceIDs {
		appendUnique(value)
	}
	if context.Evaluation != nil {
		for _, value := range context.Evaluation.EvidenceIDs() {
			appendUnique(value)
		}
	}
	return values
}

func failure(instance domain.PolicyInstance, code string, err error) error {
	return &EvaluationFailure{PolicyID: instance.PolicyID(), InstanceID: instance.ID(), Code: code, Err: err}
}
