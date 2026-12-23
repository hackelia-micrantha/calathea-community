package orientation

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
	"github.com/hackelia-micrantha/calathea-community/internal/policy"
)

const OrderingV1 = "1"

// effectiveScore owns its rational. No bounded cross-products or rounding.
type effectiveScore struct{ value *big.Rat }

func score(base domain.BaseScore, multiplier policy.ExactMultiplier) (effectiveScore, error) {
	n, d := multiplier.Numerator(), multiplier.Denominator()
	if base.Denominator() == 0 || n == nil || d == nil || n.Sign() <= 0 || d.Sign() <= 0 {
		return effectiveScore{}, fmt.Errorf("invalid exact score inputs")
	}
	v := new(big.Rat).SetFrac(new(big.Int).SetUint64(base.Numerator()), new(big.Int).SetUint64(base.Denominator()))
	return effectiveScore{v.Mul(v, new(big.Rat).SetFrac(n, d))}, nil
}

type rankKey struct {
	subject      Subject
	score        effectiveScore
	confidence   uint16
	fresh        time.Time
	risk, effort domain.AxisScore
	prior        priorPlacement
}

type comparison struct {
	order  int
	reason string
}

// Compare only immutable keys. Reasons are emitted for adjacent ranks after sorting.
func compare(a, b rankKey) comparison {
	if c := b.score.value.Cmp(a.score.value); c != 0 {
		return comparison{c, "effective_score"}
	}
	if c := cmp.Compare(b.confidence, a.confidence); c != 0 {
		return comparison{c, "confidence"}
	}
	if c := b.fresh.Compare(a.fresh); c != 0 {
		return comparison{c, "freshness"}
	}
	if c := cmp.Compare(b.risk, a.risk); c != 0 {
		return comparison{c, "risk_reduction"}
	}
	if c := cmp.Compare(a.effort, b.effort); c != 0 {
		return comparison{c, "effort"}
	}
	if c := a.prior.at.Compare(b.prior.at); c != 0 {
		return comparison{c, "starvation"}
	}
	return comparison{cmp.Compare(a.subject.project.ID(), b.subject.project.ID()), "project_id"}
}

func rank(s Snapshot, history map[domain.ProjectID]priorPlacement) ([]rankKey, error) {
	var keys []rankKey
	for _, sub := range s.Candidates() {
		e, ok := sub.Evaluation()
		if !ok {
			return nil, fmt.Errorf("missing evaluation for %q", sub.project.ID())
		}
		v, err := score(e.BaseScore(), sub.composition.ScoreMultiplier())
		if err != nil {
			return nil, err
		}
		axes := e.Axes()
		keys = append(keys, rankKey{subject: sub, score: v, confidence: e.Confidence().BasisPoints(), fresh: e.Freshness().EvidenceAsOf().UTC(), risk: axes.RiskReduction().Value(), effort: axes.Effort().Value(), prior: history[sub.project.ID()]})
	}
	slices.SortFunc(keys, func(a, b rankKey) int { return compare(a, b).order })
	return keys, nil
}
