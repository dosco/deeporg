package serv

import (
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

var (
	botDefaults   = storecols.AgentProfileDefaults
	botMemoryCols = storecols.BotMemories
)

var botDefault = gql.Rows(botDefaults).Where(gql.Match(botDefaults.ID, "eq", gql.Param("v1")))
var getBotDefault = mustStoreRows(botDefault.Select(botDefaults.ProfileID))
var clearBotDefault = mustStoreRows(botDefault.Delete())
var insertBotDefault = mustStoreRows(insertColumns(botDefaults.Table, botDefaults.ID, botDefaults.ProfileID).IgnoreConflict(botDefaults.ID))
var updateBotDefault = mustStoreRows(botDefault.Update(gql.Set(botDefaults.ProfileID, gql.Param("v2"))))
var deleteBotDefaults = mustStoreRows(gql.Rows(botDefaults).Where(gql.Match(botDefaults.ProfileID, "eq", gql.Param("v1"))).Delete())

var scopedBotMemories = gql.Rows(botMemoryCols).Where(
	gql.Match(botMemoryCols.AccountID, "eq", gql.Param("v1")),
	gql.Match(botMemoryCols.OwnerID, "eq", gql.Param("v2")),
	gql.Match(botMemoryCols.BotID, "eq", gql.Param("v3")),
	gql.Match(botMemoryCols.LabelScope, "eq", gql.Param("v4")))
var listBotMemories = mustStoreRows(scopedBotMemories.OrderBy(botMemoryCols.UpdatedAt.Desc()).Limit(100).
	Select(botMemoryCols.ID, botMemoryCols.Content, botMemoryCols.UpdatedAt))
var countBotMemories = mustStoreRows(scopedBotMemories.Select(rowExpression("value0", gql.Object(gql.Arg("count", "*")))))
var insertBotMemory = mustStoreRows(insertColumns(botMemoryCols.Table, botMemoryCols.AccountID, botMemoryCols.OwnerID,
	botMemoryCols.BotID, botMemoryCols.LabelScope, botMemoryCols.ID, botMemoryCols.Content, botMemoryCols.UpdatedAt))
var deleteBotMemory = mustStoreRows(scopedBotMemories.Where(gql.Match(botMemoryCols.ID, "eq", gql.Param("v5"))).Delete())
var deleteBotMemories = mustStoreRows(gql.Rows(botMemoryCols).Where(gql.Match(botMemoryCols.BotID, "eq", gql.Param("v1"))).Delete())
var botForMemory = gql.Rows(colArtifacts).Where(gql.Match(colArtifacts.ID, "eq", gql.Param("v1")),
	gql.Match(colArtifacts.Kind, "eq", artifactKindAgentProfile)).Select(colArtifacts.ID)
var checkBotForMemory = mustStoreRows(botForMemory)
var lockBotForMemory = mustStoreRows(botForMemory.LockForUpdate())

var pinnedSkill = mustStoreRows(gql.Rows(colArtifacts).Where(
	gql.Match(colArtifacts.ID, "eq", gql.Param("v1")), gql.Match(colArtifacts.Kind, "eq", artifactKindSkill),
	gql.Match(colArtifacts.Tier, "eq", annotationTierApproved)).Select(colArtifacts.Revision, colArtifacts.Visibility, colArtifacts.AccountID))
var publishedBot = mustStoreRows(gql.Rows(colArtifacts).Where(
	gql.Match(colArtifacts.ID, "eq", gql.Param("v1")), gql.Match(colArtifacts.AccountID, "eq", gql.Param("v2")),
	gql.Match(colArtifacts.Kind, "eq", artifactKindAgentProfile), gql.Match(colArtifacts.Tier, "eq", annotationTierApproved),
	gql.Match(colArtifacts.Revision, "eq", gql.Param("v3")), gql.Match(colArtifacts.TargetRef, "eq", "")).Select(colArtifacts.OwnerID, colArtifacts.Visibility))
var botDraft = gql.Rows(colArtifacts).Where(
	gql.Match(colArtifacts.ID, "eq", gql.Param("v1")), gql.Match(colArtifacts.Revision, "eq", gql.Param("v2")),
	gql.Match(colArtifacts.TargetRef, "eq", gql.Param("v3")), gql.Match(colArtifacts.Kind, "eq", artifactKindAgentProfile))
var readBotDraft = mustStoreRows(botDraft.Select(colArtifacts.OwnerID, colArtifacts.Name, colArtifacts.Content, colArtifacts.MetadataJSON, colArtifacts.ContentHash))
var deleteBotDraft = mustStoreRows(botDraft.Delete())
var botContributorRole = mustStoreRows(gql.Rows(colWSMembers).Where(
	gql.Match(colWSMembers.ID, "eq", gql.Param("v1")), gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")),
	gql.Match(colWSMembers.Active, "eq", 1)).Select(colWSMembers.Role))
var publishBotDraft = mustStoreRows(gql.Rows(colArtifacts).Where(
	gql.Match(colArtifacts.ID, "eq", gql.Param("v8")), gql.Match(colArtifacts.Revision, "eq", gql.Param("v9")),
	gql.Match(colArtifacts.Kind, "eq", artifactKindAgentProfile), gql.Match(colArtifacts.Tier, "eq", annotationTierApproved)).
	Update(append(rowParams(colArtifacts.Name, colArtifacts.Content, colArtifacts.MetadataJSON, colArtifacts.ContentHash,
		colArtifacts.ApprovedBy, colArtifacts.ApprovedAt, colArtifacts.UpdatedAt), gql.Set(colArtifacts.Visibility, "user"))...).
	UpdateExpr(gql.Set(colArtifacts.Revision, gql.Object(gql.Arg("add", gql.List(colArtifacts.Revision, 1))))))
