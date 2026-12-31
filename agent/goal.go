package agent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

// A preview remains an ordinary read. A request to hold the route must pass
// both the data-update gate and discovery on every affected table.
func (r *protocolRuntime) checkGoalProposal(query string) error {
	if r.readOnly || !r.writeApproval || !profileHasAction(r.state.capabilities, CapabilityActionDataUpdate) {
		return errors.New("goal proposals need update access and a runtime with write approvals enabled")
	}
	names, err := core.GoalTargets(query)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !r.state.tablesDetailed[strings.ToLower(name)] {
			return fmt.Errorf("inspect catalog detail for %s before proposing this goal", name)
		}
	}
	return nil
}
