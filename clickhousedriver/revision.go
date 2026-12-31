package clickhousedriver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

func revisionTerms(values map[string]string, join string) (string, []any) {
	parts := make([]string, 0, len(values))
	args := make([]any, 0, len(values))
	for _, k := range slices.Sorted(maps.Keys(values)) {
		col := quoteIdent(k)
		parts = append(parts, col+" = JSONExtract(?,toTypeName("+col+"))")
		args = append(args, values[k])
	}
	return strings.Join(parts, join), args
}

// A MergeTree primary key orders rows but need not be unique. Refuse a
// duplicate key before submitting a mutation. The revision is also part
// of the actual mutation predicate so a new row lifetime cannot match it.
func (c *Conn) ReadRevisionRow(ctx context.Context, schema, table string, key map[string]string, cols []string) ([]byte, error) {
	if err := c.checkRevisionValues(ctx, schema, table, key); err != nil {
		return nil, err
	}
	fields := make([]string, len(cols))
	for i, col := range cols {
		fields[i] = "toJSONString(" + quoteIdent(col) + ")"
	}
	pred, args := revisionTerms(key, " AND ")
	rows, err := c.inner.QueryContext(ctx, "SELECT "+strings.Join(fields, ",")+" FROM "+qualified(schema, table)+" WHERE "+pred+" LIMIT 2 SETTINGS output_format_json_quote_64bit_integers=0", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	vals := make([]string, len(cols))
	dest := make([]any, len(cols))
	for i := range dest {
		dest[i] = &vals[i]
	}
	if err := rows.Scan(dest...); err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, errors.New("revision update requires a unique ClickHouse row key")
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	data := make(map[string]json.RawMessage, len(cols))
	for i, k := range cols {
		data[k] = json.RawMessage(vals[i])
	}
	return json.Marshal(data)
}

func (c *Conn) ApplyRevisionRow(ctx context.Context, schema, table string, key, compare, set map[string]string, _ string, next string) (bool, error) {
	if err := c.checkRevisionValues(ctx, schema, table, compare); err != nil {
		return false, err
	}
	if err := c.checkRevisionValues(ctx, schema, table, set); err != nil {
		return false, err
	}
	updates, args := revisionTerms(set, ", ")
	keys, pk := revisionTerms(key, " AND ")
	guard, guards := revisionTerms(compare, " AND ")
	source := qualified(schema, table)
	// MergeTree applies mutations in creation order to a part. The revision
	// and receipt live in the same physical row and are replaced together.
	_, err := c.inner.ExecContext(ctx, "ALTER TABLE "+source+" UPDATE "+updates+" WHERE "+keys+" AND "+guard+" SETTINGS mutations_sync=2", append(append(args, pk...), guards...)...)
	if err != nil {
		return false, err
	}
	var n uint64
	err = c.inner.QueryRowContext(ctx, "SELECT count() FROM "+source+" WHERE "+keys+" AND JSONHas(`_gj_revision_history`,?)", append(pk, next)...).Scan(&n)
	return n == 1, err
}

func (c *Conn) ValidateRevisionStorage(ctx context.Context, schema, table, column string, _ bool) error {
	var engine, rev, history string
	err := c.inner.QueryRowContext(ctx, "SELECT t.engine, r.type, h.type FROM system.tables t JOIN system.columns r ON t.database=r.database AND t.name=r.table JOIN system.columns h ON t.database=h.database AND t.name=h.table WHERE t.database=? AND t.name=? AND r.name=? AND h.name='_gj_revision_history'", schema, table, column).Scan(&engine, &rev, &history)
	if err != nil {
		return err
	}
	if engine != "MergeTree" && engine != "ReplicatedMergeTree" {
		return fmt.Errorf("unsupported revision table engine %s", engine)
	}
	if (rev != "String" && rev != "UUID") || history != "String" {
		return errors.New("expected String or UUID revision and String _gj_revision_history")
	}
	return nil
}

// JSONExtract supplies type defaults when a value does not fit the native
// column. Check the database's conversion before using it in a predicate or
// assignment. Round trips also keep the recorded after-image lossless.
func (c *Conn) checkRevisionValues(ctx context.Context, schema, table string, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	var terms []string
	var args []any
	names := slices.Sorted(maps.Keys(values))
	for _, name := range names {
		terms = append(terms, "toJSONString(JSONExtract(?,toTypeName("+quoteIdent(name)+")))")
		args = append(args, values[name])
	}
	actual := make([]string, len(names))
	scan := make([]any, len(names))
	for i := range actual {
		scan[i] = &actual[i]
	}
	err := c.inner.QueryRowContext(ctx, "SELECT "+strings.Join(terms, ",")+" FROM "+qualified(schema, table)+" LIMIT 1 SETTINGS output_format_json_quote_64bit_integers=0", args...).Scan(scan...)
	if err != nil {
		return err
	}
	for i, name := range names {
		if values[name] == actual[i] {
			continue
		}
		input, err := canonicalRevisionJSON(values[name])
		if err != nil {
			return err
		}
		output, err := canonicalRevisionJSON(actual[i])
		if err != nil {
			return err
		}
		if !bytes.Equal(input, output) {
			return fmt.Errorf("value for %s does not round-trip through its ClickHouse type", name)
		}
	}
	return nil
}

func canonicalRevisionJSON(raw string) ([]byte, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}
