package core

import "context"

// RowDataContract combines current row visibility with configured features.
// Capability flags describe the selected source and table. Actual writes
// still authorize, check preconditions and validate their operation shape.
type RowDataContract struct {
	Permissions      RowPermissions `json:"permissions"`
	RevisionRequired bool           `json:"revision_required"`
	History          bool           `json:"history"`
	Undo             bool           `json:"undo"`
	SoftDelete       bool           `json:"soft_delete"`
	AtomicChangeSet  bool           `json:"atomic_change_set"`
	RecordsEvents    bool           `json:"records_events"`
}

func (s *gstate) inspectDataContract(ctx context.Context) (RowDataContract, error) {
	permissions, err := s.inspectRowPermissions(ctx)
	out := RowDataContract{Permissions: permissions}
	if err != nil || !permissions.Visible {
		return out, err
	}
	db := s.getTargetDBCtx()
	qc := s.qcode()
	table := qc.Selects[qc.Roots[0]].Ti
	rev, configured := db.qcodeCompiler.RevisionPolicy(table.Schema, table.Name)
	out.RevisionRequired = permissions.Update && configured
	out.History = configured && len(rev.HistoryColumns) > 0
	out.Undo = permissions.Update && out.History
	if _, ok := s.gj.stateMachines[stateTarget{db.name, table.Schema, table.Name}]; ok {
		out.Undo = false
	}
	out.AtomicChangeSet = (permissions.Update || permissions.Delete) && atomicChangeSetSource(db)
	out.RecordsEvents = db.mutationEvents != nil
	_, out.SoftDelete = db.qcodeCompiler.SoftDeletePolicy(table.Schema, table.Name)
	return out, nil
}
