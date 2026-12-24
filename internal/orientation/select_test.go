package orientation

import (
	"fmt"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
	"github.com/hackelia-micrantha/calathea-community/internal/policy"
)

func ranks(r OrientationRun) []domain.OrientationDetail {
	var out []domain.OrientationDetail
	for _, entry := range r.Trace().Entries() {
		if entry.Code() == "rank" {
			out = append(out, entry.Orientation())
		}
	}
	return out
}

func TestOrderingStages(t *testing.T) {
	c := fixtureContext()
	for _, tc := range []struct {
		reason                           string
		impact, effort, risk, confidence int
		age                              time.Duration
		winner                           domain.ProjectID
	}{
		{"effective_score", 4, 3, 3, 100, time.Hour, "b"},
		{"confidence", 3, 3, 3, 9001, time.Hour, "b"},
		{"freshness", 3, 3, 3, 9000, -time.Minute, "b"},
		{"risk_reduction", 3, 4, 4, 9000, 0, "b"},
		{"effort", 2, 2, 3, 9000, 0, "b"},
		{"project_id", 3, 3, 3, 9000, 0, "a"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			a, b := input(c, "a"), input(c, "b")
			fresh := c.AsOf
			if tc.age < 0 {
				a.Evaluation = scoredEvaluation(c, a, "a", 9000, c.AsOf, c.AsOf.Add(tc.age), 3, 3, 3)
			} else {
				fresh = fresh.Add(-tc.age)
			}
			b.Evaluation = scoredEvaluation(c, b, "b", tc.confidence, c.AsOf, fresh, tc.impact, tc.effort, tc.risk)
			a.Decisions = decisions(c, a, c.AsOf)
			b.Decisions = decisions(c, b, c.AsOf)
			r := must(Select("run", must(Derive(c, []Input{b, a})), c.AsOf, StarvationPolicy{}))
			keys := ranks(r)
			if r.Recommendations()[0].ProjectID() != tc.winner || keys[1].Decisive != tc.reason || keys[1].Predecessor != tc.winner {
				t.Fatal(keys)
			}
			for _, key := range keys {
				if key.Effective != key.Base || key.Starvation != "disabled" {
					t.Fatal(key)
				}
			}
		})
	}
}

func TestExactMultiplierTrace(t *testing.T) {
	for _, factors := range [][]int{{12500}, {12500, 8000}, {15000, 12500}, {10001, 10001, 10001, 10001, 10001, 10001}} {
		c := fixtureContext()
		ins := c.PolicySet.Instances()
		expected := big.NewRat(9, 1)
		for i, f := range factors {
			name := fmt.Sprintf("factor-%d", i)
			ins = append(ins, must(domain.NewPolicyInstance(domain.PolicyInstanceInput{ID: domain.PolicyInstanceID(name), PolicyID: domain.PolicyID(name), EvaluatorType: domain.PolicyEvaluatorScoreMultiplier, EvaluatorVersion: policy.EvaluatorSemanticVersionV1, Phase: domain.PolicyPhaseCandidateAdjustment, EffectClass: domain.PolicyEffectSoft, SubjectType: domain.PolicySubjectProject, MissingInputBehavior: domain.PolicyMissingInputFailOperation, Priority: 45 + i, Exceptionability: domain.PolicyNotExceptionable, Parameters: must(domain.NewScoreMultiplierParameters(f)), Rationale: "test"})))
			expected.Mul(expected, big.NewRat(int64(f), 10000))
		}
		contract := must(domain.NewScoreMultiplierContract(domain.PolicySoftCombinatorMultiplyV1, 5000, 20000, 5000, 20000))
		c.PolicySet = must(domain.NewPolicySetVersionWithScoreMultiplierContract("adjusted", "set", c.AsOf, contract, ins...))
		a, b := input(c, "a"), input(c, "b")
		b.Evaluation = scoredEvaluation(c, b, "b", 9500, c.AsOf, c.AsOf, 3, 4, 3)
		b.Decisions = decisions(c, b, c.AsOf)
		r := must(Select("run", must(Derive(c, []Input{a, b})), c.AsOf, StarvationPolicy{}))
		k := ranks(r)
		if k[0].Effective != expected.RatString() || k[0].Base != "9" || k[1].Base != "27/4" || k[1].Decisive != "effective_score" {
			t.Fatal(k)
		}
		n := 0
		for _, entry := range r.Trace().Entries() {
			if entry.Code() == "score_factor" && entry.DecisionID() != "" && entry.Orientation().Multiplier != "" {
				n++
			}
		}
		if n != 2*len(factors) {
			t.Fatal(n)
		}
	}
	if _, err := score(domain.BaseScore{}, policy.ExactMultiplier{}); err == nil {
		t.Fatal("invalid arithmetic")
	}
}

func TestSelectionBoundariesAndPermutations(t *testing.T) {
	for _, next := range []int{0, 1} {
		c := boundedContext(3, next)
		inputs := []Input{input(c, "e"), input(c, "c"), input(c, "d"), input(c, "a"), input(c, "b")}
		var first OrientationRun
		count := 0
		var permute func(int)
		permute = func(index int) {
			if index < len(inputs) {
				for j := index; j < len(inputs); j++ {
					inputs[index], inputs[j] = inputs[j], inputs[index]
					permute(index + 1)
					inputs[index], inputs[j] = inputs[j], inputs[index]
				}
				return
			}
			r := must(Select("run", must(Derive(c, inputs)), c.AsOf, StarvationPolicy{}))
			if count == 0 {
				first = r
			}
			count++
			if err := first.ValidateTrace(r.Trace()); err != nil || !slices.Equal(first.Recommendations(), r.Recommendations()) {
				t.Fatal("unstable selection", err)
			}
		}
		permute(0)
		if count != 120 || len(first.Recommendations()) != 5 {
			t.Fatal(count)
		}
		for i, p := range first.Recommendations() {
			want := domain.PlacementLater
			if i < 3 {
				want = domain.PlacementNow
			} else if i < 3+next {
				want = domain.PlacementNext
			}
			if p.ProjectID() != domain.ProjectID(string(rune('a'+i))) || p.Placement() != want {
				t.Fatal(p)
			}
		}
		if !slices.ContainsFunc(first.Trace().Entries(), func(e domain.TraceEntry) bool {
			d := e.Orientation()
			return e.ProjectID() == "d" && e.Code() == "capacity_exceeded" && e.DecisionID() != "" && d.Queue == domain.PlacementNow && d.Before == 3 && d.Proposed == 4 && d.Limit == 3
		}) {
			t.Fatal("missing capacity explanation")
		}
		first.SetDecisions()[0] = domain.PolicyDecision{}
		if first.SetDecisions()[0].ID() == "" {
			t.Fatal("mutable decision")
		}
	}
}

func accepted(c Context, project domain.ProjectID, days int) AcceptedRun {
	c.Operation = domain.OperationID("prior-" + project)
	c.AsOf = c.AsOf.AddDate(0, 0, -days)
	c.PolicySet = must(domain.NewPolicySetVersion(domain.PolicySetVersionID(c.Operation), "set", c.AsOf, c.PolicySet.Instances()...))
	r := must(Select(domain.OrientationRunID(c.Operation), must(Derive(c, []Input{input(c, project)})), c.AsOf, StarvationPolicy{}))
	d := must(domain.NewOrientationDisposition(domain.OrientationDispositionID(project), r.ID(), domain.DispositionAccepted, must(domain.NewMaintainerActor("actor")), domain.OperationID("accept-"+project), "accepted", nil, nil, c.AsOf))
	return AcceptedRun{r, d}
}

func TestStarvationUsesAcceptedHistoryOnly(t *testing.T) {
	c := fixtureContext()
	s := must(Derive(c, []Input{input(c, "a"), input(c, "b")}))
	a, b := accepted(c, "a", 1), accepted(c, "b", 2)
	p := StarvationPolicy{Version: StarvationV1, History: []AcceptedRun{a, b}}
	r := must(Select("run", s, c.AsOf, p))
	k := ranks(r)
	if k[1].Decisive != "starvation" || k[0].PriorDisposition != b.Disposition.ID() || k[0].PriorRun != b.Run.ID() || !k[0].LastActive.Equal(b.Disposition.DecidedAt()) || r.Recommendations()[0].ProjectID() != "b" {
		t.Fatal(k)
	}
	equalAge := StarvationPolicy{Version: StarvationV1, History: []AcceptedRun{a, accepted(c, "b", 1)}}
	tied := must(Select("run", s, c.AsOf, equalAge))
	if ranks(tied)[1].Decisive != "project_id" {
		t.Fatal("equal prior times should tie")
	}
	slices.Reverse(p.History)
	if err := r.ValidateTrace(must(Select("run", s, c.AsOf, p)).Trace()); err != nil {
		t.Fatal(err)
	}
	p.History = p.History[:1]
	fallback := must(Select("run", s, c.AsOf, p))
	if ranks(fallback)[1].Decisive != "project_id" || fallback.Recommendations()[0].ProjectID() != "a" || r.ValidateTrace(fallback.Trace()) == nil {
		t.Fatal("missing history influenced rank")
	}
	for _, bad := range []StarvationPolicy{{Version: "unknown"}, {History: []AcceptedRun{a}}, {StarvationV1, []AcceptedRun{{a.Run, b.Disposition}}}, {StarvationV1, []AcceptedRun{a, a}}} {
		if got, err := Select("run", s, c.AsOf, bad); err == nil || got.ID() != "" {
			t.Fatal("accepted incoherent history")
		}
	}
}

func TestSelectionPreservesDiagnostics(t *testing.T) {
	c := boundedContext(3, 1)
	a, b, d := input(c, "a"), input(c, "b"), input(c, "d")
	a.Evaluation = nil
	b.Evaluation = evaluation(c, b, "weak", 100, c.AsOf)
	d.Lifecycle = must(domain.NewRegistrationLifecycleDecision("candidate", "d", must(domain.NewMaintainerActor("actor")), "register", c.AsOf))
	inputs := []Input{a, b, d}
	for i, x := range inputs {
		inputs[i].Decisions = decisions(c, x, c.AsOf)
	}
	s := must(Derive(c, inputs))
	r := must(Select("run", s, c.AsOf, StarvationPolicy{}))
	if len(r.Recommendations()) != 1 || r.Recommendations()[0].ProjectID() != "b" || len(ranks(r)) != 1 {
		t.Fatal("illegal fill")
	}
	for _, code := range []string{"missing_evaluation", "review_required", "policy_denied"} {
		if !slices.ContainsFunc(r.Trace().Entries(), func(e domain.TraceEntry) bool { return e.Code() == code }) {
			t.Fatal(code)
		}
	}
	empty := must(Select("run", must(Derive(c, inputs[:1])), c.AsOf, StarvationPolicy{}))
	if len(empty.Recommendations()) != 0 || len(empty.SetDecisions()) != 0 {
		t.Fatal("empty eligible set")
	}
	if got, err := Select("run", s, c.AsOf.Add(-time.Second), StarvationPolicy{}); err == nil || got.ID() != "" {
		t.Fatal("partial run")
	}
}

func TestHistoryCoherenceAndOverrides(t *testing.T) {
	c := fixtureContext()
	s := must(Derive(c, []Input{input(c, "a"), input(c, "b")}))
	a, b := accepted(c, "a", 1), accepted(c, "b", 2)
	actor := must(domain.NewMaintainerActor("actor"))
	selectWith := func(prior AcceptedRun) (OrientationRun, error) {
		return Select("run", s, c.AsOf, StarvationPolicy{StarvationV1, []AcceptedRun{a, prior}})
	}
	later := a.Disposition.ID()
	for _, invalid := range []domain.OrientationDisposition{
		must(domain.NewOrientationDisposition("invalid", b.Run.ID(), domain.DispositionAccepted, actor, "accept", "", nil, &later, b.Disposition.DecidedAt())),
		must(domain.NewOrientationDisposition("invalid", b.Run.ID(), domain.DispositionAccepted, actor, c.Operation, "", nil, nil, b.Disposition.DecidedAt())),
	} {
		if r, err := selectWith(AcceptedRun{b.Run, invalid}); err == nil || r.ID() != "" {
			t.Fatal("accepted inconsistent history")
		}
	}
	override := must(domain.NewPlacementOverride("b", domain.PlacementLater, "deferred", nil))
	b.Disposition = must(domain.NewOrientationDisposition("edited", b.Run.ID(), domain.DispositionAcceptedWithOverrides, actor, "edit", "deferred", []domain.PlacementOverride{override}, nil, b.Disposition.DecidedAt()))
	r := must(selectWith(b))
	if ranks(r)[1].Decisive != "project_id" || r.Recommendations()[0].ProjectID() != "a" {
		t.Fatal("counted overridden placement")
	}
}
