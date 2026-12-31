package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// MergeConflict lists the fields that changed since the starting revision.
// It exposes field names only, under the caller's current column policy.
type MergeConflict struct {
	Fields []string
}

func (e *MergeConflict) Error() string { return "revision merge conflicts with intervening edits" }
func (e *MergeConflict) Unwrap() error { return ErrRevisionConflict }

// MergeRow applies a patch based on an older revision when all affected
// fields still equal their values at that revision. An atomic group makes
// edits to one field depend on the other fields in that group as well.
// The query selects the row by primary key and returns the revision and
// every field the caller plans to edit or group, without aliases on them.
func (g *GraphJin) MergeRow(ctx context.Context, selection string, vars json.RawMessage, rc *RequestConfig, base string, patch json.RawMessage, atomicGroups ...[]string) (*Result, error) {
	s, root, err := g.prepareRevisionSelection(ctx, selection, vars, rc)
	if err != nil {
		return nil, err
	}
	seen, err := s.mergeRevision(ctx, root, base, patch, atomicGroups)
	if err != nil {
		return nil, err
	}
	// The final edit uses the ordinary revision compare-and-set. A writer
	// that committed while we read history cannot have its changes replaced.
	op := *s.r.document
	op.Query = []byte("mutation MergeRow")
	op.Type = graph.OpMutate
	op.Name = "MergeRow"
	op.Fields = slices.Clone(op.Fields)
	supplied := cloneRawMessageMap(s.vmap)
	if supplied == nil {
		supplied = make(map[string]json.RawMessage)
	}
	seenVar := reserveMergeVar(supplied, "_gj_merge_seen")
	patchVar := reserveMergeVar(supplied, "_gj_merge_patch")
	supplied[seenVar], _ = json.Marshal(seen)
	supplied[patchVar] = patch
	op.Fields[0].Args = append(slices.Clone(op.Fields[0].Args),
		graph.Arg{Name: "if_revision", Val: &graph.Node{Type: graph.NodeVar, Val: seenVar}},
		graph.Arg{Name: "update", Val: &graph.Node{Type: graph.NodeVar, Val: patchVar}},
	)
	bound, err := json.Marshal(supplied)
	if err != nil {
		return nil, err
	}
	return g.Execute(ctx, graph.NewDocument(&op), bound, rc)
}

// CheckRowMerge checks a patch against a recorded base without writing. A host
// that must validate the merged definition can use the returned current token
// as the precondition for a subsequent IfRevision write in its own transaction.
// The host must validate against that same revision.
func (g *GraphJin) CheckRowMerge(ctx context.Context, selection string, vars json.RawMessage, rc *RequestConfig, base string, patch json.RawMessage, atomicGroups ...[]string) (string, error) {
	s, root, err := g.prepareRevisionSelection(ctx, selection, vars, rc)
	if err != nil {
		return "", err
	}
	return s.mergeRevision(ctx, root, base, patch, atomicGroups)
}

// All merge APIs use the same comparison. Only a successful comparison
// supplies the token for the final conditional update.
func (s *gstate) mergeRevision(ctx context.Context, root qcode.Select, base string, patch json.RawMessage, atomicGroups [][]string) (string, error) {
	policy, ok := s.getTargetDBCtx().qcodeCompiler.RevisionPolicy(root.Ti.Schema, root.Ti.Name)
	if !ok || len(policy.HistoryColumns) == 0 || base == "" {
		return "", ErrRevisionHistoryUnavailable
	}
	var changes map[string]json.RawMessage
	if err := json.Unmarshal(patch, &changes); err != nil || len(changes) == 0 {
		return "", errors.New("merge needs a nonempty object patch")
	}
	watched := make(map[string]bool, len(changes))
	for name := range changes {
		watched[name] = true
	}
	for _, group := range atomicGroups {
		if slices.ContainsFunc(group, func(name string) bool { _, changed := changes[name]; return changed }) {
			for _, name := range group {
				watched[name] = true
			}
		}
	}
	selected := func(name string) bool {
		found := false
		for _, field := range root.Fields {
			if field.FieldName != name {
				continue
			}
			if found || field.Type != qcode.FieldTypeCol || field.Col.Name != name || field.SkipRender != qcode.SkipTypeNone || field.FieldFilter.Exp != nil {
				return false
			}
			found = true
		}
		return found
	}
	if !selected(policy.Column) {
		return "", errors.New("merge needs the current revision field in the row selection")
	}
	for name := range watched {
		if !slices.Contains(policy.HistoryColumns, name) || !selected(name) {
			return "", fmt.Errorf("merge field %s must be selected and recorded in revision history", name)
		}
	}
	if err := s.execute(WithoutDataCache(ctx)); err != nil {
		return "", err
	}
	var response map[string]map[string]json.RawMessage
	if err := json.Unmarshal(s.data, &response); err != nil {
		return "", err
	}
	current := response[root.FieldName]
	var seen string
	if err := json.Unmarshal(current[policy.Column], &seen); err != nil || seen == "" {
		return "", errors.New("merge needs the current revision field in the row selection")
	}
	if seen != base {
		snapshot, err := s.readRowRevision(ctx, root, base)
		if err != nil {
			return "", err
		}
		var previous map[string]json.RawMessage
		if err := json.Unmarshal(snapshot.After, &previous); err != nil {
			return "", err
		}
		conflicts := []string{}
		for name := range watched {
			if !sameRevisionValue(current[name], previous[name]) {
				conflicts = append(conflicts, name)
			}
		}
		if len(conflicts) != 0 {
			slices.Sort(conflicts)
			return "", &MergeConflict{Fields: conflicts}
		}
	}
	return seen, nil
}

func reserveMergeVar(vars map[string]json.RawMessage, name string) string {
	for {
		if _, used := vars[name]; !used {
			vars[name] = nil
			return name
		}
		name += "_"
	}
}

func sameRevisionValue(a, b json.RawMessage) bool {
	canonical := func(raw json.RawMessage) []byte {
		var value any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&value) != nil {
			return nil
		}
		encoded, _ := json.Marshal(value)
		return encoded
	}
	left, right := canonical(a), canonical(b)
	return left != nil && right != nil && bytes.Equal(left, right)
}
