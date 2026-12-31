//go:build cgo

package codesql

import (
	"context"
	"database/sql"
	"strings"

	"github.com/dosco/graphjin/core/v4/gql"
)

var (
	upsertLanguage = languageMetadataStore.PrepareDocument(codeStoreDocument(gql.Rows("code_languages").
			Insert(codeValues("name", "extensions", "parser", "enabled")...).
			UpdateOnConflict([]string{"name"}, "extensions", "parser", "enabled")))
	languageIDByName = languageMetadataStore.PrepareDocument(codeStoreDocument(gql.Rows("code_languages").
				Where(codeMatch("name", 1)).Select("id")))
	upsertGrammar = languageMetadataStore.PrepareDocument(codeStoreDocument(gql.Rows("code_grammars").
			Insert(codeValues("language_id", "name", "version", "abi_version")...).
			UpdateOnConflict([]string{"language_id", "name"}, "version", "abi_version")))
	upsertQueryPack = languageMetadataStore.PrepareDocument(codeStoreDocument(gql.Rows("code_query_packs").
			Insert(codeValues("language_id", "kind", "hash", "source")...).
			UpdateOnConflict([]string{"language_id", "kind"}, "hash", "source")))
)

func (idx *indexer) upsertLanguageMetadata(ctx context.Context) error {
	return runCodeTransaction(ctx, idx.db, func(ctx context.Context, tx *sql.Tx) error {
		for _, spec := range idx.languages {
			if _, err := upsertLanguage.Exec(ctx, tx, spec.Name, strings.Join(spec.Extensions, ","), spec.ParserName, true); err != nil {
				return err
			}
			var languageID int64
			if err := languageIDByName.Row(ctx, tx, spec.Name).Scan(&languageID); err != nil {
				return err
			}
			if _, err := upsertGrammar.Exec(ctx, tx, languageID, spec.ParserName, grammarHash(spec), spec.Language.AbiVersion()); err != nil {
				return err
			}
			for _, qp := range spec.QueryPacks {
				if _, err := upsertQueryPack.Exec(ctx, tx, languageID, qp.Kind, qp.Hash, qp.Source); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
