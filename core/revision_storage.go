package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// Validate the storage supplied by the application migration during schema
// initialization. Core never creates or alters application tables at startup.
func validateRevisionStorage(db *dbContext, ti sdata.DBTable, p *RevisionPolicy) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if db.dbtype == "mongodb" || wideRevisionDB(db.dbtype) {
		conn, err := db.db.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		return conn.Raw(func(raw any) error {
			if db.dbtype == "mongodb" {
				topology, ok := raw.(interface {
					StandaloneRevisions(context.Context) (bool, error)
				})
				if !ok {
					return errors.New("source driver does not implement revision storage")
				}
				var err error
				db.singleDocumentRevisions, err = topology.StandaloneRevisions(ctx)
				return err
			}
			d, ok := raw.(interface {
				ValidateRevisionStorage(context.Context, string, string, string, bool) error
			})
			if !ok {
				return errors.New("source driver does not implement revision storage")
			}
			return d.ValidateRevisionStorage(ctx, ti.SQLSchema(), ti.SQLName(), p.Column, len(p.HistoryColumns) > 0)
		})
	}
	d := psql.NewCompiler(psql.Config{DBType: db.dbtype}).GetDialect()
	q := d.QuoteIdentifier
	tables := []string{ti.SQLName()}
	history := dialect.RevisionHistoryName(db.dbtype, ti.SQLName())
	if len(p.HistoryColumns) > 0 {
		tables = append(tables, history)
	}
	for _, name := range tables {
		switch db.dbtype {
		case "mssql":
			var one int
			if err := db.db.QueryRowContext(ctx, "SELECT 1 FROM sys.tables t JOIN sys.schemas s ON s.schema_id=t.schema_id WHERE s.name=@p1 AND t.name=@p2", ti.SQLSchema(), name).Scan(&one); err != nil {
				return err
			}
		case "oracle":
			var one int
			if err := db.db.QueryRowContext(ctx, "SELECT 1 FROM all_tables WHERE owner=:1 AND table_name=:2 AND temporary='N'", strings.ToUpper(ti.SQLSchema()), strings.ToUpper(name)).Scan(&one); err != nil {
				return err
			}
		case "mysql", "mariadb":
			var engine string
			if err := db.db.QueryRowContext(ctx, "SELECT engine FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'", ti.SQLSchema(), name).Scan(&engine); err != nil {
				return err
			}
			if !strings.EqualFold(engine, "InnoDB") {
				return fmt.Errorf("table %s must use InnoDB", name)
			}
		case "sqlite":
			var one int
			if err := db.db.QueryRowContext(ctx, "SELECT 1 FROM pragma_table_list WHERE schema=? AND name=? AND type='table'", ti.SQLSchema(), name).Scan(&one); err != nil {
				return err
			}
		case "postgres":
			var one int
			if err := db.db.QueryRowContext(ctx, "SELECT 1 FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid WHERE n.nspname=$1 AND c.relname=$2 AND c.relkind IN ('r','p')", ti.SQLSchema(), name).Scan(&one); err != nil {
				return err
			}
		}
	}
	if len(p.HistoryColumns) == 0 {
		return nil
	}
	cols := []string{"gj_change", "gj_phase", "gj_previous", "gj_undo", "gj_actor", "gj_role", "gj_scope", "gj_shape", "gj_at"}
	metaCount := len(cols)
	for _, pk := range ti.PrimaryCols {
		if !revisionIdentifier.MatchString(pk.SQLName()) || strings.HasPrefix(strings.ToLower(pk.SQLName()), "gj_") {
			return fmt.Errorf("invalid history key %s", pk.Name)
		}
		cols = append(cols, q(pk.SQLName()))
	}
	for _, name := range p.HistoryColumns {
		col, _ := ti.ColumnExists(name)
		cols = append(cols, q(col.SQLName()))
	}
	columnTypes := func(table string, names []string) ([]*sql.ColumnType, error) {
		target := q(table)
		if schema := ti.SQLSchema(); schema != "" {
			target = q(schema) + "." + target
		}
		rows, err := db.db.QueryContext(ctx, "SELECT "+strings.Join(names, ",")+" FROM "+target+" WHERE 1=0")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return rows.ColumnTypes()
	}
	stored, err := columnTypes(history, cols)
	if err != nil {
		return err
	}
	source, err := columnTypes(ti.SQLName(), cols[metaCount:])
	if err != nil {
		return err
	}
	if len(stored) != len(cols) || len(source) != len(cols)-metaCount {
		return errors.New("unexpected revision storage projection")
	}
	for i, col := range source {
		snapshot := stored[metaCount+i]
		if !strings.EqualFold(col.DatabaseTypeName(), snapshot.DatabaseTypeName()) {
			return fmt.Errorf("history field %s has type %s, expected %s", col.Name(), snapshot.DatabaseTypeName(), col.DatabaseTypeName())
		}
		if n, ok := col.Length(); ok {
			if m, known := snapshot.Length(); known && n != m {
				return fmt.Errorf("history field %s has a different length", col.Name())
			}
		}
		if prec, scale, ok := col.DecimalSize(); ok {
			if p, s, known := snapshot.DecimalSize(); known && (prec != p || scale != s) {
				return fmt.Errorf("history field %s has a different precision or scale", col.Name())
			}
		}
	}
	return nil
}
