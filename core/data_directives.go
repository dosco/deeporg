package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// These directives control execution of the entire request. Extract them once,
// before partitioning roots. The compiler still sees every ordinary directive.
type dataDirectives struct {
	goal, outcome                                                    bool
	outcomeBound                                                     *graph.Node
	outcomeOp                                                        string
	fresh, permissions, atomic, action, contract, explain, budget    bool
	maxRoots, timeoutMS, maxDatabaseCalls                            int
	history, historyAt, receipt, merge, groups, recover, coordinator *graph.Node
}

func (s *gstate) dataDirectives() (d dataDirectives, err error) {
	if s.r.document == nil && !bytes.Contains(s.r.query, []byte("@")) {
		return d, nil
	}
	op, err := s.parsedOperation()
	if err != nil {
		return d, err
	}
	var local *graph.Operation
	for i, dir := range op.Directives {
		var target **graph.Node
		var key string
		var duplicate bool
		kind := qcode.QTQuery
		switch dir.Name {
		case "outcome":
			if s.r.name == "IntrospectionQuery" || op.Name == "IntrospectionQuery" {
				return d, errOutcomeShape
			}
			duplicate, d.outcome = d.outcome, true
		case "goal":
			if s.r.name == "IntrospectionQuery" || op.Name == "IntrospectionQuery" {
				return d, errors.New("IntrospectionQuery is reserved and cannot be used with @goal")
			}
			duplicate, d.goal = d.goal, true
		case "fresh":
			duplicate, d.fresh = d.fresh, true
		case "action":
			kind = qcode.QTMutation
			duplicate, d.action = d.action, true
		case "atomic":
			kind = qcode.QTMutation
			duplicate, d.atomic = d.atomic, true
		case "contract":
			duplicate, d.contract = d.contract, true
		case "budget":
			kind = qcode.GetQType(op.Type)
			duplicate, d.budget = d.budget, true
		case "explain":
			kind = qcode.GetQType(op.Type)
			duplicate, d.explain = d.explain, true
		case "permissions":
			duplicate, d.permissions = d.permissions, true
		case "history":
			target, key = &d.history, "revision"
			duplicate = d.historyAt != nil
		case "recover":
			kind, target, key = qcode.QTMutation, &d.recover, "key"
		case "receipt":
			kind, target, key = qcode.QTMutation, &d.receipt, "key"
		case "merge":
			kind, target, key = qcode.QTMutation, &d.merge, "base"
		default:
			if local != nil {
				local.Directives = append(local.Directives, dir)
			}
			continue
		}
		if duplicate || target != nil && *target != nil || s.r.operation != kind || qcode.GetQType(op.Type) != kind {
			return d, fmt.Errorf("@%s requires one %s operation and may appear only once", dir.Name, kind)
		}
		for _, a := range dir.Args {
			switch {
			case dir.Name == "outcome" && d.outcomeBound == nil && (a.Name == "at_least" || a.Name == "at_most") && (a.Val.Type == graph.NodeNum || a.Val.Type == graph.NodeVar):
				d.outcomeBound, d.outcomeOp = a.Val, a.Name
			case target != nil && a.Name == key && *target == nil && (a.Val.Type == graph.NodeVar || a.Val.Type == graph.NodeStr):
				*target = a.Val
			case dir.Name == "history" && a.Name == "as_of" && d.historyAt == nil && (a.Val.Type == graph.NodeVar || a.Val.Type == graph.NodeStr):
				d.historyAt = a.Val
			case dir.Name == "budget" && a.Val.Type == graph.NodeNum && a.Name == "max_roots" && d.maxRoots == 0:
				value, err := strconv.Atoi(a.Val.Val)
				if err != nil || value <= 0 {
					return d, errors.New("@budget max_roots must be a positive integer")
				}
				d.maxRoots = value
			case dir.Name == "budget" && a.Val.Type == graph.NodeNum && a.Name == "timeout_ms" && d.timeoutMS == 0:
				value, err := strconv.Atoi(a.Val.Val)
				if err != nil || value <= 0 || value > 2147483647 {
					return d, errors.New("@budget timeout_ms must be a positive GraphQL Int")
				}
				d.timeoutMS = value
			case dir.Name == "budget" && a.Val.Type == graph.NodeNum && a.Name == "max_db_calls" && d.maxDatabaseCalls == 0:
				value, err := strconv.ParseInt(a.Val.Val, 10, 32)
				if err != nil || value <= 0 {
					return d, errors.New("@budget max_db_calls must be a positive GraphQL Int")
				}
				d.maxDatabaseCalls = int(value)
			case dir.Name == "recover" && a.Name == "coordinator" && d.coordinator == nil && a.Val.Type == graph.NodeStr:
				d.coordinator = a.Val
			case dir.Name == "merge" && a.Name == "groups" && d.groups == nil && (a.Val.Type == graph.NodeVar || a.Val.Type == graph.NodeList):
				d.groups = a.Val
			default:
				return d, fmt.Errorf("unexpected or invalid argument %s on @%s", a.Name, dir.Name)
			}
		}
		if dir.Name == "budget" && d.maxRoots == 0 && d.timeoutMS == 0 && d.maxDatabaseCalls == 0 {
			return d, errors.New("@budget needs max_roots, timeout_ms or max_db_calls")
		}
		if dir.Name == "history" && (d.history == nil) == (d.historyAt == nil) {
			return d, errors.New("@history needs exactly one of revision or as_of")
		}
		if target != nil && *target == nil && dir.Name != "history" {
			return d, fmt.Errorf("@%s requires %s", dir.Name, key)
		}
		if local == nil {
			copyOp := *op
			copyOp.Directives = slices.Clone(op.Directives[:i])
			local = &copyOp
		}
	}
	if local != nil {
		if d.outcome && (d.goal || len(local.Directives) != 0 || d.fresh || d.permissions || d.contract || d.explain || d.history != nil || d.historyAt != nil) {
			return d, errors.New("@outcome can only be combined with @budget")
		}
		if d.outcome && d.maxRoots > 0 && (len(op.Fields)+1)/2 > d.maxRoots {
			return d, errors.New("outcome exceeds @budget max_roots")
		}
		if d.goal && d.maxRoots > 0 && len(op.Fields) > d.maxRoots {
			return d, errors.New("goal exceeds @budget max_roots")
		}
		if d.goal && (len(local.Directives) != 0 || d.fresh || d.permissions || d.contract || d.explain || d.history != nil || d.historyAt != nil) {
			return d, errors.New("@goal can only be combined with @budget")
		}
		if d.receipt != nil && d.merge != nil {
			return d, errors.New("use @receipt and @merge on separate operations")
		}
		if d.recover != nil && (d.atomic || d.action || d.merge != nil || d.receipt != nil || d.explain || d.coordinator == nil) {
			return d, errors.New("@recover requires a literal coordinator and exclusive mutation execution")
		}
		if d.explain && (d.action || d.atomic || d.contract || d.history != nil || d.historyAt != nil || d.merge != nil || d.receipt != nil || d.permissions) {
			return d, errors.New("@explain requires an ordinary document")
		}
		if d.action && (d.atomic || d.merge != nil || d.receipt != nil) {
			return d, errors.New("declare mutation directives on the registered action document")
		}
		if d.atomic && d.merge != nil {
			return d, errors.New("@merge requires a single revision update")
		}
		s.r.document = local
	}
	return d, nil
}

func (s *gstate) dataString(node *graph.Node) (string, error) {
	var value string
	if node.Type == graph.NodeStr {
		value = node.Val
	} else if raw, ok := s.vmap[node.Val]; ok {
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", fmt.Errorf("$%s must be a string", node.Val)
		}
	} else {
		for _, def := range s.r.document.VarDef {
			if def.Name == node.Val && def.Val != nil && def.Val.Type == graph.NodeStr {
				value = def.Val.Val
				break
			}
		}
	}
	if strings.TrimSpace(value) == "" {
		return "", errors.New("data directive needs a nonempty string")
	}
	return value, nil
}

func (s *gstate) runDataOperation(ctx context.Context) (err error) {
	d, err := s.dataDirectives()
	if err != nil {
		return err
	}
	if d.maxDatabaseCalls != 0 {
		ctx, err = WithDatabaseCallBudget(ctx, d.maxDatabaseCalls)
		if err != nil {
			return err
		}
	}
	if databaseBudgetFrom(ctx) != nil {
		defer func() {
			if databaseCallDenied(ctx) && !errors.Is(err, ErrDatabaseCallBudgetExceeded) {
				err = errors.Join(err, ErrDatabaseCallBudgetExceeded)
			}
		}()
	}
	if d.maxRoots != 0 {
		var roots int
		for _, f := range s.r.document.Fields {
			if f.ParentID == -1 && f.Type != graph.FieldKeyword {
				roots++
			}
		}
		if roots > d.maxRoots {
			return fmt.Errorf("operation has %d roots and exceeds @budget max_roots: %d", roots, d.maxRoots)
		}
	}
	if d.timeoutMS != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(d.timeoutMS)*time.Millisecond)
		defer cancel()
	}
	if d.outcome {
		return s.runOutcome(ctx, d)
	}
	if d.goal {
		return s.runGoal(ctx)
	}
	if d.recover != nil {
		key, err := s.dataString(d.recover)
		if err != nil {
			return err
		}
		coordinator, err := s.dataString(d.coordinator)
		if err != nil {
			return err
		}
		return s.runRecoverableChangeSet(ctx, key, coordinator)
	}
	if d.action {
		return s.runAction(ctx, d.maxRoots)
	}
	if d.explain {
		plan, err := s.explainOperation(ctx, d.fresh)
		if err == nil {
			s.freshRead = true
			s.dataExtensions = &ResultExtensions{Plan: &plan}
		}
		return err
	}
	if d.fresh || d.permissions || d.contract || d.history != nil || d.historyAt != nil {
		s.freshRead = true
		ctx = WithoutDataCache(ctx)
	}
	if d.permissions || d.contract || d.history != nil || d.historyAt != nil || d.merge != nil {
		// The second authorized selection must use stable inputs. Restricted
		// report reads are only allowed to run the original report plan.
		if ctx.Value(reportSourceKey{}) != nil {
			return errReportRead
		}
		if rc := s.r.requestconfig; rc != nil && len(rc.Vars) > 0 {
			return errors.New("row directives require bound GraphQL variables")
		}
	}
	if d.permissions || d.contract || d.history != nil || d.historyAt != nil {
		s.dataExtensions = &ResultExtensions{}
		if d.contract {
			probe, err := newGState(ctx, s.gj, s.r)
			if err != nil {
				return err
			}
			contract, err := probe.inspectDataContract(ctx)
			if err != nil {
				return err
			}
			s.dataExtensions.Contract = &contract
			if d.permissions {
				s.dataExtensions.Permissions = &contract.Permissions
			}
		} else if d.permissions {
			probe, err := newGState(ctx, s.gj, s.r)
			if err != nil {
				return err
			}
			p, err := probe.inspectRowPermissions(ctx)
			if err != nil {
				return err
			}
			s.dataExtensions.Permissions = &p
		}
		if d.history != nil {
			token, err := s.dataString(d.history)
			if err != nil {
				return err
			}
			read, root, err := s.gj.revisionSelection(ctx, s.r)
			if err != nil {
				return err
			}
			row, err := read.readRowRevision(ctx, root, token)
			if err != nil {
				return err
			}
			s.dataExtensions.History = &row
		}
		if d.historyAt != nil {
			value, err := s.dataString(d.historyAt)
			if err != nil {
				return err
			}
			at, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				return errors.New("@history as_of requires an RFC3339 timestamp")
			}
			read, root, err := s.gj.revisionSelection(ctx, s.r)
			if err != nil {
				return err
			}
			row, err := read.readRowHistory(ctx, root, revisionRead{at: at.UTC()})
			if err != nil {
				return err
			}
			s.dataExtensions.History = &row
			s.data, err = json.Marshal(map[string]json.RawMessage{root.FieldName: row.After})
			s.dhash = sha256.Sum256(s.data)
			s.role = read.role
			if err == nil && sourceUsageObserver(ctx) != nil && !s.trustedReservedRole && !s.management {
				s.audit = &ExecutionAudit{Operation: "query"}
				s.audit.plan(read.getTargetDBCtx().name, "database", read.qcode(), false, nil)
			}
			return err
		}
	}
	if d.merge != nil {
		if err := s.prepareMerge(ctx, d); err != nil {
			return err
		}
	}
	if d.receipt != nil {
		if rc := s.r.requestconfig; rc != nil && (rc.Tx != nil || len(rc.Vars) != 0) {
			return ErrIdempotencyUnavailable
		}
		key, err := s.dataString(d.receipt)
		if err != nil {
			return err
		}
		var receipt *MutationReceipt
		ctx, receipt, err = s.gj.receiptContext(ctx, s.r, key)
		if err != nil {
			return err
		}
		s.dataExtensions = &ResultExtensions{Receipt: receipt}
	}
	if d.atomic {
		return s.runAtomicChangeSet(ctx)
	}
	return s.compileAndExecuteWrapper(ctx)
}

// Convert only id + update into a primary-key read. Compare exactly the fields
// in the supplied patch and keep the original payload for the authorized CAS.
func (s *gstate) prepareMerge(ctx context.Context, d dataDirectives) error {
	base, err := s.dataString(d.merge)
	if err != nil {
		return err
	}
	var groups [][]string
	if d.groups != nil {
		value, err := managedNodeToValue(d.groups, s.vmap)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(value)
		if err != nil || json.Unmarshal(raw, &groups) != nil || groups == nil {
			return errors.New("@merge groups must be lists of column names")
		}
		for _, group := range groups {
			if len(group) == 0 || slices.Contains(group, "") {
				return errors.New("@merge groups require nonempty column names")
			}
		}
	}
	op := s.r.document
	invalid := errors.New("@merge needs one update with id and a patch")
	if len(op.Fields) == 0 || len(op.Fields[0].Args) != 2 {
		return invalid
	}
	for _, f := range op.Fields[1:] {
		if f.ParentID == -1 {
			return invalid
		}
	}
	var id graph.Arg
	var patch json.RawMessage
	for _, a := range op.Fields[0].Args {
		switch a.Name {
		case "id":
			id = a
		case "update":
			switch a.Val.Type {
			case graph.NodeVar:
				patch = s.vmap[a.Val.Val]
			case graph.NodeObj:
				// Only column names are needed for overlap detection.
				keys := make(map[string]bool, len(a.Val.Children))
				for _, col := range a.Val.Children {
					keys[col.Name] = true
				}
				patch, err = json.Marshal(keys)
				if err != nil {
					return err
				}
			}
		}
	}
	if id.Val == nil || len(patch) == 0 {
		return invalid
	}
	read := *op
	read.Type = graph.OpQuery
	read.Fields = slices.Clone(op.Fields)
	read.Fields[0].Args = []graph.Arg{id}
	req := s.r
	req.operation, req.document, req.aschema = qcode.QTQuery, &read, nil
	state, root, err := s.gj.revisionSelection(ctx, req)
	if err != nil {
		return err
	}
	seen, err := state.mergeRevision(ctx, root, base, patch, groups)
	if err != nil {
		return err
	}
	op.Fields = slices.Clone(op.Fields)
	op.Fields[0].Args = append(slices.Clip(op.Fields[0].Args), graph.Arg{Name: "if_revision", Val: &graph.Node{Type: graph.NodeStr, Val: seen}})
	return nil
}

// Explain compiles the eventual conditional write without looking up the row
// or allocating a receipt. The token is resolved only at execution.
func (s *gstate) explainDataDirectives() error {
	d, err := s.dataDirectives()
	if err != nil || d.merge == nil {
		return err
	}
	op := s.r.document
	if len(op.Fields) == 0 {
		return errors.New("@merge needs a row update")
	}
	op.Fields = slices.Clone(op.Fields)
	op.Fields[0].Args = append(slices.Clip(op.Fields[0].Args), graph.Arg{Name: "if_revision", Val: d.merge})
	return nil
}
