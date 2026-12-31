package dialect

import (
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// RevisionSQL describes the transaction primitives used by the guarded SQL
// plan. Dialects with a different write protocol must supply their own plan.
type RevisionSQL struct {
	TextPrefix, TextSuffix  string // compare textual revision and account identifiers by value
	CheckKeyCount           bool   // standard warehouse primary keys need not be unique
	ReadHint, LockSuffix    string
	Save, Rollback, Release string
}

func RevisionSQLFor(name string) (RevisionSQL, bool) {
	standard := RevisionSQL{Save: "SAVEPOINT ", Rollback: "ROLLBACK TO SAVEPOINT ", Release: "RELEASE SAVEPOINT "}
	switch name {
	case "postgres":
		// Cast first so citext's case-folding equality operator cannot apply.
		standard.TextPrefix, standard.TextSuffix = "CAST(", ` AS text) COLLATE "C"`
		standard.LockSuffix = " FOR UPDATE"
	case "mysql", "mariadb":
		standard.TextPrefix = "BINARY "
		standard.LockSuffix = " FOR UPDATE"
	case "sqlite":
		standard.TextSuffix = " COLLATE BINARY"
		// INSERT ... SELECT is the first statement, so SQLite gets its write
		// lock before taking the before-image.
	case "mssql":
		return RevisionSQL{TextPrefix: "CONVERT(varbinary(max),CONVERT(nvarchar(max),", TextSuffix: "))", ReadHint: " WITH (UPDLOCK, ROWLOCK)", Save: "SAVE TRANSACTION ", Rollback: "ROLLBACK TRANSACTION "}, true
	case "bigquery":
		return RevisionSQL{CheckKeyCount: true, TextPrefix: "COLLATE(", TextSuffix: ", '')"}, true
	case "snowflake":
		return RevisionSQL{CheckKeyCount: true, TextPrefix: "HEX_ENCODE(", TextSuffix: ")"}, true
	case "redshift":
		return RevisionSQL{CheckKeyCount: true}, true // Owned transaction or a single transactional script.
	case "oracle":
		// Oracle's read-consistent snapshot is validated by the conditional
		// UPDATE. A losing transaction rolls back its speculative snapshot.
		return RevisionSQL{TextPrefix: "UTL_RAW.CAST_TO_RAW(", TextSuffix: ")", Save: "SAVEPOINT ", Rollback: "ROLLBACK TO "}, true
	default:
		return RevisionSQL{}, false
	}
	return standard, true
}

// RevisionHistoryName follows Snowflake's unquoted uppercase convention
// while preserving the exact physical table name, including quoted names.
func RevisionHistoryName(db, table string) string {
	if db == "snowflake" {
		return "_GJ_REVISION_" + table
	}
	return "_gj_revision_" + table
}

// RevisionPatchRenderer binds JSON patch values that need explicit coercion.
type RevisionPatchRenderer interface {
	RenderRevisionPatch(Context, func(), sdata.DBColumn)
}

func (d *BigQueryDialect) RenderRevisionPatch(ctx Context, value func(), col sdata.DBColumn) {
	target := d.bigQueryCastType(col.Type)
	if strings.HasPrefix(target, "ARRAY<") && strings.HasSuffix(target, ">") {
		element := target[len("ARRAY<") : len(target)-1]
		if strings.HasPrefix(element, "STRUCT") || element == "JSON" {
			ctx.SetError(fmt.Errorf("revision patch for %s requires an array of scalars", col.Name))
			return
		}
		ctx.WriteString("ARRAY(SELECT CAST(_gj_value AS " + element + ") FROM UNNEST(JSON_VALUE_ARRAY(PARSE_JSON(")
		value()
		ctx.WriteString("))) AS _gj_value WITH OFFSET AS _gj_pos ORDER BY _gj_pos)")
		return
	}
	d.RenderCast(ctx, value, col.Type)
}

func (d *SnowflakeDialect) RenderRevisionPatch(ctx Context, value func(), col sdata.DBColumn) {
	// Binding JSON text to VARIANT or ARRAY otherwise stores a string.
	switch d.snowflakeCastType(col.Type) {
	case "VARIANT":
		ctx.WriteString("PARSE_JSON(")
		value()
		ctx.WriteString(")")
	case "ARRAY":
		ctx.WriteString("AS_ARRAY(PARSE_JSON(")
		value()
		ctx.WriteString("))")
	default:
		value()
	}
}

func (d *PostgresDialect) RenderRevisionPatch(ctx Context, value func(), col sdata.DBColumn) {
	if !col.Array && !strings.HasSuffix(col.Type, "[]") {
		value()
		return
	}
	// PostgreSQL's JSON record conversion handles dimensions, escaping,
	// native element types and nulls using the actual destination row type.
	table := col.OrigTable
	if table == "" {
		table = col.Table
	}
	schema := col.OrigSchema
	if schema == "" {
		schema = col.Schema
	}
	ctx.WriteString("(jsonb_populate_record(NULL::" + d.QuoteIdentifier(schema) + "." + d.QuoteIdentifier(table) + ", jsonb_build_object(")
	ctx.WriteString("'" + quoteSQLString(col.SQLName(), false) + "', CAST(")
	value()
	ctx.WriteString(" AS jsonb))))." + d.QuoteIdentifier(col.SQLName()))
}
