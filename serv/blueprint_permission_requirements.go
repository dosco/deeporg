package serv

import "strings"

// These are descriptions of the checks performed by standingPin and the
// workflow reader. They carry no account IDs, connector credentials or grants.
// Only the current run's successful measurement establishes a verified read.
type standingPermissionRequirement struct {
	Operation string   `json:"operation"`
	Target    string   `json:"target"`
	Fields    []string `json:"fields,omitempty"`
	Status    string   `json:"status"`
	Limit     int      `json:"daily_limit,omitempty"`
}

func (w standingWorkflow) permissionRequirements(v standingView, m standingMapping) []standingPermissionRequirement {
	data, clock := "needs_information", "needs_information"
	switch {
	case v.State == "paused" || v.State == "unknown":
		data, clock = "unavailable", "unavailable"
	case v.State == "preview" || v.Active:
		clock = "available"
		if v.Reading != nil && v.Reading.known() {
			data = "available"
		} else {
			data = "checked_at_run"
		}
	}
	rows := make([]standingPermissionRequirement, 0, len(w.Inputs)+2)
	for _, slot := range w.Inputs {
		rows = append(rows, standingPermissionRequirement{Operation: "read", Target: slot.Name, Fields: strings.Fields(slot.Fields), Status: data})
	}
	rows = append(rows, standingPermissionRequirement{Operation: "schedule", Target: "Owner schedule", Status: clock})
	if m.Count.Grant.ID != "" {
		status := "needs_approval"
		target := "One delegated record change"
		if v.Policy != nil {
			target = v.Policy.Name
			if v.Policy.Automatic {
				status = "automatic"
			}
		}
		if clock == "unavailable" || v.ActionStatus == "unavailable" {
			status = "unavailable"
		}
		rows = append(rows, standingPermissionRequirement{Operation: "update", Target: target, Status: status})
	}
	if m.Mode == "approval" {
		status := "needs_approval"
		if clock == "unavailable" || m.Connector == "" || m.Limit < 1 || m.Limit > 50 {
			status = "unavailable"
		}
		rows = append(rows, standingPermissionRequirement{Operation: "connector", Target: w.Tool, Status: status, Limit: m.Limit})
	}
	return rows
}
