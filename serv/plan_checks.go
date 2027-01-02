package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// One bounded, private attachment to an existing answer. A comparison never
// becomes a new message, delegation, approval, source snapshot or run event.
type planCheck struct {
	At        time.Time                `json:"at"`
	Snapshot  string                   `json:"snapshot"`
	Variation *core.ObjectiveVariation `json:"variation,omitempty"`
	Status    string                   `json:"status,omitempty"`
	Remaining int                      `json:"remaining"`
	Best      string                   `json:"best,omitempty"`
}

const maxPlanChecks = 12
const maxPlanCheckBytes = 16 * 1024

func recordPlanCheck(history []planCheck, next planCheck) ([]planCheck, string, error) {
	if len(history) > 0 && history[0].Snapshot == next.Snapshot && documentHash(history[0].Variation) == documentHash(next.Variation) {
		return history, "", nil
	}
	history = append([]planCheck{next}, history[:min(maxPlanChecks-1, len(history))]...)
	for len(history) > 0 {
		raw, err := json.Marshal(history)
		if err != nil {
			return nil, "", err
		}
		if len(raw)+3 <= maxPlanCheckBytes {
			// Preserve the bytewise compare-and-swap value if a driver
			// automatically decodes JSON-looking text on a read.
			return history, "v1:" + string(raw), nil
		}
		history = history[:len(history)-1]
	}
	return nil, "", core.ErrObjectiveVariation
}

func (s *graphjinService) planChecks(ctx context.Context, cmd planInspection, view *planInspectionView) error {
	scope := gql.And(chatArtifactMessageScope(ctx, cmd.Thread), gql.Eq("id", cmd.Message))
	rows, err := s.internalStoreRows(ctx, s.storeQuery("messages", "id plan_checks").Where(scope))
	if err != nil || len(rows) != 1 || !core.SourceAccessStillCurrent(ctx) {
		return errObjectiveUnavailable
	}
	prior := stringMapValue(rows[0], "plan_checks")
	var history []planCheck
	if prior != "" && (len(prior) > maxPlanCheckBytes || len(prior) < 3 || prior[:3] != "v1:" || json.Unmarshal([]byte(prior[3:]), &history) != nil || len(history) > maxPlanChecks) {
		return errObjectiveUnavailable
	}
	if cmd.Remember {
		variation := core.ObjectiveVariation{Limits: cmd.Variation.Limits, Unavailable: slices.Clone(view.Protection.Unavailable)}
		check := planCheck{At: time.Now().UTC(), Snapshot: view.Snapshot, Variation: &variation, Status: view.Protection.Status, Remaining: view.Protection.Remaining, Best: view.Best}
		var updated string
		history, updated, err = recordPlanCheck(history, check)
		if err != nil {
			return err
		}
		if updated != "" {
			previous := gql.IsNull("plan_checks", true)
			if prior != "" {
				previous = gql.Eq("plan_checks", prior)
			}
			// A competing tab must never silently overwrite a newer choice.
			q := s.storeQuery("messages", "id").Where(scope, previous).RequireOne().Update(gql.Values{"plan_checks": updated})
			if _, err = s.internalStoreResult(ctx, q); err != nil {
				if errors.Is(err, core.ErrMatchCount) {
					return core.ErrReviewedDataChanged
				}
				return err
			}
		}
	}
	for _, h := range history {
		// Don't disclose old keys or results after a data or access change.
		if h.Snapshot != view.Snapshot {
			h = planCheck{At: h.At}
		}
		view.History = append(view.History, h)
	}
	return nil
}
