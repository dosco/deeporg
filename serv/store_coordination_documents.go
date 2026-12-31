package serv

import (
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

var (
	colArtifacts      = storecols.Artifacts
	colChatReceipts   = storecols.ChatReceipts
	colReceiptCleanup = storecols.ChatReceiptCleanup
	colMessages       = storecols.Messages
	colRuns           = storecols.Runs
	colThreads        = storecols.Threads
)

var privateDeleteIdleThread = mustStoreRows(gql.Rows(colThreads).
	Where(gql.Match(colThreads.ID, "eq", gql.Param("v1")),
		gql.Match(colThreads.AccountID, "eq", gql.Param("v2")),
		gql.Match(colThreads.OwnerID, "eq", gql.Param("v3")),
		gql.Match(colThreads.ActiveRunID, "eq", "")).
	Delete())

// The target of a DELETE has no alias. Resolve its physical name from
// the installation schema so the subquery can refer to the outer row.
func privateDeleteThreadEvents(outer string) (core.Document, error) {
	events := storecols.RunEvents
	return gql.Rows(events).Where(gql.Exists(gql.Rows(colRuns).As("r").
		Where(gql.Match(colRuns.ThreadID, "eq", gql.Param("v1")),
			gql.Match(colRuns.ID, "eq", gql.Ref(outer, events.RunID))))).Delete().Build()
}

// The receipt and the run journal can live in different databases. Execute
// receipt writes on the same transaction as the corresponding source change.
var privateDeleteReceipt = mustStoreRows(gql.Rows(colChatReceipts).
	Where(
		// Use the index and retain the exact comparison on case-insensitive stores.
		gql.Set(colChatReceipts.ID, gql.Object(gql.Arg("eq", gql.Param("v1")), gql.Arg("exact", gql.Param("v1")))),
		gql.Match(colChatReceipts.Proof, "exact", gql.Param("v2")),
	).Delete())

var privateLockRun = mustStoreRows(gql.Rows(colRuns).
	Where(gql.Match(colRuns.ID, "eq", gql.Param("v1"))).
	UpdateExpr(gql.Set(colRuns.Replica, colRuns.Replica)))

var journalByKey = gql.Rows(authCols).
	Where(gql.Match(authCols.Kind, "eq", gql.Param("v1")), gql.Match(authCols.ID, "eq", gql.Param("v2")))

var privateStepData = mustStoreRows(journalByKey.
	Select(authCols.StateKey, authCols.Data))

var privateMarkPending = mustStoreRows(journalByKey.
	Update(gql.Set(authCols.StateKey, "pending")))

var privatePriorStep = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v1")),
		gql.Match(authCols.LookupKey, "eq", gql.Param("v2")),
		gql.Match(authCols.StateKey, "eq", gql.Param("v3")),
	).Limit(1).
	Select(rowExpression("value0", 1)))

var privateInsertStep = mustStoreRows(insertColumns(authCols.Table, authCols.Kind, authCols.ID, authCols.LookupKey, authCols.StateKey, authCols.Data))

var privateSetStepState = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v2")), gql.Match(authCols.ID, "eq", gql.Param("v3")),
		gql.Match(authCols.StateKey, "eq", "pending"),
	).
	Update(rowParams(authCols.StateKey)...))

var privateSaveStep = mustStoreRows(gql.Rows(authCols).
	Where(gql.Match(authCols.Kind, "eq", gql.Param("v3")), gql.Match(authCols.ID, "eq", gql.Param("v4"))).
	Update(rowParams(authCols.StateKey, authCols.Data)...))

var privateClaimThread = mustStoreRows(gql.Rows(colThreads).
	Where(
		gql.Match(colThreads.ID, "eq", gql.Param("v6")), gql.Match(colThreads.ActiveRunID, "eq", ""),
		gql.Match(colThreads.Status, "eq", "open"), gql.Match(colThreads.Profile, "eq", gql.Param("v7")),
	).
	Update(
		rowParams(colThreads.ActiveRunID, colThreads.UpdatedAt, colThreads.LastSeenAt, colThreads.LastMessageAt)...,
	).
	UpdateExpr(
		gql.Set(colThreads.Title,
			rowCase(gql.Param("v5"), colThreads.Title, gql.Match(colThreads.Title, "eq", "")),
		),
	))

var privateStepExists = mustStoreRows(journalByKey.
	Select(rowExpression("value0", 1)))

var privateInsertEvent = mustStoreRows(insertColumns(authCols.Table, authCols.Kind, authCols.ID, authCols.LookupKey, authCols.Data))

var privateRenewRun = mustStoreRows(gql.Rows(colRuns).
	Where(
		gql.Match(colRuns.ID, "eq", gql.Param("v2")),
		gql.Match(colRuns.Replica, "eq", gql.Param("v3")),
		gql.AnyOf(
			gql.Match(colRuns.Status, "eq", "running"), gql.Match(colRuns.Status, "eq", "cancel_requested"),
		),
	).
	Update(rowParams(colRuns.LeaseUntilMs)...))

var privateCountSteps = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v1")),
		gql.Match(authCols.LookupKey, "eq", gql.Param("v2")),
		gql.AnyOf(
			gql.Match(authCols.StateKey, "eq", "pending"), gql.Match(authCols.StateKey, "like", "proof:%"),
		),
	).
	Select(rowExpression("value0", gql.Object(gql.Arg("count", "*")))))

var privateDeleteRun = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Arg("or", gql.List(
			gql.Object(
				gql.Match(authCols.Kind, "eq", gql.Param("v1")), gql.Match(authCols.ID, "eq", gql.Param("v2")),
			),
			gql.Object(
				gql.AnyOf(
					gql.Match(authCols.Kind, "eq", gql.Param("v3")), gql.Match(authCols.Kind, "eq", gql.Param("v4")),
					gql.Match(authCols.Kind, "eq", gql.Param("v6")),
				),
				gql.Match(authCols.LookupKey, "eq", gql.Param("v5")),
			),
		)),
	).Delete())

var privateChangeReceipt = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v3")), gql.Match(authCols.ID, "eq", gql.Param("v4")),
		gql.Match(authCols.LookupKey, "eq", gql.Param("v5")),
		gql.Match(authCols.StateKey, "eq", gql.Param("v6")),
	).
	Update(rowParams(authCols.StateKey, authCols.Data)...))

var privateWriteReceipt = mustStoreRows(insertColumns(colChatReceipts.Table, colChatReceipts.ID, colChatReceipts.Proof, colChatReceipts.CreatedAt))

var privateAdvanceReceipt = mustStoreRows(gql.Rows(colChatReceipts).
	Where(
		gql.Set(colChatReceipts.ID, gql.Object(gql.Arg("eq", gql.Param("v2")), gql.Arg("exact", gql.Param("v2")))),
		gql.Match(colChatReceipts.Proof, "exact", gql.Param("v3")),
	).Update(rowParams(colChatReceipts.Proof)...))

var privateConfirmCleanup = mustStoreRows(gql.Rows(colReceiptCleanup).
	Where(
		gql.Match(colReceiptCleanup.ID, "eq", gql.Param("v2")),
		gql.Match(colReceiptCleanup.RunID, "eq", gql.Param("v3")),
		gql.Match(colReceiptCleanup.Proof, "eq", gql.Param("v4")),
		gql.Match(colReceiptCleanup.Ready, "eq", 0),
	).Update(rowParams(colReceiptCleanup.Proof)...))

var privateWrittenReceipts = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v1")),
		gql.Match(authCols.LookupKey, "eq", gql.Param("v2")),
		gql.Match(authCols.StateKey, "like", "proof:%"),
	).
	Select(authCols.ID, authCols.StateKey, authCols.Data))

var privateReadReceipt = mustStoreRows(gql.Rows(colChatReceipts).
	Where(gql.Match(colChatReceipts.ID, "eq", gql.Param("v1"))).
	Select(colChatReceipts.ID, colChatReceipts.Proof))

var privateResumeRun = mustStoreRows(gql.Rows(colRuns).
	Where(
		gql.Match(colRuns.ID, "eq", gql.Param("v3")),
		gql.Match(colRuns.Replica, "eq", gql.Param("v4")),
		gql.Match(colRuns.LeaseUntilMs, "eq", gql.Param("v5")),
		gql.AnyOf(
			gql.Match(colRuns.Status, "eq", "running"), gql.Match(colRuns.Status, "eq", "cancel_requested"),
		),
		gql.Exists(
			gql.Rows(authCols).
				Where(
					gql.Match(authCols.Kind, "eq", gql.Param("v6")), gql.Match(authCols.ID, "eq", gql.Param("v7")),
					gql.Match(authCols.StateKey, "eq", gql.Param("v8")),
				),
		),
	).
	Update(rowParams(colRuns.Replica, colRuns.LeaseUntilMs)...))

var privateInputData = mustStoreRows(journalByKey.
	Select(authCols.LookupKey, authCols.Data))

var privateCountPending = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v1")),
		gql.Match(authCols.LookupKey, "eq", gql.Param("v2")), gql.Match(authCols.StateKey, "eq", "pending"),
	).
	Select(rowExpression("value0", gql.Object(gql.Arg("count", "*")))))

var privateWorkerState = mustStoreRows(journalByKey.
	Select(authCols.StateKey))

var privateInsertWorker = mustStoreRows(insertColumns(authCols.Table, authCols.Kind, authCols.ID, authCols.LookupKey, authCols.StateKey, authCols.Data,
	authCols.UpdatedAt,
))

var privateWorkerLease = mustStoreRows(journalByKey.
	Select(authCols.StateKey, authCols.UpdatedAt))

var privateClaimWorker = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v1")), gql.Match(authCols.ID, "eq", gql.Param("v2")),
		gql.Match(authCols.LookupKey, "eq", gql.Param("v3")),
		gql.Match(authCols.StateKey, "eq", gql.Param("v4")),
	).
	Update(gql.Set(authCols.StateKey, gql.Param("v5")), gql.Set(authCols.UpdatedAt, gql.Param("v6"))))

var privateTransitionWorker = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v1")), gql.Match(authCols.ID, "eq", gql.Param("v2")),
		gql.Match(authCols.StateKey, "eq", gql.Param("v3")),
	).
	Update(gql.Set(authCols.StateKey, gql.Param("v4")), gql.Set(authCols.Data, gql.Param("v5"))))

var privateUpdateWorker = mustStoreRows(gql.Rows(authCols).
	Where(
		gql.Match(authCols.Kind, "eq", gql.Param("v1")), gql.Match(authCols.ID, "eq", gql.Param("v2")),
		gql.Match(authCols.StateKey, "eq", gql.Param("v3")),
	).
	Update(gql.Set(authCols.UpdatedAt, gql.Param("v4"))))

// Both editing and publication advance the revision of the skill or bot.
var skillUpdate = mustStoreRows(gql.Rows(colArtifacts).
	Where(
		gql.Match(colArtifacts.ID, "eq", gql.Param("v11")),
		gql.Match(colArtifacts.Kind, "eq", gql.Param("v12")),
		gql.Match(colArtifacts.Revision, "eq", gql.Param("v13")),
	).
	Update(rowParams(colArtifacts.Name, colArtifacts.Content, colArtifacts.MetadataJSON,
		colArtifacts.ContentHash, colArtifacts.Visibility, colArtifacts.Status, colArtifacts.Tier,
		colArtifacts.ApprovedBy, colArtifacts.ApprovedAt, colArtifacts.UpdatedAt)...).
	UpdateExpr(gql.Set(colArtifacts.Revision, gql.Object(gql.Arg("add", gql.List(colArtifacts.Revision, 1))))))

var privateVisibleSkills = mustStoreRows(gql.Rows(colWSSkillAudiences).As("a").
	Join("inner", colWSMembers, "m",
		gql.At("m", gql.Match(colWSMembers.AccountID, "eq", gql.Ref("a", colWSSkillAudiences.AccountID))),
	).
	Join("left", colWSAccess, "p",
		gql.At("p", gql.Match(colWSAccess.AccountID, "eq", gql.Ref("a", colWSSkillAudiences.AccountID))),
	).
	Where(
		gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Param("v1")),
			gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")),
			gql.Match(colWSMembers.Active, "eq", 1),
			gql.Match(colWSMembers.Role, "eq", gql.Param("v3")),
		),
		gql.At("p", gql.Match(colWSAccess.Version, "coalesce_eq", gql.List("0", gql.Param("v4")))),
		gql.AnyOf(
			gql.At("a", gql.Match(colWSSkillAudiences.LabelID, "eq", "")),
			gql.At("a", gql.Match(colWSSkillAudiences.LabelID, "eq", gql.Param("v5"))),
		),
	).
	Select(rowField("a", colWSSkillAudiences.SkillID), rowField("a", colWSSkillAudiences.Revision), rowField("a", colWSSkillAudiences.LabelID)))

var privateSkillAudience = mustStoreRows(gql.Rows(colWSSkillAudiences).
	Where(
		gql.Match(colWSSkillAudiences.SkillID, "eq", gql.Param("v1")),
		gql.Match(colWSSkillAudiences.Revision, "eq", gql.Param("v2")),
	).
	OrderBy(colWSSkillAudiences.AccountID.Asc(), colWSSkillAudiences.LabelID.Asc()).
	Select(colWSSkillAudiences.AccountID, colWSSkillAudiences.LabelID))

var privateSkillOwner = mustStoreRows(gql.Rows(colArtifacts).
	Where(
		gql.Match(colArtifacts.ID, "eq", gql.Param("v1")), gql.Match(colArtifacts.Kind, "eq", gql.Param("v2")),
		gql.Match(colArtifacts.AccountID, "eq", gql.Param("v3")),
	).
	Select(colArtifacts.OwnerID, colArtifacts.Status, colArtifacts.Tier, colArtifacts.Revision,
		colArtifacts.MetadataJSON, colArtifacts.TargetRef, colArtifacts.CatalogRevision, colArtifacts.LabelScope))

var privateCurrentAdmin = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.ID, "eq", gql.Param("v1")),
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")), gql.Match(colWSMembers.Active, "eq", 1),
	).
	Select(colWSMembers.Active))

var privatePublishSkill = mustStoreRows(gql.Rows(colArtifacts).
	Where(
		gql.Match(colArtifacts.ID, "eq", gql.Param("v6")),
		gql.Match(colArtifacts.Revision, "eq", gql.Param("v7")),
	).
	Update(
		gql.Set(colArtifacts.Visibility, "user"), gql.Set(colArtifacts.Status, gql.Param("v1")),
		gql.Set(colArtifacts.Tier, gql.Param("v2")), gql.Set(colArtifacts.ApprovedBy, gql.Param("v3")),
		gql.Set(colArtifacts.ApprovedAt, gql.Param("v4")), gql.Set(colArtifacts.UpdatedAt, gql.Param("v5")),
	).
	UpdateExpr(
		gql.Set(colArtifacts.Revision, gql.Object(gql.Arg("add", gql.List(colArtifacts.Revision, 1)))),
	))

var privateRemoveAudience = mustStoreRows(gql.Rows(colWSSkillAudiences).
	Where(gql.Match(colWSSkillAudiences.SkillID, "eq", gql.Param("v1"))).Delete())

var privateInsertAudience = mustStoreRows(insertColumns(colWSSkillAudiences.Table, colWSSkillAudiences.AccountID, colWSSkillAudiences.LabelID,
	colWSSkillAudiences.SkillID, colWSSkillAudiences.Revision,
))

var privateInsertRevision = mustStoreRows(gql.Rows(revisionCols).
	Insert(
		gql.Set(revisionCols.Domain, "artifacts"), gql.Set(revisionCols.Revision, 0),
		gql.Set(revisionCols.UpdatedAt, gql.Param("v1")),
	).
	IgnoreConflict(revisionCols.Domain))

var privateBumpRevision = mustStoreRows(gql.Rows(revisionCols).
	Where(gql.Match(revisionCols.Domain, "eq", "artifacts")).
	Update(rowParams(revisionCols.UpdatedAt)...).
	UpdateExpr(
		gql.Set(revisionCols.Revision, gql.Object(gql.Arg("add", gql.List(revisionCols.Revision, 1)))),
	))

var privateCheckLabel = mustStoreRows(gql.Rows(colWSLabels).As("l").
	Join("inner", colWSAccess, "p",
		gql.At("p", gql.Match(colWSAccess.AccountID, "eq", gql.Ref("l", colWSLabels.AccountID))),
	).
	Where(
		gql.At("l",
			gql.Match(colWSLabels.AccountID, "eq", gql.Param("v1")),
			gql.Match(colWSLabels.LabelID, "eq", gql.Param("v2")),
		),
		gql.At("p", gql.Match(colWSAccess.Version, "eq", gql.Param("v3"))),
	).
	Select(rowField("l", colWSLabels.AccountID)))

var privateDeleteSkill = mustStoreRows(gql.Rows(colArtifacts).
	Where(
		gql.Match(colArtifacts.ID, "eq", gql.Param("v1")), gql.Match(colArtifacts.Kind, "eq", gql.Param("v2")),
		gql.Match(colArtifacts.OwnerID, "eq", gql.Param("v3")),
		gql.Match(colArtifacts.AccountID, "eq", gql.Param("v4")),
		gql.Match(colArtifacts.Revision, "eq", gql.Param("v5")),
	).Delete())

var privateSharedMessages = mustStoreRows(gql.Rows(colMessages).As("m").
	Join("left", colRuns, "r",
		gql.At("m",
			gql.Match(colMessages.Seq, "gt", gql.Param("v1")),
			gql.Match(colMessages.Role, "eq", "assistant"),
		),
		gql.At("r",
			gql.Match(colRuns.ID, "eq", gql.Ref("m", colMessages.RunID)),
			gql.Match(colRuns.ThreadID, "eq", gql.Ref("m", colMessages.ThreadID)),
			gql.Match(colRuns.OwnerID, "eq", gql.Ref("m", colMessages.OwnerID)),
			gql.Match(colRuns.AccountID, "eq", gql.Ref("m", colMessages.AccountID)),
		),
	).
	Where(
		gql.At("m",
			gql.Match(colMessages.ThreadID, "eq", gql.Param("v2")),
			gql.Match(colMessages.AccountID, "eq", gql.Param("v3")),
			gql.Match(colMessages.OwnerID, "eq", gql.Param("v4")),
			gql.Match(colMessages.Seq, "lte", gql.Param("v5")),
		),
	).
	OrderBy(gql.Asc("m."+colMessages.Seq.ColumnName())).
	Select(
		rowField("m", colMessages.Seq), rowField("m", colMessages.Role), rowField("m", colMessages.Content),
		rowField("m", colMessages.RunID), rowField("m", colMessages.Status),
		rowField("r", colRuns.Status).As("run_status"), rowField("r", colRuns.ExecutionAudit),
	))

var privateTargets = gql.Rows(colWSAccounts).As("a").
	Join("left", colWSAccess, "p",
		gql.At("p", gql.Match(colWSAccess.AccountID, "eq", gql.Ref("a", colWSAccounts.ID))),
	).
	Join("left", colWSLabels, "l",
		gql.At("l", gql.Match(colWSLabels.AccountID, "eq", gql.Ref("a", colWSAccounts.ID))),
	).
	OrderBy(
		gql.Asc("a."+colWSAccounts.Name.ColumnName()), gql.Asc("a."+colWSAccounts.ID.ColumnName()),
		gql.Asc("l."+colWSLabels.Name.ColumnName()), gql.Asc("l."+colWSLabels.LabelID.ColumnName()),
	).
	Select(
		rowField("a", colWSAccounts.ID),
		rowField("a", colWSAccounts.Name),
		rowExpression("value2",
			rowCoalesce(gql.Ref("p", colWSAccess.Version), "0"),
		),
		rowExpression("value3",
			rowCoalesce(gql.Ref("l", colWSLabels.LabelID), ""),
		),
		rowExpression("value4", rowCoalesce(gql.Ref("l", colWSLabels.Name), "")),
	)
var privateAllTargets = mustStoreRows(privateTargets)
var privateAccountTargets = mustStoreRows(privateTargets.Where(gql.Match(colWSAccounts.ID, "eq", gql.Param("v1"))))
