package cassandradriver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gocql/gocql"
)

func revisionIdent(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }
func revisionTerms(values map[string]string, join string) (string, []any) {
	parts := make([]string, 0, len(values))
	args := make([]any, 0, len(values))
	for _, k := range slices.Sorted(maps.Keys(values)) {
		parts = append(parts, revisionIdent(k)+" = fromJson(?)")
		args = append(args, values[k])
	}
	return strings.Join(parts, join), args
}

func revisionConditions(values map[string]string) (string, []any) {
	parts := make([]string, 0, len(values))
	args := make([]any, 0, len(values))
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if values[k] == "null" {
			parts = append(parts, revisionIdent(k)+" = null")
		} else {
			parts = append(parts, revisionIdent(k)+" = fromJson(?)")
			args = append(args, values[k])
		}
	}
	return strings.Join(parts, " AND "), args
}

// ReadRevisionRow returns Cassandra's own JSON representation for a full key.
// The subsequent LWT rechecks the version, including on another coordinator.
func (c *Conn) ReadRevisionRow(ctx context.Context, schema, table string, key map[string]string, cols []string) ([]byte, error) {
	names := make([]string, len(cols))
	for i, k := range cols {
		names[i] = revisionIdent(k)
	}
	pred, args := revisionTerms(key, " AND ")
	var row string
	err := c.session.Query("SELECT JSON "+strings.Join(names, ",")+" FROM "+revisionIdent(schema)+"."+revisionIdent(table)+" WHERE "+pred, args...).WithContext(ctx).Consistency(gocql.Quorum).Scan(&row)
	if errors.Is(err, gocql.ErrNotFound) {
		return nil, sql.ErrNoRows
	}
	return []byte(row), err
}

func (c *Conn) ApplyRevisionRow(ctx context.Context, schema, table string, key, compare, set map[string]string, _ string, _ string) (bool, error) {
	ti, err := c.revisionTable(schema, table)
	if err != nil {
		return false, err
	}
	if err := requireCassandraRowCondition(ti, compare); err != nil {
		return false, err
	}
	for name := range set {
		col := ti.Columns[name]
		if col == nil || col.Kind != gocql.ColumnRegular {
			return false, fmt.Errorf("revision assignment requires a regular column: %s", name)
		}
	}
	updates, args := revisionTerms(set, ", ")
	pred, pk := revisionTerms(key, " AND ")
	guard, guards := revisionConditions(compare)
	if len(compare) == 0 {
		guard = "EXISTS"
	}
	q := "UPDATE " + revisionIdent(schema) + "." + revisionIdent(table) + " SET " + updates + " WHERE " + pred + " IF " + guard
	return c.session.Query(q, append(append(args, pk...), guards...)...).WithContext(ctx).Consistency(gocql.Quorum).SerialConsistency(gocql.Serial).MapScanCAS(map[string]any{})
}

// DeleteRevisionRow checks the key and observed values in the same LWT.
func (c *Conn) DeleteRevisionRow(ctx context.Context, schema, table string, key, compare map[string]string) (bool, error) {
	pred, pk := revisionTerms(key, " AND ")
	base := "DELETE FROM " + revisionIdent(schema) + "." + revisionIdent(table) + " WHERE " + pred
	query, args := base+" IF EXISTS", pk
	if len(compare) != 0 {
		ti, err := c.revisionTable(schema, table)
		if err != nil {
			return false, err
		}
		if err := requireCassandraRowCondition(ti, compare); err != nil {
			return false, err
		}
		guard, values := revisionConditions(compare)
		query, args = base+" IF "+guard, append(pk, values...)
	}
	return c.session.Query(query, args...).WithContext(ctx).Consistency(gocql.Quorum).SerialConsistency(gocql.Serial).MapScanCAS(map[string]any{})
}

func (c *Conn) revisionTable(schema, table string) (*gocql.TableMetadata, error) {
	metadata, err := c.session.KeyspaceMetadata(schema)
	if err != nil {
		return nil, err
	}
	ti := metadata.Tables[table]
	if ti == nil {
		return nil, fmt.Errorf("missing revision table %s", table)
	}
	return ti, nil
}

func requireCassandraRowCondition(table *gocql.TableMetadata, compare map[string]string) error {
	if len(compare) == 0 {
		return nil // IF EXISTS supplies the row check.
	}
	// CQL cannot combine IF EXISTS with column conditions for the same row.
	// NULL and static partition values can match even without the target row.
	for name, value := range compare {
		if col := table.Columns[name]; col != nil && col.Kind == gocql.ColumnRegular && value != "null" {
			return nil
		}
	}
	return errors.New("Cassandra guarded write needs a non-null comparison on a regular column")
}

func (c *Conn) ValidateRevisionStorage(ctx context.Context, schema, table, column string, history bool) error {
	var typ, kind string
	check := func(name string) error {
		return c.session.Query("SELECT type, kind FROM system_schema.columns WHERE keyspace_name=? AND table_name=? AND column_name=?", schema, table, name).WithContext(ctx).Scan(&typ, &kind)
	}
	if err := check(column); err != nil {
		return err
	}
	if (typ != "text" && typ != "varchar" && typ != "uuid") || kind != "regular" {
		return fmt.Errorf("revision column must be a regular text or UUID column")
	}
	if !history {
		return nil
	}
	if err := check("_gj_revision_history"); err != nil {
		return err
	}
	if (typ != "text" && typ != "varchar") || kind != "regular" {
		return errors.New("_gj_revision_history must be a regular text column")
	}
	return nil
}
