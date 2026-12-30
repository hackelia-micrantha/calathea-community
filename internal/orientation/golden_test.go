package orientation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
	"github.com/hackelia-micrantha/calathea-community/internal/policy"
)

// Change the affected semantic version first and document why expectations
// changed. Keep supported historical fixtures. Never regenerate from Select.
type goldenCorpus struct {
	Fixture, Evaluation, Formula, Policy, Evaluator, Composition, Orientation, Schema, Ordering string
	Combinator                                                                                  domain.PolicySoftCombinatorVersion
	AsOf                                                                                        time.Time `json:"as_of"`
	Ties                                                                                        []tieCase
	Demo                                                                                        demoCase
}
type tieCase struct {
	Reason, Older, History           string
	Impact, Effort, Risk, Confidence int
	Winner                           domain.ProjectID
}
type demoCase struct {
	Now, Next          int
	Set                domain.PolicySetVersionID
	Ranking            []demoRow
	Missing, Candidate []string
}
type demoRow struct {
	ID                         domain.ProjectID
	Impact, Effort, Confidence int
	Days                       *int
	Score, Decisive, Review    string
	Placement                  domain.Placement
}

func decodeGolden(data []byte) (goldenCorpus, error) {
	var g goldenCorpus
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&g); err != nil {
		return goldenCorpus{}, err
	}
	if d.Decode(new(any)) != io.EOF {
		return goldenCorpus{}, errors.New("trailing fixture data")
	}
	c := fixtureContext()
	if g.Fixture != "1" || g.Evaluation != domain.EvaluationSemanticVersionV1 || g.Formula != domain.BaseScoreFormulaSemanticVersionV1 ||
		g.Policy != domain.PolicyConfigurationSchemaVersionV1 || g.Evaluator != policy.EvaluatorSemanticVersionV1 || g.Composition != "1" || g.Combinator != domain.PolicySoftCombinatorMultiplyV1 ||
		g.Orientation != c.Semantic || g.Schema != c.Schema || g.Ordering != OrderingV1 || !g.AsOf.Equal(c.AsOf) {
		return goldenCorpus{}, errors.New("unsupported corpus identity")
	}
	stages := []string{"effective_score", "confidence", "freshness", "risk_reduction", "effort", "starvation", "project_id"}
	if len(g.Ties) != len(stages) {
		return goldenCorpus{}, errors.New("incomplete tie matrix")
	}
	for i, x := range g.Ties {
		if x.Reason != stages[i] || x.Winner != "a" && x.Winner != "b" || x.Older != "" && x.Older != "a" && x.Older != "b" ||
			x.Reason == "starvation" && x.History != StarvationV1 || x.Reason != "starvation" && x.History != "" || !validInputs(x.Impact, x.Effort, x.Risk, x.Confidence) {
			return goldenCorpus{}, fmt.Errorf("invalid tie case %d", i)
		}
	}
	demo := g.Demo
	if demo.Now != 3 || demo.Next != 2 || demo.Set != c.PolicySet.ID() || len(demo.Ranking) != 10 || len(demo.Missing) != 5 || len(demo.Candidate) != 3 {
		return goldenCorpus{}, errors.New("incomplete demo")
	}
	seen := map[domain.ProjectID]bool{"missing": true, "candidate": true}
	for i, r := range demo.Ranking {
		if r.ID == "" || seen[r.ID] || r.Days == nil || *r.Days < 0 || *r.Days > 365 || !validInputs(r.Impact, r.Effort, 3, r.Confidence) || r.Score == "" || !r.Placement.Valid() || r.Placement == domain.PlacementKill || (i == 0) != (r.Decisive == "") {
			return goldenCorpus{}, fmt.Errorf("invalid demo row %d", i)
		}
		seen[r.ID] = true
	}
	return g, nil
}

func validInputs(impact, effort, risk, confidence int) bool {
	return impact >= 1 && impact <= 5 && effort >= 1 && effort <= 5 && risk >= 1 && risk <= 5 && confidence > 0 && confidence <= 10000
}

func TestStrictOrientationGolden(t *testing.T) {
	data := must(os.ReadFile("testdata/orientation_v1.json"))
	golden := must(decodeGolden(data))
	must(decodeGolden(must(json.MarshalIndent(golden, "", "  "))))
	for name, change := range map[string]func(*goldenCorpus){
		"fixture":       func(g *goldenCorpus) { g.Fixture = "2" },
		"ordering":      func(g *goldenCorpus) { g.Ordering = "9" },
		"duplicate":     func(g *goldenCorpus) { g.Demo.Ranking[1].ID = g.Demo.Ranking[0].ID },
		"missing days":  func(g *goldenCorpus) { g.Demo.Ranking[0].Days = nil },
		"missing stage": func(g *goldenCorpus) { g.Ties = g.Ties[1:] },
		"formula":       func(g *goldenCorpus) { g.Formula = "other" },
	} {
		g := must(decodeGolden(data))
		change(&g)
		if _, err := decodeGolden(must(json.Marshal(g))); err == nil {
			t.Fatal(name)
		}
	}
	var tree map[string]any
	if err := json.Unmarshal(data, &tree); err != nil {
		t.Fatal(err)
	}
	tree["ties"].([]any)[0].(map[string]any)["unknown"] = true
	if _, err := decodeGolden(must(json.Marshal(tree))); err == nil {
		t.Fatal("accepted unknown nested field")
	}
	if _, err := decodeGolden(append(data, '{', '}')); err == nil {
		t.Fatal("trailing object")
	}
}

func TestOrderingStages(t *testing.T) {
	c := fixtureContext()
	for _, tc := range must(decodeGolden(must(os.ReadFile("testdata/orientation_v1.json")))).Ties {
		t.Run(tc.Reason, func(t *testing.T) {
			a, b := input(c, "a"), input(c, "b")
			fresh := c.AsOf
			switch tc.Older {
			case "a":
				a.Evaluation = scoredEvaluation(c, a, "a", 9000, c.AsOf, c.AsOf.Add(-time.Minute), 3, 3, 3)
			case "b":
				fresh = fresh.Add(-time.Hour)
			}
			b.Evaluation = scoredEvaluation(c, b, "b", tc.Confidence, c.AsOf, fresh, tc.Impact, tc.Effort, tc.Risk)
			a.Decisions = decisions(c, a, c.AsOf)
			b.Decisions = decisions(c, b, c.AsOf)
			p := StarvationPolicy{Version: tc.History}
			status := "disabled"
			if p.Version != "" {
				p.History = []AcceptedRun{accepted(c, "a", 1), accepted(c, "b", 2)}
				status = p.Version
			}
			r := must(Select("run", must(Derive(c, []Input{b, a})), c.AsOf, p))
			keys := ranks(r)
			if len(keys) != 2 || r.Recommendations()[0].ProjectID() != tc.Winner || keys[1].Decisive != tc.Reason || keys[1].Predecessor != tc.Winner {
				t.Fatal(keys)
			}
			for _, key := range keys {
				if key.Effective != key.Base || key.Starvation != status {
					t.Fatal(key)
				}
			}
		})
	}
}

func demoInput(c Context, id domain.ProjectID) Input {
	x := Input{Project: must(domain.NewProject(id, c.Portfolio)), Version: must(domain.NewProjectVersion(domain.ProjectVersionID("version-"+id), id, "Synthetic", c.AsOf, nil))}
	actor := must(domain.NewMaintainerActor("actor"))
	if id == "candidate" {
		x.Lifecycle = must(domain.NewRegistrationLifecycleDecision("life-candidate", id, actor, "register", c.AsOf))
		x.Evaluation = evaluation(c, x, "eval-candidate", 9000, c.AsOf)
	} else {
		x.Lifecycle = must(domain.NewApprovedBootstrapLifecycleDecision(domain.LifecycleDecisionID("life-"+id), id, x.Version, actor, "bootstrap", c.AsOf, "approved", "bootstrap"))
	}
	return x
}

func TestPhaseOneDemo(t *testing.T) {
	demo := must(decodeGolden(must(os.ReadFile("testdata/orientation_v1.json")))).Demo
	c := boundedContext(demo.Now, demo.Next)
	projects := make(map[domain.ProjectID]Input)
	for _, row := range demo.Ranking {
		x := demoInput(c, row.ID)
		x.Evaluation = scoredEvaluation(c, x, domain.EvaluationVersionID("eval-"+row.ID), row.Confidence, c.AsOf, c.AsOf.AddDate(0, 0, -*row.Days), row.Impact, row.Effort, 3)
		projects[row.ID] = x
	}
	projects["missing"] = demoInput(c, "missing")
	projects["candidate"] = demoInput(c, "candidate")
	rng := rand.New(rand.NewSource(36))
	var first OrientationRun
	for trial := range 16 {
		var inputs []Input
		for _, x := range projects {
			x.Decisions = decisions(c, x, c.AsOf)
			rng.Shuffle(len(x.Decisions), func(i, j int) { x.Decisions[i], x.Decisions[j] = x.Decisions[j], x.Decisions[i] })
			inputs = append(inputs, x)
		}
		rng.Shuffle(len(inputs), func(i, j int) { inputs[i], inputs[j] = inputs[j], inputs[i] })
		r := must(Select("demo", must(Derive(c, inputs)), c.AsOf, StarvationPolicy{}))
		if trial == 0 {
			first = r
			checkDemo(t, demo, r)
		}
		if err := first.ValidateTrace(r.Trace()); err != nil || !slices.Equal(first.Recommendations(), r.Recommendations()) {
			t.Fatalf("trial %d: %v", trial, err)
		}
	}
}

// Assert the ordered machine fields independently of the rendering or sort.
func checkDemo(t *testing.T, d demoCase, r OrientationRun) {
	t.Helper()
	now, next := r.Snapshot().Bounds()
	meta, ok := r.Trace().Metadata()
	if !ok || meta.Output.ID != "demo" || r.PolicySetVersionID() != d.Set || now != d.Now || next != d.Next || len(r.Recommendations()) != 10 || len(r.Snapshot().Considered()) != 12 {
		t.Fatal("incomplete demo")
	}
	entries := r.Trace().Entries()
	take := func(id domain.ProjectID, code string, decision domain.PolicyDecisionID) domain.OrientationDetail {
		t.Helper()
		if len(entries) == 0 {
			t.Fatalf("missing %s %s", id, code)
		}
		e := entries[0]
		entries = entries[1:]
		if e.Code() != code || e.ProjectID() != id || e.DecisionID() != decision {
			t.Fatalf("got %q %q %q, want %q %q %q", e.ProjectID(), e.Code(), e.DecisionID(), id, code, decision)
		}
		if decision != "" && !slices.Contains(meta.Inputs, domain.TraceReference{Kind: "policy_decision", ID: string(decision)}) {
			t.Fatalf("missing decision %s", decision)
		}
		return e.Orientation()
	}
	rows := map[domain.ProjectID]demoRow{}
	for _, row := range d.Ranking {
		rows[row.ID] = row
	}
	ids := []domain.ProjectID{"a", "b", "c", "candidate", "d", "e", "f", "g", "h", "i", "j", "missing"}
	refs := []domain.TraceReference{{Kind: "policy_set_version", ID: string(d.Set)}}
	for i, s := range r.Snapshot().Considered() {
		id := ids[i]
		decision := func(name string) domain.PolicyDecisionID {
			return domain.PolicyDecisionID(string(id) + "-orientation." + name)
		}
		row, eligible := rows[id]
		if s.Project().ID() != id || string(s.Version().ID()) != "version-"+string(id) || string(s.Lifecycle().ID()) != "life-"+string(id) || s.Eligible() != eligible {
			t.Fatalf("wrong subject %s", id)
		}
		refs = append(refs, domain.TraceReference{Kind: "project", ID: string(id)}, domain.TraceReference{Kind: "project_version", ID: "version-" + string(id)}, domain.TraceReference{Kind: "lifecycle_decision", ID: "life-" + string(id)})
		e, present := s.Evaluation()
		if present != (id != "missing") || present && string(e.ID()) != "eval-"+string(id) {
			t.Fatalf("wrong evaluation %s", id)
		}
		if present {
			refs = append(refs, domain.TraceReference{Kind: "evaluation_version", ID: "eval-" + string(id)})
		}
		life, eval, confidence, fresh := "lifecycle_eligible", "accepted_evaluation_present", "confidence_sufficient", "evaluation_fresh"
		outcome := policy.CompositionAllowed
		if id == "candidate" {
			life = "lifecycle_ineligible"
			outcome = policy.CompositionDenied
		}
		if id == "missing" {
			eval = "missing_accepted_evaluation"
			confidence = eval
			fresh = eval
			outcome = policy.CompositionExcluded
		}
		if row.Review != "" {
			outcome = policy.CompositionReviewNeeded
			if row.Review == "evaluation_stale" {
				fresh = row.Review
			} else {
				confidence = row.Review
			}
		}
		if s.Composition().Outcome() != outcome {
			t.Fatalf("%s: %s", id, s.Composition().Outcome())
		}
		take(id, life, decision("lifecycle.eligibility"))
		take(id, eval, decision("evaluation.required"))
		take(id, confidence, decision("evaluation.confidence"))
		take(id, fresh, decision("evaluation.freshness"))
		take(id, "subject_type_not_applicable", decision("capacity.now"))
		take(id, "subject_type_not_applicable", decision("capacity.next"))
		switch id {
		case "candidate":
			for j, code := range d.Candidate {
				take(id, code, []domain.PolicyDecisionID{"", decision("lifecycle.eligibility"), ""}[j])
			}
		case "missing":
			for j, code := range d.Missing {
				take(id, code, []domain.PolicyDecisionID{"", decision("evaluation.required"), decision("evaluation.confidence"), decision("evaluation.freshness"), ""}[j])
			}
		default:
			if row.Review != "" {
				name := "evaluation.confidence"
				if row.Review == "evaluation_stale" {
					name = "evaluation.freshness"
				}
				take(id, "review_required", decision(name))
			}
			take(id, "candidate", "")
		}
	}
	var actual []domain.TraceReference
	for _, ref := range meta.Inputs {
		if ref.Kind != "policy_decision" && ref.Kind != "evidence" {
			actual = append(actual, ref)
		}
	}
	if !slices.Equal(actual, refs) {
		t.Fatalf("unexpected replay inputs: %v", actual)
	}
	take("", "ordering_v1", "")
	var previous domain.ProjectID
	for i, row := range d.Ranking {
		id := row.ID
		k := take(id, "rank", "")
		want := domain.OrientationDetail{Evaluation: domain.EvaluationVersionID("eval-" + id), Base: row.Score, Multiplier: "1", Effective: row.Score, Confidence: uint16(row.Confidence), EvidenceAsOf: fixtureContext().AsOf.AddDate(0, 0, -*row.Days), RiskReduction: 3, Effort: domain.AxisScore(row.Effort), Starvation: "disabled", Predecessor: previous, Decisive: row.Decisive}
		if k != want || r.Recommendations()[i] != must(domain.NewPlacementRecommendation(id, row.Placement)) {
			t.Fatalf("rank %d: %+v", i+1, k)
		}
		previous = id
		checkQueue := func(q domain.Placement, before, limit int, code string) {
			name := "orientation.capacity." + string(q)
			decision := domain.PolicyDecisionID(fmt.Sprintf("selection/%q/%q/%q/%q", "operation", q, id, name))
			got := take(id, code, decision)
			if got.Queue != q || got.Before != before || got.Proposed != before+1 || got.Limit != limit {
				t.Fatalf("queue %s %s: %+v", id, q, got)
			}
		}
		if row.Placement == domain.PlacementNow {
			checkQueue(domain.PlacementNow, i, 3, "capacity_satisfied")
			continue
		}
		checkQueue(domain.PlacementNow, 3, 3, "capacity_exceeded")
		if row.Placement == domain.PlacementNext {
			checkQueue(domain.PlacementNext, i-3, 2, "capacity_satisfied")
		} else {
			checkQueue(domain.PlacementNext, 2, 2, "capacity_exceeded")
		}
	}
	for _, row := range d.Ranking {
		take(row.ID, "placement_"+string(row.Placement), "")
	}
	if len(entries) != 0 {
		t.Fatal("unexpected trace suffix")
	}
}

// Only registration and approved bootstrap have domain constructors today.
// Exercise the remaining states at the shared guard and the real evaluator.
func TestLifecycleMatrix(t *testing.T) {
	for _, allow := range []bool{false, true} {
		c := configuredContext(3, 0, allow, domain.PolicyMissingInputExcludeSubject)
		for state, want := range map[domain.LifecycleState]bool{
			domain.LifecycleCandidate: false, domain.LifecycleProposed: allow, domain.LifecycleApproved: true, domain.LifecycleActive: true, domain.LifecyclePaused: true, domain.LifecycleCancelled: false, domain.LifecycleCompleted: false, domain.LifecycleArchived: false,
		} {
			d := must(policy.Evaluate(policy.Request{
				DecisionID: "life", PolicySet: c.PolicySet, InstanceID: domain.PolicyInstanceID(policy.PolicyLifecycleEligibility), OperationID: c.Operation, CreatedAt: c.AsOf,
				Context: policy.Context{Subject: must(domain.NewProjectPolicySubject("a")), LifecycleState: &state},
			}))
			expected := domain.PolicyDecisionDeny
			if want {
				expected = domain.PolicyDecisionAllow
			}
			if eligibleState(state, c.PolicySet) != want || d.Result() != expected {
				t.Fatalf("state %s, proposed enabled %v", state, allow)
			}
		}
	}
}

func TestIndeterminateMatrix(t *testing.T) {
	for behavior, want := range map[domain.PolicyMissingInputBehavior]policy.CompositionOutcome{
		domain.PolicyMissingInputExcludeSubject: policy.CompositionExcluded,
		domain.PolicyMissingInputDeny:           policy.CompositionDenied,
		domain.PolicyMissingInputRequireReview:  policy.CompositionReviewNeeded,
		domain.PolicyMissingInputFailOperation:  policy.CompositionFailed,
	} {
		c := configuredContext(3, 1, false, behavior)
		x := input(c, "a")
		x.Evaluation = nil
		x.Decisions = decisions(c, x, c.AsOf)
		s, err := Derive(c, []Input{x})
		if want == policy.CompositionFailed {
			var failure *InputError
			if !errors.As(err, &failure) || failure.Failed.Outcome() != policy.CompositionFailed || len(failure.Failed.Steps()) != 6 || failure.Failed.Steps()[1].Status() != "failed" || failure.Code != "missing_input_fail_operation" || failure.Decision != "a-orientation.evaluation.required" || len(s.Considered()) != 0 {
				t.Fatalf("fail operation: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		r := must(Select("run", s, c.AsOf, StarvationPolicy{}))
		if s.Considered()[0].Composition().Outcome() != want || len(r.Recommendations()) != 0 || !slices.ContainsFunc(r.Trace().Entries(), func(e domain.TraceEntry) bool {
			return e.Code() == "missing_input_"+string(behavior) && e.DecisionID() == "a-orientation.evaluation.required"
		}) {
			t.Fatalf("missing input %s", behavior)
		}
	}
}

func TestGoldenSoftEffects(t *testing.T) {
	c := withFactors(fixtureContext(), []int{15000, 12500})
	a, b := input(c, "a"), input(c, "b")
	b.Lifecycle = must(domain.NewRegistrationLifecycleDecision("b", "b", must(domain.NewMaintainerActor("actor")), "register", c.AsOf))
	b.Decisions = decisions(c, b, c.AsOf)
	s := must(Derive(c, []Input{a, b}))
	r := must(Select("run", s, c.AsOf, StarvationPolicy{}))
	keys := ranks(r)
	if len(keys) != 1 || keys[0].Multiplier != "15/8" || keys[0].Effective != "135/8" {
		t.Fatal(keys)
	}
	var suppressed []string
	for _, step := range s.Considered()[1].Composition().Steps() {
		if step.SuppressedByHardPolicy {
			suppressed = append(suppressed, step.ScoreMultiplierFactor)
		}
	}
	if !slices.Equal(suppressed, []string{"3/2", "5/4"}) {
		t.Fatal(suppressed)
	}
	c = withFactors(fixtureContext(), []int{20000, 20000})
	failed, err := Derive(c, []Input{input(c, "a")})
	var failure *policy.CompositionFailure
	if !errors.As(err, &failure) || failure.Code != "soft_effect_bounds" || len(failed.Considered()) != 0 {
		t.Fatalf("invalid multiplier product: %v", err)
	}
}

func TestPolicyTraceDetailV1(t *testing.T) {
	c := withFactors(boundedContext(0, 0), []int{12500})
	a, b := input(c, "a"), input(c, "b")
	b.Lifecycle = must(domain.NewRegistrationLifecycleDecision("b", "b", must(domain.NewMaintainerActor("actor")), "register", c.AsOf))
	b.Evaluation = nil
	b.Decisions = decisions(c, b, c.AsOf)
	r := must(Select("run", must(Derive(c, []Input{b, a})), c.AsOf, StarvationPolicy{}))
	if len(r.Recommendations()) != 1 || r.Recommendations()[0].Placement() != domain.PlacementLater {
		t.Fatal("relaxed zero limits")
	}
	blockers := []domain.PolicyDecisionID{"b-orientation.lifecycle.eligibility", "b-orientation.evaluation.required"}
	entries := r.Trace().Entries()
	var statuses []string
	for i, e := range entries {
		d := e.Policy()
		if d.Status == "" {
			continue
		}
		if d.Version != "1" {
			t.Fatal(d)
		}
		statuses = append(statuses, d.Status)
		switch d.Status {
		case "skipped", "suppressed_by_hard_policy":
			if e.ProjectID() != "b" || !slices.Equal(e.BlockingDecisionIDs(), blockers) {
				t.Fatal(e)
			}
			e.BlockingDecisionIDs()[0] = "changed"
			if !slices.Equal(e.BlockingDecisionIDs(), blockers) {
				t.Fatal("mutable blocker list")
			}
			if d.Status == "suppressed_by_hard_policy" {
				if d.Before != "1" || d.Factor != "5/4" || d.Proposed != "5/4" || d.Effective != "1" {
					t.Fatal(d)
				}
				entries[i] = e.WithPolicy(d, nil)
			}
		case "constrained":
			if e.DecisionID() == "" {
				t.Fatal("missing constraint identity")
			}
			if e.ProjectID() == "a" && (e.Code() != "capacity_exceeded" || e.Orientation().Proposed != 1 || e.Orientation().Limit != 0) {
				t.Fatal(e)
			}
		}
	}
	if !slices.Equal(statuses, []string{
		"evaluated", "evaluated", "evaluated", "evaluated", "evaluated", "evaluated", "evaluated",
		"constrained", "constrained", "evaluated", "evaluated", "suppressed_by_hard_policy", "evaluated", "evaluated", "skipped",
		"constrained", "constrained",
	}) {
		t.Fatal(statuses)
	}
	meta, _ := r.Trace().Metadata()
	if r.ValidateTrace(must(domain.NewCompleteTrace(c.Operation, meta, entries))) == nil {
		t.Fatal("omitted suppression causes")
	}
}
