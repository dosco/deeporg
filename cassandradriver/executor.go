package cassandradriver

import (
	"context"
	"fmt"
	"math/big"
	"net"
	"reflect"
	"time"

	"github.com/gocql/gocql"
	"gopkg.in/inf.v0"
)

// gocqlExecutor implements Executor over a live *gocql.Session. It is the only
// part of the driver that touches gocql; the planner/assembler stay pure.
type gocqlExecutor struct {
	session *gocql.Session
}

func newGocqlExecutor(s *gocql.Session) *gocqlExecutor { return &gocqlExecutor{session: s} }

// Query runs a SELECT, paging by gocql PageState/PageSize, and returns rows with
// gocql-native types normalized to portable Go values.
func (e *gocqlExecutor) Query(ctx context.Context, stmt Statement) (ResultSet, error) {
	q := e.session.Query(stmt.CQL, stmt.Args...).WithContext(ctx).Idempotent(stmt.Idempotent)
	if stmt.PageSize > 0 {
		q = q.PageSize(stmt.PageSize)
	}
	if len(stmt.PageState) > 0 {
		q = q.PageState(stmt.PageState)
	}
	iter := q.Iter()
	columns, err := iter.RowData()
	if err != nil {
		_ = iter.Close()
		return ResultSet{}, fmt.Errorf("cassandradriver: query columns: %w", err)
	}
	cells := make([]nullableCQLValue, len(columns.Columns))
	for i := range cells {
		columns.Values[i] = &cells[i]
	}

	var rows []map[string]any
	// For an explicit page, stop before Scan can fetch the next page.
	for i, n := 0, iter.NumRows(); stmt.PageSize <= 0 || i < n; i++ {
		if !iter.Scan(columns.Values...) {
			break
		}
		row := make(map[string]any, len(cells))
		for i, name := range columns.Columns {
			row[name] = normalizeValue(cells[i].value)
		}
		rows = append(rows, row)
	}
	next := iter.PageState()
	if err := iter.Close(); err != nil {
		return ResultSet{}, fmt.Errorf("cassandradriver: query failed: %w", err)
	}
	page := make([]byte, len(next))
	copy(page, next) // gocql reuses its buffer; copy before it's recycled
	return ResultSet{Rows: rows, PageState: page}, nil
}

// Exec runs a write. The applied/page state of an LWT is not surfaced in v1.
func (e *gocqlExecutor) Exec(ctx context.Context, stmt Statement) (ResultSet, error) {
	q := e.session.Query(stmt.CQL, stmt.Args...).WithContext(ctx).Idempotent(stmt.Idempotent)
	if err := q.Exec(); err != nil {
		return ResultSet{}, fmt.Errorf("cassandradriver: exec failed: %w", err)
	}
	return ResultSet{}, nil
}

type nullableCQLValue struct{ value any }

func (v *nullableCQLValue) UnmarshalCQL(info gocql.TypeInfo, data []byte) error {
	// gocql's default string, integer and Boolean destinations lose the
	// distinction between NULL and the type's zero value.
	v.value = nil
	if data == nil {
		return nil
	}
	var err error
	v.value, err = info.NewWithError()
	if err != nil {
		return err
	}
	return gocql.Unmarshal(info, data, v.value)
}

// normalizeValue converts gocql-native scan types into portable Go values that
// DecodeValue (and encoding/json) understand. timestamp/blob are left for
// DecodeValue to format by column type.
func normalizeValue(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case gocql.UUID:
		return x.String()
	case net.IP:
		return x.String()
	case *inf.Dec:
		if x == nil {
			return nil
		}
		return x.String()
	case *big.Int:
		if x == nil {
			return nil
		}
		return x.String()
	case float32:
		return float64(x)
	case time.Time:
		return x
	case []byte:
		return x
	case string, bool, int, int8, int16, int32, int64, float64:
		return v
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = normalizeValue(rv.Index(i).Interface())
		}
		return out
	case reflect.Map:
		out := make(map[string]any, rv.Len())
		for _, k := range rv.MapKeys() {
			out[fmt.Sprint(normalizeValue(k.Interface()))] = normalizeValue(rv.MapIndex(k).Interface())
		}
		return out
	case reflect.Ptr:
		if rv.IsNil() {
			return nil
		}
		return normalizeValue(rv.Elem().Interface())
	default:
		return v
	}
}
