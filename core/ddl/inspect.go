// Package ddl plans additive migrations for a declared set of tables.
package ddl

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

// Inspector exposes catalog and row reads on the pinned migration connection.
type Inspector interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type column = core.StoreColumnDDL
type reference = core.StoreForeignKeyDDL
type index struct {
	name, columns                string
	unique, primary, unsupported bool
}

type catalog struct {
	exists  bool
	columns map[string]column
	primary string
	indexes []index
	refs    []reference
	custom  map[string]bool
}

func each(ctx context.Context, db Inspector, query string, args []any, scan func(*sql.Rows) error) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err = scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

type target struct {
	kind, schema string
}

func (t target) mysql() bool { return t.kind == "mysql" || t.kind == "mariadb" }

func (t target) inspect(ctx context.Context, db Inspector, table string) (catalog, error) {
	c := catalog{columns: make(map[string]column), custom: make(map[string]bool)}
	var err error
	switch t.kind {
	case "sqlite":
		err = c.sqlite(ctx, db, table)
	case "postgres":
		err = c.postgres(ctx, db, t.schema, table)
	case "mysql", "mariadb":
		err = c.mysql(ctx, db, table, t.kind == "mariadb")
	default:
		err = fmt.Errorf("unsupported migration dialect %q", t.kind)
	}
	if err != nil {
		return c, fmt.Errorf("inspect %s: %w", table, err)
	}
	for _, idx := range c.indexes {
		if idx.primary {
			c.primary = idx.columns
		}
	}
	return c, nil
}

func (c *catalog) sqlite(ctx context.Context, db Inspector, table string) error {
	// SQLite resolves unqualified names against temp first. Never inspect
	// main and then accidentally write to a different table on this connection.
	var shadow bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM temp.sqlite_schema WHERE name=? COLLATE NOCASE AND type IN ('table','view'))", table).Scan(&shadow); err != nil {
		return err
	}
	if shadow {
		return fmt.Errorf("temporary table shadows migration target")
	}
	var typ, definition string
	err := db.QueryRowContext(ctx, `SELECT type,coalesce(sql,'') FROM main.sqlite_schema WHERE name=? COLLATE NOCASE AND type IN ('table','view','index')`, table).Scan(&typ, &definition)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if typ != "table" || strings.HasPrefix(strings.ToUpper(definition), "CREATE VIRTUAL") {
		return fmt.Errorf("expected an ordinary table")
	}
	c.exists = true
	pk := map[int]string{}
	err = each(ctx, db, `SELECT name,type,"notnull",coalesce(dflt_value,''),pk,hidden FROM pragma_table_xinfo(?,'main') ORDER BY cid`, []any{table}, func(r *sql.Rows) error {
		var v column
		var pos, hidden int
		if err := r.Scan(&v.Name, &v.Type, &v.Required, &v.Default, &pos, &hidden); err != nil {
			return err
		}
		if pos > 0 {
			pk[pos] = v.Name
			v.Generated = strings.Contains(strings.ToUpper(definition), "AUTOINCREMENT")
		}
		if hidden != 0 {
			v.Type = "computed " + v.Type
		}
		c.columns[v.Name] = v
		return nil
	})
	if err != nil {
		return err
	}
	for i := 1; i <= len(pk); i++ {
		c.primary = appendName(c.primary, pk[i])
	}
	err = each(ctx, db, `SELECT i.name,i."unique",i.origin,i.partial,x.name,x.desc,x.coll
 FROM pragma_index_list(?,'main') i JOIN pragma_index_xinfo(i.name,'main') x
 WHERE x.key=1 ORDER BY i.name,x.seqno`, []any{table}, func(r *sql.Rows) error {
		var name, origin string
		var col, coll sql.NullString
		var unique, partial, desc bool
		if err := r.Scan(&name, &unique, &origin, &partial, &col, &desc, &coll); err != nil {
			return err
		}
		c.addIndex(name, col.String, unique, origin == "pk", partial || desc || !col.Valid || coll.String != "BINARY")
		return nil
	})
	if err != nil {
		return err
	}
	return c.foreignKeys(ctx, db, `SELECT id,"from","table","to",on_delete,on_update FROM pragma_foreign_key_list(?,'main') ORDER BY id,seq`, []any{table})
}

func (c *catalog) postgres(ctx context.Context, db Inspector, schema, table string) error {
	args := []any{schema, table}
	const from = ` FROM pg_catalog.pg_class t JOIN pg_catalog.pg_namespace n ON n.oid=t.relnamespace `
	const match = ` WHERE n.nspname=coalesce(nullif($1,''),current_schema()) AND t.relname=$2 `
	err := each(ctx, db, `SELECT t.relkind,a.attname,pg_catalog.format_type(a.atttypid,a.atttypmod),a.attnotnull,
 coalesce(pg_catalog.pg_get_expr(d.adbin,d.adrelid),''),a.attidentity<>'' `+from+
		`JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid=t.oid AND d.adnum=a.attnum`+match+
		`AND a.attnum>0 AND NOT a.attisdropped`, args, func(r *sql.Rows) error {
		var v column
		var kind string
		if err := r.Scan(&kind, &v.Name, &v.Type, &v.Required, &v.Default, &v.Generated); err != nil {
			return err
		}
		if kind != "r" {
			return fmt.Errorf("expected an ordinary table")
		}
		if strings.HasPrefix(v.Default, "nextval(") {
			v.Generated = true
			v.Default = ""
		}
		c.exists = true
		c.columns[v.Name] = v
		return nil
	})
	if err != nil || !c.exists {
		return err
	}
	err = each(ctx, db, `SELECT i.relname,x.indisunique,x.indisprimary,
 (x.indpred IS NOT NULL OR NOT x.indisvalid OR x.indoption[k.no-1]<>0 OR am.amname<>'btree'),coalesce(a.attname,'')`+from+
		`JOIN pg_catalog.pg_index x ON x.indrelid=t.oid JOIN pg_catalog.pg_class i ON i.oid=x.indexrelid
 JOIN pg_catalog.pg_am am ON am.oid=i.relam
 CROSS JOIN LATERAL unnest(x.indkey) WITH ORDINALITY AS k(num,no)
 LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.num`+match+
		`AND k.no<=x.indnkeyatts ORDER BY i.relname,k.no`, args, func(r *sql.Rows) error {
		var name, col string
		var unique, primary, unsupported bool
		if err := r.Scan(&name, &unique, &primary, &unsupported, &col); err != nil {
			return err
		}
		c.addIndex(name, col, unique, primary, unsupported || col == "")
		return nil
	})
	if err != nil {
		return err
	}
	return c.foreignKeys(ctx, db, `SELECT f.oid,a.attname,CASE WHEN p.relnamespace=t.relnamespace AND f.convalidated THEN p.relname ELSE '' END,b.attname,f.confdeltype,f.confupdtype`+from+
		`JOIN pg_catalog.pg_constraint f ON f.conrelid=t.oid JOIN pg_catalog.pg_class p ON p.oid=f.confrelid
 CROSS JOIN LATERAL unnest(f.conkey,f.confkey) WITH ORDINALITY AS k(src,dst,no)
 JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.src
 JOIN pg_catalog.pg_attribute b ON b.attrelid=p.oid AND b.attnum=k.dst`+match+
		`AND f.contype='f' ORDER BY f.oid,k.no`, args)
}

func (c *catalog) mysql(ctx context.Context, db Inspector, table string, maria bool) error {
	args := []any{table}
	err := each(ctx, db, `SELECT t.table_type,c.column_name,c.column_type,c.is_nullable='NO',c.column_default,c.extra,
 c.column_comment<>'' OR (c.collation_name IS NOT NULL AND c.collation_name<>t.table_collation)
 FROM information_schema.columns c JOIN information_schema.tables t USING(table_schema,table_name)
 WHERE c.table_schema=database() AND c.table_name=?`, args, func(r *sql.Rows) error {
		var v column
		var kind, extra string
		var def sql.NullString
		var custom bool
		if err := r.Scan(&kind, &v.Name, &v.Type, &v.Required, &def, &extra, &custom); err != nil {
			return err
		}
		if kind != "BASE TABLE" {
			return fmt.Errorf("expected an ordinary table")
		}
		c.custom[v.Name] = custom || extra != ""
		v.Generated = strings.Contains(extra, "auto_increment")
		if strings.Contains(extra, "GENERATED") && !strings.Contains(extra, "DEFAULT_GENERATED") {
			v.Type = "computed " + v.Type
		}
		if def.Valid {
			v.Default = def.String
			if maria && strings.EqualFold(v.Default, "NULL") {
				v.Default = ""
			}
			if !maria && (strings.Contains(v.Type, "char") || strings.Contains(v.Type, "text")) {
				v.Default = "'" + strings.ReplaceAll(def.String, "'", "''") + "'"
			}
		}
		c.exists = true
		c.columns[v.Name] = v
		return nil
	})
	if err != nil || !c.exists {
		return err
	}
	err = each(ctx, db, `SELECT index_name,non_unique=0,column_name,coalesce(sub_part,0),collation='D' OR index_type<>'BTREE'
 FROM information_schema.statistics WHERE table_schema=database() AND table_name=? ORDER BY index_name,seq_in_index`, args, func(r *sql.Rows) error {
		var name string
		var col sql.NullString
		var unique bool
		var unsupported sql.NullBool
		var prefix int
		if err := r.Scan(&name, &unique, &col, &prefix, &unsupported); err != nil {
			return err
		}
		if prefix > 0 {
			col.String += "(" + strconv.Itoa(prefix) + ")"
		}
		c.addIndex(name, col.String, unique, name == "PRIMARY", unsupported.Bool || !col.Valid)
		return nil
	})
	if err != nil {
		return err
	}
	return c.foreignKeys(ctx, db, `SELECT k.constraint_name,k.column_name,IF(k.referenced_table_schema=database(),k.referenced_table_name,''),k.referenced_column_name,r.delete_rule,r.update_rule
 FROM information_schema.key_column_usage k JOIN information_schema.referential_constraints r
 ON k.constraint_schema=r.constraint_schema AND k.constraint_name=r.constraint_name AND k.table_name=r.table_name
 WHERE k.table_schema=database() AND k.table_name=? ORDER BY k.constraint_name,k.ordinal_position`, args)
}

func appendName(names, name string) string {
	if names == "" {
		return name
	}
	return names + "," + name
}
func (c *catalog) addIndex(name, col string, unique, primary, bad bool) {
	i := len(c.indexes) - 1
	if i < 0 || c.indexes[i].name != name {
		c.indexes = append(c.indexes, index{name: name, unique: unique, primary: primary})
		i++
	}
	x := &c.indexes[i]
	x.columns = appendName(x.columns, col)
	x.unsupported = x.unsupported || bad
}

func action(s string) string {
	switch strings.ToLower(s) {
	case "no action", "restrict", "a", "r":
		return "restrict"
	case "cascade", "c":
		return "cascade"
	default:
		return strings.ToLower(s)
	}
}
func (c *catalog) foreignKeys(ctx context.Context, db Inspector, query string, args []any) error {
	var prev string
	return each(ctx, db, query, args, func(r *sql.Rows) error {
		var id, src, table, del, upd string
		var dst sql.NullString
		if err := r.Scan(&id, &src, &table, &dst, &del, &upd); err != nil {
			return err
		}
		if id != prev || len(c.refs) == 0 {
			rule := action(del)
			if action(upd) != "restrict" {
				rule += "/update " + action(upd)
			}
			c.refs = append(c.refs, reference{Table: table, OnDelete: rule})
			prev = id
		}
		f := &c.refs[len(c.refs)-1]
		f.Columns = appendName(f.Columns, src)
		f.References = appendName(f.References, dst.String)
		return nil
	})
}

func (c catalog) names() []string {
	var names []string
	for name := range c.columns {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
