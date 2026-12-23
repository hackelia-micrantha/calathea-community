package domain

// Placement is an orientation recommendation, never a lifecycle state.
type Placement string

const (
	PlacementNow   Placement = "now"
	PlacementNext  Placement = "next"
	PlacementLater Placement = "later"
	PlacementKill  Placement = "kill"
)

func (p Placement) Valid() bool {
	switch p {
	case PlacementNow, PlacementNext, PlacementLater, PlacementKill:
		return true
	default:
		return false
	}
}

// PlacementRecommendation is one immutable project recommendation within a run.
type PlacementRecommendation struct {
	projectID ProjectID
	placement Placement
}

func NewPlacementRecommendation(projectID ProjectID, placement Placement) (PlacementRecommendation, error) {
	if err := requireIdentifier("project id", string(projectID)); err != nil {
		return PlacementRecommendation{}, err
	}
	if !placement.Valid() {
		return PlacementRecommendation{}, errInvalidPlacement(placement)
	}
	return PlacementRecommendation{projectID: projectID, placement: placement}, nil
}

func (r PlacementRecommendation) ProjectID() ProjectID { return r.projectID }
func (r PlacementRecommendation) Placement() Placement { return r.placement }
