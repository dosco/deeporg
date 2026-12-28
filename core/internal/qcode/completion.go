package qcode

import (
	"iter"
	"sort"
	"strings"
	"sync"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
	"github.com/dosco/graphjin/core/v4/internal/util"
)

// Index names only. The caller must check permissions on every candidate.
// The compiler and its indexes are replaced together on a schema reload.
type completionName[T any] struct {
	key, name string
	item      *T
}

type completionIndex[T any] []completionName[T]

func (idx completionIndex[T]) sort() {
	sort.Slice(idx, func(i, j int) bool {
		if idx[i].key != idx[j].key {
			return idx[i].key < idx[j].key
		}
		return idx[i].name < idx[j].name
	})
}

func (idx completionIndex[T]) matches(prefix string, yield func(string, *T) bool) {
	start := sort.Search(len(idx), func(i int) bool { return idx[i].key >= prefix })
	for _, entry := range idx[start:] {
		if !strings.HasPrefix(entry.key, prefix) || !yield(entry.name, entry.item) {
			return
		}
	}
}

func (co *Compiler) completionName(name string) string {
	if co.c.EnableCamelcase {
		return util.ToCamel(name)
	}
	return name
}

func (co *Compiler) indexCompletionRoots() completionIndex[sdata.DBTable] {
	tables := co.s.GetTables()
	roots := make(completionIndex[sdata.DBTable], 0, len(tables))
	add := func(name string, t *sdata.DBTable) {
		if t.Blocked || t.Type == "virtual" || (t.Type == "remote" && t.PrimaryCol.FKeyTable != "") {
			return
		}
		name = co.completionName(name)
		roots = append(roots, completionName[sdata.DBTable]{strings.ToLower(name), name, t})
	}
	for i := range tables {
		add(tables[i].Name, &tables[i])
	}
	for name, table := range co.s.GetAliases() {
		add(name, &table)
	}
	roots.sort()
	return roots
}

func (co *Compiler) MatchingRoots(prefix string) iter.Seq2[string, *sdata.DBTable] {
	return func(yield func(string, *sdata.DBTable) bool) {
		co.completionRoots().matches(prefix, yield)
	}
}

// MatchingColumns keeps small tables and the initial, unfiltered page in
// schema order. Build a prefix index only for wide tables the editor visits.
// Aliases and relationship edges share the same immutable column slice.
func (co *Compiler) MatchingColumns(cols []sdata.DBColumn, prefix string) iter.Seq2[string, *sdata.DBColumn] {
	return func(yield func(string, *sdata.DBColumn) bool) {
		if len(cols) > 64 && prefix != "" {
			co.columnIndex(cols).matches(prefix, yield)
			return
		}
		for i := range cols {
			name := co.completionName(cols[i].Name)
			if (prefix == "" || strings.HasPrefix(strings.ToLower(name), prefix)) && !yield(name, &cols[i]) {
				return
			}
		}
	}
}

func (co *Compiler) columnIndex(cols []sdata.DBColumn) completionIndex[sdata.DBColumn] {
	build, ok := co.completionColumns.Load(&cols[0])
	if !ok {
		build, _ = co.completionColumns.LoadOrStore(&cols[0], sync.OnceValue(func() completionIndex[sdata.DBColumn] {
			idx := make(completionIndex[sdata.DBColumn], len(cols))
			for i := range cols {
				name := co.completionName(cols[i].Name)
				idx[i] = completionName[sdata.DBColumn]{strings.ToLower(name), name, &cols[i]}
			}
			idx.sort()
			return idx
		}))
	}
	return build.(func() completionIndex[sdata.DBColumn])()
}

// CompletionAllowed also checks documented system roots, which can be
// blocked for execution even when their names are public.
func (co *Compiler) CompletionAllowed(role string, t sdata.DBTable, op QType, column string) bool {
	tr := co.getRole(role, t.Schema, t.Name, t.Name)
	return !tr.isBlocked(op) && (column == "" || tr.columnAllowed(&QCode{SType: op}, column))
}

func (co *Compiler) AggregateCompletionAllowed(role string, t sdata.DBTable) bool {
	tr := co.getRole(role, t.Schema, t.Name, t.Name)
	return !co.c.DisableAgg && !co.c.DisableFuncs && !tr.isFuncsBlocked()
}
