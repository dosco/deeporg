package codesql

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

var (
	codeChangeSets = gql.Rows("code_change_sets")
	codeLocks      = gql.Rows("code_locks")

	insertChangeSet = codeStoreDocument(codeChangeSets.Insert(codeValues(
		"action", "title", "owner", "edits", "lock_tokens", "status", "diff", "errors",
		"files_changed", "files_reindexed", "created_at", "updated_at")...))
	readChangeSet = codeStoreDocument(codeChangeSets.Where(codeMatch("id", 1)).
			Select("title", "owner", "edits"))
	applyChangeSet = codeStoreDocument(codeChangeSets.Where(codeMatch("id", 8)).
			Update(codeValues("action", "status", "errors", "files_changed", "files_reindexed", "updated_at", "applied_at")...))
	failChangeSet = codeStoreDocument(codeChangeSets.Where(codeMatch("id", 5)).
			Update(codeValues("action", "status", "errors", "updated_at")...))

	insertCodeLock = codeStoreDocument(codeLocks.Insert(codeValues(
		"path", "ranges", "owner", "lease_token", "ttl_seconds", "whole_file", "status", "expires_at", "created_at", "updated_at")...))
	releaseCodeLock = codeStoreDocument(codeLocks.Where(codeMatch("id", 4)).
			Update(codeValues("action", "status", "updated_at")...))
	expireCodeLock = codeStoreDocument(codeLocks.Where(codeMatch("id", 3), codeMatch("status", 4)).
			Update(codeValues("status", "updated_at")...))
	readActiveCodeLocks = codeStoreDocument(codeLocks.Where(codeMatch("status", 1)).
				Select("id", "path", "ranges", "owner", "lease_token", "status", "expires_at", "whole_file"))

	insertCodeAudit = codeStoreDocument(gql.Rows("code_change_audit").Insert(codeValues(
		"change_set_id", "lock_id", "event", "path", "message", "details", "created_at")...))
)

// Both tables are disposable SQLite mirrors of the parsed source tree.
// Clearing either is part of rebuilding the index, never a user mutation.
var (
	clearIndexedRefs = codeStoreDocument(gql.Rows("code_db_refs").DeleteAll())
	clearPublicGraph = codeStoreDocument(gql.Rows("gj_code").DeleteAll())
)

var (
	insertIndexedFile = codeStoreDocument(gql.Rows("code_files").Insert(codeValues(
		"path", "abs_path", "language", "hash", "size", "mtime_unix",
		"indexed_at", "end_byte", "end_row", "end_col",
	)...))
	insertIndexedFileVersion = codeStoreDocument(gql.Rows("code_file_versions").Insert(codeValues(
		"file_id", "hash", "size", "mtime_unix", "grammar_hash", "query_pack_hash",
		"indexed_at",
	)...))
	insertIndexedNode = codeStoreDocument(gql.Rows("code_nodes").Insert(codeValues(
		"file_id", "parent_node_id", "ordinal", "field_name", "node_type", "grammar_name",
		"is_named", "is_extra", "has_error", "is_error", "is_missing", "start_byte",
		"end_byte", "start_row", "start_col", "end_row", "end_col", "depth",
	)...))
	insertIndexedCapture = codeStoreDocument(gql.Rows("code_captures").Insert(codeValues(
		"file_id", "node_id", "query_kind", "capture_name", "pattern_index", "text",
		"start_byte", "end_byte", "start_row", "start_col", "end_row", "end_col",
	)...))
	insertIndexedSymbol = codeStoreDocument(gql.Rows("code_symbols").Insert(codeValues(
		"file_id", "language", "kind", "name", "qualified_name", "signature",
		"doc", "node_id", "start_byte", "end_byte", "start_row", "start_col",
		"end_row", "end_col",
	)...))
	insertIndexedImport = codeStoreDocument(gql.Rows("code_imports").Insert(codeValues(
		"file_id", "language", "path", "alias", "node_id", "start_byte",
		"end_byte", "start_row", "start_col", "end_row", "end_col",
	)...))
	insertIndexedReference = codeStoreDocument(gql.Rows("code_refs").Insert(codeValues(
		"file_id", "name", "kind", "node_id", "start_byte", "end_byte",
		"start_row", "start_col", "end_row", "end_col",
	)...))
	insertIndexedDoc = codeStoreDocument(gql.Rows("code_docs").Insert(codeValues(
		"file_id", "text", "node_id", "start_row", "start_col",
	)...))
	insertIndexedScope = codeStoreDocument(gql.Rows("code_scopes").Insert(codeValues(
		"file_id", "kind", "node_id", "start_byte", "end_byte", "start_row",
		"start_col", "end_row", "end_col",
	)...))
	insertIndexedLocal = codeStoreDocument(gql.Rows("code_locals").Insert(codeValues(
		"file_id", "name", "kind", "node_id", "start_byte", "end_byte",
		"start_row", "start_col", "end_row", "end_col",
	)...))
	insertIndexedTextChunk = codeStoreDocument(gql.Rows("code_file_text_chunks").Insert(codeValues(
		"file_id", "chunk_index", "text", "start_byte", "end_byte",
	)...))
	insertIndexedParseError = codeStoreDocument(gql.Rows("code_parse_errors").Insert(codeValues(
		"path", "language", "message", "created_at",
	)...))
	insertIndexStatus = codeStoreDocument(gql.Rows("code_index_status").Insert(codeValues(
		"root", "cache_path", "started_at",
	)...))
	insertIndexedDBRef = codeStoreDocument(gql.Rows("code_db_refs").Insert(codeValues(
		"file_id", "symbol_id", "database_name", "schema_name", "table_name", "column_name",
		"table_key", "column_key", "ref_kind", "confidence", "evidence", "source_text",
		"start_byte", "end_byte", "start_row", "start_col", "end_row", "end_col",
		"resolved", "ambiguous",
	)...))
)

var (
	finishIndexStatus = codeStoreDocument(gql.Rows("code_index_status").Where(codeMatch("id", 9)).
				Update(codeValues("finished_at", "files_seen", "files_added", "files_changed", "files_deleted", "files_skipped", "parse_errors", "error")...))
	listIndexedPaths     = codeStoreDocument(gql.Rows("code_files").Where(gql.Match("is_virtual", "eq", false)).Select("path"))
	insertIndexedEdge    = codeStoreDocument(gql.Rows("code_edges").Insert(codeValues("file_id", "ref_id", "kind", "confidence")...))
	insertTreeParseError = codeStoreDocument(gql.Rows("code_parse_errors").
				InsertFrom(gql.Rows("code_files").As("f").Where(codeMatch("id", 6)),
			gql.Set("file_id", gql.Param("v1")), gql.Set("path", gql.Ref("f", "path")), gql.Set("language", gql.Ref("f", "language")),
			gql.Set("message", gql.Param("v2")), gql.Set("start_row", gql.Param("v3")),
			gql.Set("start_col", gql.Param("v4")), gql.Set("created_at", gql.Param("v5"))))
	readIndexedDBRefs = codeStoreDocument(gql.Rows("code_db_refs").
				Select("id", "database_name", "schema_name", "table_name", "column_name", "ref_kind", "confidence", "evidence", "source_text", "start_byte", "end_byte"))
	updateIndexedDBRef = codeStoreDocument(gql.Rows("code_db_refs").Where(codeMatch("id", 9)).
				Update(codeValues("database_name", "schema_name", "table_name", "column_name", "table_key", "column_key", "resolved", "ambiguous")...))
)

var (
	listIndexedFileIDs = codeStoreDocument(gql.Rows("code_files").As("file").
				Where(gql.AnyOf(codeMatch("path", 1), gql.Exists(gql.Rows("code_files").As("parent").
					Where(codeMatch("path", 1), gql.Match("id", "eq", gql.Ref("file", "parent_file_id")))))).
				Select("id"))
	deleteVirtualInjection = codeStoreDocument(gql.Rows("code_injections").Where(codeMatch("virtual_file_id", 1)).Delete())
	deleteIndexedFileRow   = codeStoreDocument(gql.Rows("code_files").Where(codeMatch("id", 1)).Delete())

	insertVirtualFile = codeStoreDocument(gql.Rows("code_files").Insert(codeValues(
		"path", "abs_path", "language", "hash", "size", "mtime_unix", "indexed_at", "is_virtual",
		"parent_file_id", "start_byte", "end_byte", "start_row", "end_row")...))
	insertVirtualParseError = codeStoreDocument(gql.Rows("code_parse_errors").Insert(codeValues(
		"file_id", "path", "language", "message", "start_row", "start_col", "created_at")...))
	insertVirtualInjection = codeStoreDocument(gql.Rows("code_injections").Insert(codeValues(
		"file_id", "virtual_file_id", "language", "content", "start_byte", "end_byte", "start_row", "start_col", "end_row", "end_col")...))
)

var (
	indexedFileSnapshot = codeStoreDocument(gql.Rows("code_files").As("file").
				Join("left", "code_file_versions", "version",
			gql.At("version", gql.Match("file_id", "eq", gql.Ref("file", "id"))),
			gql.Arg("not", gql.Object(gql.Exists(gql.Rows("code_file_versions").As("newer").
				Where(gql.Match("file_id", "eq", gql.Ref("file", "id")),
					gql.Match("id", "gt", gql.Ref("version", "id"))))))).
		Where(gql.At("file", codeMatch("path", 1), gql.Match("is_virtual", "eq", false))).
		Select(gql.Field("id").Arg("from", gql.Enum("file")), gql.Field("hash").Arg("from", gql.Enum("file")),
			gql.Field("size").Arg("from", gql.Enum("file")), gql.Field("mtime_unix").Arg("from", gql.Enum("file")),
			gql.Field("query_pack_hash").Arg("expr", gql.Object(gql.Arg("coalesce", gql.List(gql.Ref("version", "query_pack_hash"), "")))),
			gql.Field("grammar_hash").Arg("expr", gql.Object(gql.Arg("coalesce", gql.List(gql.Ref("version", "grammar_hash"), ""))))))

	nearestIndexedSymbol = codeStoreDocument(gql.Rows("code_symbols").
				Where(codeMatch("file_id", 1), gql.Match("start_byte", "lte", gql.Param("v2")), gql.Match("end_byte", "gte", gql.Param("v2"))).
				Select("id", gql.Field("distance").As("distance").
					Arg("expr", gql.Object(gql.Arg("sub", gql.List(gql.Enum("end_byte"), gql.Enum("start_byte")))))).
				OrderBy(gql.Asc("distance")).Limit(1))
)

func codeStoreDocument(query gql.RowQuery) core.Document {
	document, err := query.Build()
	if err != nil {
		panic(err)
	}
	return document
}

func codeValues(columns ...string) []gql.Argument {
	args := make([]gql.Argument, len(columns))
	for i, name := range columns {
		args[i] = gql.Set(name, gql.Param("v"+strconv.Itoa(i+1)))
	}
	return args
}

func codeMatch(column string, position int) gql.Argument {
	return gql.Match(column, "eq", gql.Param("v"+strconv.Itoa(position)))
}

func (m *Managed) execStore(ctx context.Context, doc core.Document, args ...any) (sql.Result, error) {
	if m == nil || m.DB == nil {
		return nil, errors.New("codesql managed database is not open")
	}
	if m.writeMu != nil {
		m.writeMu.Lock()
		defer m.writeMu.Unlock()
	}
	return m.store.PrepareDocument(doc).Exec(ctx, m.DB, args...)
}

func runCodeTransaction(ctx context.Context, db *sql.DB, change func(context.Context, *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	return core.RunCacheTransaction(ctx, tx, func(ctx context.Context) error {
		return change(ctx, tx)
	})
}
