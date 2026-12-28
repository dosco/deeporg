package serv

import (
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

var (
	colGjCapabilities       = storecols.GjCapabilities
	colGjCatalogCardDetails = storecols.GjCatalogCardDetails
	colGjCatalogCards       = storecols.GjCatalogCards
	colGjCatalogMeta        = storecols.GjCatalogMeta
	colGjColumns            = storecols.GjColumns
	colGjDatabases          = storecols.GjDatabases
	colGjEdges              = storecols.GjEdges
	colGjEntrypoints        = storecols.GjEntrypoints
	colGjFunctions          = storecols.GjFunctions
	colGjIndexes            = storecols.GjIndexes
	colGjNodes              = storecols.GjNodes
	colGjRelationships      = storecols.GjRelationships
	colGjTables             = storecols.GjTables
)

var metaDatabaseInsert = mustStoreRows(insertColumns(colGjDatabases.Table, colGjDatabases.ID, colGjDatabases.Name, colGjDatabases.Type,
	colGjDatabases.IsDefault, colGjDatabases.ReadOnly,
))

var metaTableInsert = mustStoreRows(insertColumns(colGjTables.Table, colGjTables.ID, colGjTables.DatabaseName, colGjTables.SchemaNameColumn,
	colGjTables.TableNameColumn, colGjTables.Type, colGjTables.Comment, colGjTables.PrimaryKey,
	colGjTables.ColumnCount, colGjTables.TableKey, colGjTables.CodeDBRefsID,
))

var metaColumnInsert = mustStoreRows(insertColumns(colGjColumns.Table, colGjColumns.ID, colGjColumns.TableID, colGjColumns.DatabaseName,
	colGjColumns.SchemaNameColumn, colGjColumns.TableNameColumn, colGjColumns.ColumnName,
	colGjColumns.Type, colGjColumns.Array, colGjColumns.NotNull, colGjColumns.PrimaryKey,
	colGjColumns.UniqueKey, colGjColumns.Indexed, colGjColumns.IndexName, colGjColumns.DefaultValue,
	colGjColumns.Comment, colGjColumns.Ordinal, colGjColumns.TableKey, colGjColumns.ColumnKey,
	colGjColumns.CodeDBRefsID,
))

var metaRelationshipInsert = mustStoreRows(insertColumns(colGjRelationships.Table, colGjRelationships.ID, colGjRelationships.FromDatabaseName,
	colGjRelationships.FromSchemaName, colGjRelationships.FromTableName,
	colGjRelationships.FromColumnName, colGjRelationships.FromColumnID,
	colGjRelationships.ToDatabaseName, colGjRelationships.ToSchemaName, colGjRelationships.ToTableName,
	colGjRelationships.ToColumnName, colGjRelationships.ToColumnID, colGjRelationships.RelType,
	colGjRelationships.IsCrossDatabase, colGjRelationships.Source,
))

var metaFunctionInsert = mustStoreRows(insertColumns(colGjFunctions.Table, colGjFunctions.ID, colGjFunctions.DatabaseName,
	colGjFunctions.SchemaNameColumn, colGjFunctions.Name, colGjFunctions.ReturnType,
	colGjFunctions.Aggregate, colGjFunctions.Comment,
))

var metaIndexInsert = mustStoreRows(insertColumns(colGjIndexes.Table, colGjIndexes.ID, colGjIndexes.DatabaseName, colGjIndexes.SchemaNameColumn,
	colGjIndexes.TableNameColumn, colGjIndexes.ColumnName, colGjIndexes.Name, colGjIndexes.UniqueIndex,
))

var metaCardInsert = mustStoreRows(insertColumns(colGjCatalogCards.Table, colGjCatalogCards.ID, colGjCatalogCards.Kind, colGjCatalogCards.Title,
	colGjCatalogCards.Summary, colGjCatalogCards.DatabaseName, colGjCatalogCards.SchemaNameColumn,
	colGjCatalogCards.TableNameColumn, colGjCatalogCards.ColumnName, colGjCatalogCards.Source,
	colGjCatalogCards.OwnerSource, colGjCatalogCards.OwnerSourcesJSON, colGjCatalogCards.RiskLevel,
	colGjCatalogCards.Confidence, colGjCatalogCards.Sensitive, colGjCatalogCards.Sensitivity,
	colGjCatalogCards.EvidenceJSON, colGjCatalogCards.ExamplesJSON,
	colGjCatalogCards.SuggestedNextJSON, colGjCatalogCards.DetailRef, colGjCatalogCards.CreatedAt,
	colGjCatalogCards.UpdatedAt,
))

var metaCatalogMetaInsert = mustStoreRows(insertColumns(colGjCatalogMeta.Table, colGjCatalogMeta.Key, colGjCatalogMeta.Value))

var metaDetailInsert = mustStoreRows(insertColumns(colGjCatalogCardDetails.Table, colGjCatalogCardDetails.ID, colGjCatalogCardDetails.CardID,
	colGjCatalogCardDetails.Section, colGjCatalogCardDetails.Content, colGjCatalogCardDetails.DataJSON,
))

var metaNodeInsert = mustStoreRows(insertColumns(colGjNodes.Table, colGjNodes.ID, colGjNodes.Kind, colGjNodes.Name, colGjNodes.Summary,
	colGjNodes.CardID,
))

var metaEdgeInsert = mustStoreRows(insertColumns(colGjEdges.Table, colGjEdges.ID, colGjEdges.FromID, colGjEdges.ToID, colGjEdges.Kind,
	colGjEdges.Summary,
))

var metaEntrypointInsert = mustStoreRows(insertColumns(colGjEntrypoints.Table, colGjEntrypoints.ID, colGjEntrypoints.Name, colGjEntrypoints.Summary,
	colGjEntrypoints.QueryJSON, colGjEntrypoints.SuggestedNextJSON,
))

var metaCapabilityInsert = mustStoreRows(insertColumns(colGjCapabilities.Table, colGjCapabilities.ID, colGjCapabilities.Name, colGjCapabilities.Kind,
	colGjCapabilities.Summary, colGjCapabilities.InputSchemaJSON, colGjCapabilities.OutputSchemaJSON,
	colGjCapabilities.SafetyJSON,
))

var metadataSchemaClears = []core.Document{
	mustStoreRows(gql.Rows(colGjIndexes).DeleteAll()),
	mustStoreRows(gql.Rows(colGjFunctions).DeleteAll()),
	mustStoreRows(gql.Rows(colGjRelationships).DeleteAll()),
	mustStoreRows(gql.Rows(colGjColumns).DeleteAll()),
	mustStoreRows(gql.Rows(colGjTables).DeleteAll()),
	mustStoreRows(gql.Rows(colGjDatabases).DeleteAll()),
}

var metadataCatalogClears = []core.Document{
	mustStoreRows(gql.Rows(colGjCapabilities).DeleteAll()),
	mustStoreRows(gql.Rows(colGjEntrypoints).DeleteAll()),
	mustStoreRows(gql.Rows(colGjEdges).DeleteAll()),
	mustStoreRows(gql.Rows(colGjNodes).DeleteAll()),
	mustStoreRows(gql.Rows(colGjCatalogCardDetails).DeleteAll()),
	mustStoreRows(gql.Rows(colGjCatalogMeta).DeleteAll()),
	mustStoreRows(gql.Rows(colGjCatalogCards).DeleteAll()),
}
