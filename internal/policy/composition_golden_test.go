package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
)

type policyCorpus struct {
	Fixture     string                             `json:"fixture_version"`
	Policy      string                             `json:"policy_schema"`
	Evaluator   string                             `json:"evaluator_version"`
	Composition string                             `json:"composition_version"`
	Combinator  domain.PolicySoftCombinatorVersion `json:"combinator"`
	AsOf        time.Time                          `json:"as_of"`
	Cases       []policyCase                       `json:"cases"`
}

type policyCase struct {
	Name       string                            `json:"name"`
	Lifecycle  domain.LifecycleState             `json:"lifecycle"`
	Missing    domain.PolicyMissingInputBehavior `json:"missing"`
	Confidence *int                              `json:"confidence"`
	Days       *int                              `json:"days"`
	Factors    []int                             `json:"factors"`
	Exception  *goldenException                  `json:"exception"`
	Outcome    CompositionOutcome                `json:"outcome"`
	Multiplier string                            `json:"multiplier"`
	Trace      []goldenStep                      `json:"trace"`
}

type goldenException struct {
	Allowed   *bool              `json:"allowed"`
	Reason    string             `json:"reason"`
	Effective CompositionOutcome `json:"effective"`
}

type goldenStep struct {
	Instance       domain.PolicyInstanceID `json:"instance"`
	Interpretation string                  `json:"interpretation"`
	Reason         string                  `json:"reason"`
	Factor         string                  `json:"factor"`
	Proposed       string                  `json:"proposed"`
	Effective      string                  `json:"effective"`
	Suppressed     bool                    `json:"suppressed"`
}

func decodePolicyCorpus(data []byte) ([]policyCase, error) {
	var c policyCorpus
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return nil, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, errors.New("unexpected trailing fixture data")
	}
	// Composition v1 denotes the RFC 0007 baseline plus typed multiplication and D1.
	if c.Fixture != "1" || c.Policy != domain.PolicyConfigurationSchemaVersionV1 ||
		c.Evaluator != EvaluatorSemanticVersionV1 || c.Composition != "1" ||
		c.Combinator != domain.PolicySoftCombinatorMultiplyV1 {
		return nil, errors.New("unsupported policy corpus versions")
	}
	if !c.AsOf.Equal(policyTestTime()) || len(c.Cases) == 0 {
		return nil, errors.New("invalid policy corpus clock or empty corpus")
	}
	seen := make(map[string]bool)
	for _, tc := range c.Cases {
		if tc.Name == "" || seen[tc.Name] || len(tc.Trace) == 0 || tc.Multiplier == "" || tc.Outcome == "" ||
			(tc.Lifecycle == "") == (tc.Missing == "") || tc.Days == nil || *tc.Days < 0 ||
			tc.Confidence == nil || tc.Factors == nil ||
			(tc.Lifecycle != "" && !tc.Lifecycle.Valid()) ||
			(tc.Missing != "" && !tc.Missing.Valid()) ||
			(tc.Exception != nil && len(tc.Factors) != 0) ||
			(tc.Missing != "" && (tc.Exception != nil || len(tc.Factors) != 0)) {
			return nil, fmt.Errorf("invalid or duplicate case %q", tc.Name)
		}
		// Without a target, the test would silently skip exception resolution.
		if tc.Exception != nil && tc.Exception.Allowed == nil {
			return nil, fmt.Errorf("missing exception eligibility in %q", tc.Name)
		}
		switch tc.Name {
		case "resolve", "two_reviews", "non_exceptionable":
			if tc.Exception == nil || *tc.Exception.Allowed != (tc.Name != "non_exceptionable") {
				return nil, fmt.Errorf("invalid exception scenario %q", tc.Name)
			}
		}
		seen[tc.Name] = true
	}
	// Losing one scenario must not silently narrow the conformance contract.
	for _, name := range []string{
		"neutral", "hard_conflict", "missing_exclude_subject", "missing_deny",
		"missing_require_review", "missing_fail_operation", "single", "multiple",
		"suppressed", "resolve", "two_reviews", "non_exceptionable",
	} {
		if !seen[name] {
			return nil, fmt.Errorf("missing required case %q", name)
		}
	}
	return c.Cases, nil
}

func TestPolicyCorpus(t *testing.T) {
	data, err := os.ReadFile("testdata/composition_v1.json")
	if err != nil {
		t.Fatal(err)
	}
	cases, err := decodePolicyCorpus(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			for _, order := range []string{"original", "repeat", "reversed"} {
				req := goldenRequest(t, tc)
				if order == "reversed" {
					slices.Reverse(req.Decisions)
				}
				got := mustCompose(t, req)
				if got.Outcome() != tc.Outcome || got.ScoreMultiplier().String() != tc.Multiplier {
					t.Fatalf("%s: got %s × %s, want %s × %s", order, got.Outcome(), got.ScoreMultiplier(), tc.Outcome, tc.Multiplier)
				}
				var trace []goldenStep
				for _, step := range got.Steps() {
					trace = append(trace, goldenStep{
						Instance: step.InstanceID, Interpretation: step.Interpretation, Reason: step.ReasonCode,
						Factor: step.ScoreMultiplierFactor, Proposed: step.ScoreMultiplierProposedAfter,
						Effective: step.ScoreMultiplierEffectiveAfter, Suppressed: step.SuppressedByHardPolicy,
					})
				}
				if !slices.Equal(trace, tc.Trace) {
					t.Fatalf("%s: trace = %+v, want %+v", order, trace, tc.Trace)
				}
				if tc.Exception != nil {
					checkGoldenException(t, req, got, *tc.Exception)
				}
			}
		})
	}
}

func goldenRequest(t *testing.T, tc policyCase) ComposeBaselineRequest {
	t.Helper()
	set := baselinePolicySet(t)
	state := &tc.Lifecycle
	switch {
	case tc.Missing != "":
		state = nil
		instances := baselineInstances(t)
		p := instances[0]
		instances[0] = mustPolicyInstance(t, domain.PolicyInstanceInput{
			ID: p.ID(), PolicyID: p.PolicyID(), EvaluatorType: p.EvaluatorType(), EvaluatorVersion: p.EvaluatorVersion(),
			Phase: p.Phase(), EffectClass: p.EffectClass(), SubjectType: p.SubjectType(), RequiredInputs: p.RequiredInputs(),
			MissingInputBehavior: tc.Missing, Priority: p.Priority(), Exceptionability: p.Exceptionability(),
			Parameters: p.Parameters(), Rationale: p.Rationale(),
		})
		var err error
		set, err = domain.NewPolicySetVersion("set-v1", "set", policyTestTime(), instances...)
		if err != nil {
			t.Fatal(err)
		}
	case len(tc.Factors) != 0:
		set = softPolicySet(t, 2500, 40000, tc.Factors...)
	case tc.Exception != nil && *tc.Exception.Allowed:
		set = exceptionableReviewPolicySet(t, PolicyConfidence)
	}
	evaluation := testEvaluation(t, *tc.Confidence, policyTestTime().AddDate(0, 0, -*tc.Days), "evidence-review")
	req := ComposeBaselineRequest{PolicySet: set, OperationID: "operation-review", Subject: projectSubject(t)}
	for _, instance := range set.Instances() {
		r := request(t, set, instance.ID(), req.Subject)
		r.OperationID = req.OperationID
		r.DecisionID = domain.PolicyDecisionID("decision-" + string(instance.ID()))
		r.Context.LifecycleState = state
		r.Context.Evaluation = &evaluation
		r.Context.AsOf = policyTestTime()
		d, err := Evaluate(r)
		if err != nil {
			t.Fatal(err)
		}
		req.Decisions = append(req.Decisions, d)
	}
	return req
}

func checkGoldenException(t *testing.T, req ComposeBaselineRequest, got Composition, want goldenException) {
	t.Helper()
	target := decisionByPolicy(t, req.Decisions, PolicyConfidence)
	ex := reviewException(t, req.PolicySet, target, 3)
	actor := reviewActor(t)
	r := resolutionRequest(req.PolicySet, got, target, ex, actor)
	first, err := ResolveReviewWithException(r)
	if !*want.Allowed {
		var rejected *domain.PolicyExceptionUseError
		if !errors.As(err, &rejected) || rejected.Code != want.Reason || want.Effective != "" {
			t.Fatalf("got %v, want rejection %s", err, want.Reason)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	check := func(result ReviewExceptionResolution) {
		t.Helper()
		if result.EffectiveOutcome() != want.Effective || result.ReasonCode() != want.Reason ||
			result.Application().ID() != first.Application().ID() || result.TargetDecisionID() != target.ID() ||
			!slices.Equal(result.OriginalComposition().Steps(), got.Steps()) {
			t.Fatalf("unexpected resolution %s (%s), application %s", result.EffectiveOutcome(), result.ReasonCode(), result.Application().ID())
		}
	}
	check(first)

	// A retry must replay the original application even with later revocations.
	r.PriorApplications = []domain.PolicyExceptionApplication{first.Application()}
	r.ApplicationID = "retry"
	r.At = r.At.Add(time.Hour)
	for i, id := range []domain.PolicyExceptionRevocationID{"rev-a", "rev-b"} {
		rev, err := domain.NewPolicyExceptionRevocation(id, ex.ID(), actor, "future", r.At.Add(time.Duration(i+1)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		r.Revocations = append(r.Revocations, rev)
	}
	for range 2 {
		retry, err := ResolveReviewWithException(r)
		if err != nil {
			t.Fatal(err)
		}
		check(retry)
		slices.Reverse(r.Revocations)
	}
}

func TestPolicyCorpusRejectsInvalidFixtures(t *testing.T) {
	data, err := os.ReadFile("testdata/composition_v1.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodePolicyCorpus(data); err != nil {
		t.Fatal(err)
	}
	reject := func(name string, invalid []byte) {
		t.Helper()
		if _, err := decodePolicyCorpus(invalid); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	reject("trailing object", append(slices.Clone(data), '{', '}'))
	reject("missing required case", bytes.Replace(data, []byte(`"neutral"`), []byte(`"renamed"`), 1))
	reject("missing confidence", bytes.Replace(data, []byte(`"confidence": 9000,`), nil, 1))
	reject("unknown trace field", bytes.Replace(data, []byte(`"instance"`), []byte(`"unknown": true, "instance"`), 1))
	var corpus policyCorpus
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	for i, tc := range corpus.Cases {
		if tc.Exception == nil {
			continue
		}
		reversed := !*tc.Exception.Allowed
		for _, change := range []string{"missing", "null", "reversed", "missing eligibility"} {
			ex := *tc.Exception
			corpus.Cases[i].Exception = &ex
			switch change {
			case "missing", "null":
				corpus.Cases[i].Exception = nil
			case "reversed":
				ex.Allowed = &reversed
			case "missing eligibility":
				ex.Allowed = nil
			}
			invalid, err := json.Marshal(corpus)
			if err != nil {
				t.Fatal(err)
			}
			if change == "missing" {
				invalid = bytes.ReplaceAll(invalid, []byte(`"exception":null,`), nil)
			}
			reject(tc.Name+" exception "+change, invalid)
			corpus.Cases[i] = tc
		}
	}
	for _, key := range []string{"fixture_version", "policy_schema", "evaluator_version", "composition_version", "combinator"} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		fields[key] = json.RawMessage(`"unsupported"`)
		invalid, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		reject(key, invalid)
	}
}
