package qcode

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// suggestTableNames returns the tables role may read whose names are related
// to want. The matching rule lives in sdata so the compiler and the public API
// cannot drift apart on what counts as a near miss.
func (co *Compiler) suggestTableNames(role, want string) []string {
	return sdata.MatchTableNames(co.ParseName(want), co.tableNames(role))
}

// didYouMeanClause renders suggestions as an error suffix.
func didYouMeanClause(suggestions []string) string {
	return sdata.DidYouMeanClause(suggestions)
}

// decorateTableSuggestions applies a root-naming scheme to suggested table
// names, for dialects whose roots are not the bare table name.
func decorateTableSuggestions(names []string, decorate func(string) string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, decorate(n))
	}
	return out
}

// tableNotFoundError names the tables a missing root may have meant.
//
// Without this a model gets back only the name it already knows is wrong, so it
// guesses again: recorded runs spent an entire step budget re-asking for
// `policies` and `files` while the table sat there as `sla_policies`, and the
// file half of every cross-source task scored zero because of it. Errors that
// already name real tables — the ambiguous-schema one — are left alone.
//
// Only tables role may read are named, so a hint never gives away a table the
// caller cannot see.
func (co *Compiler) tableNotFoundError(role, name string, err error) error {
	if !errors.Is(err, sdata.ErrTableNotFound) {
		return err
	}
	if hint := sdata.TableHint(co.ParseName(name), co.tableNames(role)); hint != "" {
		return fmt.Errorf("%w%s", err, hint)
	}
	return err
}

// tableNames lists the tables role may read, for a not-found hint.
//
// A reserved gj_* root role may not read keeps its own "blocked" error when
// asked for by name, but is not suggested: naming it sent a caller to a root
// it cannot read.
func (co *Compiler) tableNames(role string) []string {
	tables := co.s.GetTables()
	names := make([]string, 0, len(tables))
	for _, t := range tables {
		if co.hiddenFromRole(role, t.Name, t, QTQuery) {
			continue
		}
		if isReservedSystemTable(t.Name) {
			if tr := co.getRole(role, t.Schema, t.Name, t.Name); tr.isBlocked(QTQuery) {
				continue
			}
		}
		names = append(names, t.Name)
	}
	return names
}

// TableHidden reports whether role must be told t does not exist: the role
// may not read it.
func (co *Compiler) TableHidden(role string, t sdata.DBTable) bool {
	return co.hiddenFromRole(role, t.Name, t, QTQuery)
}

// ReadColumnVisible reports whether a column can appear in read metadata.
func (co *Compiler) ReadColumnVisible(role string, t sdata.DBTable, col sdata.DBColumn) bool {
	rule := co.getRole(role, t.Schema, t.Name, t.Name)
	return !col.Blocked && rule.columnAllowed(&QCode{SType: QTQuery}, col.Name)
}

// findReadable looks a table up the way a root does, and reports a table role
// may not read as not found, with the same error a missing name gets.
func (co *Compiler) findReadable(role, name string) (sdata.DBTable, error) {
	t, err := co.Find("", name)
	if err != nil {
		return t, err
	}
	if co.hiddenFromRole(role, name, t, QTQuery) {
		return sdata.DBTable{}, co.s.TableNotFound("", co.trimSingularSuffix(name))
	}
	return t, nil
}

// hiddenFromRole reports whether a table must look to role as if it did not
// exist for an operation of type qt.
//
// A table marked Blocked (blocked_tables, DeepORG's own store tables) is
// hidden from everyone but the internal store role, in every mode. Under
// HideUnreadableTables, a table the role's rules block from reading is hidden
// too, unless the role may still perform qt on it (a write-only grant).
//
// Reserved gj_* system roots keep their own errors: they are documented
// surface, not tables a caller could discover. The exception is the roots
// about the server itself (gj_config, gj_security, gj_runtime): a role that
// may not read one is not told it exists.
func (co *Compiler) hiddenFromRole(role, field string, ti sdata.DBTable, qt QType) bool {
	if !ti.Blocked && (!co.c.HideUnreadableTables || (isReservedSystemTable(ti.Name) && !hiddenSystemRoot(ti.Name))) {
		return false
	}
	tr := co.getRole(role, ti.Schema, ti.Name, field)
	if ti.Blocked {
		return !tr.allowsBlockedTable(qt)
	}
	return tr.isBlocked(QTQuery) && tr.isBlocked(qt)
}

// hiddenSystemRoot reports whether a reserved system root reads as missing,
// like an ordinary table, to a role that may not read it: the server's
// configuration, security policy and runtime.
func hiddenSystemRoot(name string) bool {
	return strings.EqualFold(name, "gj_config") || strings.EqualFold(name, "gj_security") || strings.EqualFold(name, "gj_runtime")
}
