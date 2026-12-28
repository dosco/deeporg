package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

const storedSourcesTable = "installation_sources"
const storedConfigurationFormat = 1

type storedSourceDefinition struct {
	name           string
	position       int
	sealed, digest string
}

func sourceDefinitionKey(key, name string) string {
	return DeriveStoreSecret(key, "source-definition/"+name)
}

func splitStoredSources(settings map[string]any, key string) ([]storedSourceDefinition, bool, error) {
	raw, ok := settings["sources"]
	if !ok {
		return nil, false, nil
	}
	delete(settings, "sources")
	list, _ := raw.([]any)
	sources := make([]storedSourceDefinition, 0, len(list))
	names := map[string]bool{}
	for i, entry := range list {
		source, ok := entry.(map[string]any)
		name, _ := source["name"].(string)
		if !ok || name == "" || len(name) > 191 || names[name] {
			return nil, false, errors.New("stored sources need unique names")
		}
		names[name] = true
		data, err := json.Marshal(source)
		if err != nil {
			return nil, false, err
		}
		k := sourceDefinitionKey(key, name)
		sealed, err := sealStoredConfig(k, string(data))
		if err != nil {
			return nil, false, err
		}
		sources = append(sources, storedSourceDefinition{name, i, sealed, DeriveStoreSecret(k, "source:"+string(data))})
	}
	return sources, true, nil
}

var (
	srcCols      = storecols.InstallationSources
	sourceList   = mustStoreDocument(gql.From(srcCols).Select(srcCols.SourceName, srcCols.Position, srcCols.Digest))
	sourceUpdate = mustStoreDocument(gql.From(srcCols).
			Where(srcCols.SourceName.EqParam("v4")).
			Update(storeBindings(srcCols.Position, srcCols.Digest, srcCols.SealedSource)).Returning("affected_rows"))
	sourceInsert = mustStoreDocument(gql.From(srcCols).
			Insert(storeBindings(srcCols.SourceName, srcCols.Position, srcCols.Digest, srcCols.SealedSource)).Returning("affected_rows"))
	sourceDelete = mustStoreDocument(gql.From(srcCols).
			Where(srcCols.SourceName.EqParam("v1")).Delete().Returning("affected_rows"))
)

func persistStoredSources(ctx context.Context, tx *sql.Tx, st *sqlAuthStore, sources []storedSourceDefinition) error {
	old, err := accessRows(ctx, tx, st.statement(sourceList), func(row *sql.Rows) (storedSourceDefinition, error) {
		var v storedSourceDefinition
		err := row.Scan(&v.name, &v.position, &v.digest)
		return v, err
	})
	if err != nil {
		return err
	}
	byName := make(map[string]storedSourceDefinition, len(old))
	for _, s := range old {
		byName[s.name] = s
	}
	for _, source := range sources {
		previous, exists := byName[source.name]
		delete(byName, source.name)
		if exists {
			if previous.digest == source.digest && previous.position == source.position {
				continue
			}
			_, err = st.statement(sourceUpdate).Exec(ctx, tx,
				source.position, source.digest, source.sealed, source.name)
		} else {
			_, err = st.statement(sourceInsert).Exec(ctx, tx,
				source.name, source.position, source.digest, source.sealed)
		}
		if err != nil {
			return err
		}
	}
	for name := range byName {
		if _, err := st.statement(sourceDelete).Exec(ctx, tx, name); err != nil {
			return err
		}
	}
	return nil
}

func loadStoredSources(ctx context.Context, st *sqlAuthStore, key string, version int64, count int) ([]any, error) {
	rows, err := accessRows(ctx, st.db, st.gql(`query { auth_sessions(
    as: c,
    join: [{table: installation_sources, as: s, kind: left, on: {always: true}}],
    where: {c: {kind: {eq: $v1}, id: {eq: $v2}, version: {eq: $v3}}},
    order_by: [{col: "s.position", dir: asc}]
  ) { source_name(from: s) sealed_source(from: s) } }`),
		func(row *sql.Rows) ([2]string, error) {
			var name, secret sql.NullString
			err := row.Scan(&name, &secret)
			return [2]string{name.String, secret.String}, err
		}, storedConfigKind, storedConfigID, version)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrStoredConfigChanged
	}
	if count == 0 && len(rows) == 1 && rows[0][0] == "" {
		return nil, nil
	}
	if count != len(rows) {
		return nil, errors.New("stored source definitions are incomplete")
	}
	sources := make([]any, 0, count)
	for _, row := range rows {
		clear, err := openStoredConfig(sourceDefinitionKey(key, row[0]), row[1])
		if err != nil {
			return nil, err
		}
		source := map[string]any{}
		decoder := json.NewDecoder(strings.NewReader(clear))
		decoder.UseNumber()
		if err := decoder.Decode(&source); err != nil {
			return nil, err
		}
		if source["name"] != row[0] {
			return nil, errors.New("stored source name does not match its row")
		}
		sources = append(sources, compilerRuleNumbers(source))
	}
	return sources, nil
}
