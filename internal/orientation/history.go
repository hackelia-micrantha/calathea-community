package orientation

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/hackelia-micrantha/calathea-community/internal/domain"
)

// StarvationV1 is an opt-in ordering policy over supplied accepted history.
// The caller supplies the authoritative records, never a mutable age counter.
const StarvationV1 = "last_accepted_active_v1"

type StarvationPolicy struct {
	Version string
	History []AcceptedRun
}
type AcceptedRun struct {
	Run         OrientationRun
	Disposition domain.OrientationDisposition
}
type priorPlacement struct {
	at          time.Time
	run         domain.OrientationRunID
	disposition domain.OrientationDispositionID
}

type historyResult struct {
	status string
	prior  map[domain.ProjectID]priorPlacement
	refs   []domain.TraceReference
}

func (p StarvationPolicy) resolve(s Snapshot, id domain.OrientationRunID) (historyResult, error) {
	if p.Version == "" && len(p.History) == 0 {
		return historyResult{status: "disabled"}, nil
	}
	if p.Version != StarvationV1 {
		return historyResult{}, fmt.Errorf("unsupported starvation policy or unversioned history")
	}
	result := historyResult{status: StarvationV1, prior: make(map[domain.ProjectID]priorPlacement)}
	history := slices.Clone(p.History)
	slices.SortFunc(history, func(a, b AcceptedRun) int {
		if c := a.Disposition.DecidedAt().UTC().Compare(b.Disposition.DecidedAt().UTC()); c != 0 {
			return c
		}
		return cmp.Compare(a.Disposition.ID(), b.Disposition.ID())
	})

	times := make(map[domain.OrientationDispositionID]time.Time)
	for _, h := range history {
		times[h.Disposition.ID()] = h.Disposition.DecidedAt().UTC()
	}
	for _, h := range history {
		r, d := h.Run, h.Disposition
		at := d.DecidedAt().UTC()
		if prev := d.Supersedes(); prev != nil {
			if when, ok := times[*prev]; ok && !when.Before(at) {
				return historyResult{}, fmt.Errorf("invalid supersession chronology")
			}
		}
		if d.OperationID() == s.context.Operation || r.ID() == "" || r.ID() == id || r.OperationID() == s.context.Operation || r.PortfolioID() != s.context.Portfolio || d.RunID() != r.ID() || !d.Disposition().AcceptsOrientation() || at.Before(r.CompletedAt()) || !at.Before(s.context.AsOf) {
			return historyResult{}, fmt.Errorf("inconsistent accepted history")
		}

		result.refs = append(result.refs, domain.TraceReference{Kind: "orientation_run", ID: string(r.ID())}, domain.TraceReference{Kind: "orientation_disposition", ID: string(d.ID())})
		placements := make(map[domain.ProjectID]domain.Placement)
		for _, rec := range r.recommendations {
			placements[rec.ProjectID()] = rec.Placement()
		}
		for _, o := range d.Overrides() {
			if _, ok := placements[o.ProjectID()]; !ok {
				return historyResult{}, fmt.Errorf("override outside prior recommendations")
			}
			placements[o.ProjectID()] = o.Placement()
		}
		for project, placement := range placements {
			if placement == domain.PlacementNow || placement == domain.PlacementNext {
				result.prior[project] = priorPlacement{at, r.ID(), d.ID()}
			}
		}
	}
	// Pairwise fallback on missing history can create comparator cycles. Apply
	// the same tie-break stages to the entire ranking.
	for _, c := range s.Candidates() {
		if _, ok := result.prior[c.project.ID()]; !ok {
			result.prior = nil
			result.status = StarvationV1 + "_incomplete"
			break
		}
	}
	return result, nil
}
