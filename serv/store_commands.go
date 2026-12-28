package serv

import (
	"fmt"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

// Claims and conditional writes use the driver's affected row count. Keep
// the guard and the change in one statement, even for a single replica.
var (
	paramCols          = storecols.Params
	adminVersionInsert = mustStoreRows(insertColumns(paramCols.Table, paramCols.Key, paramCols.Value).
				IgnoreConflict(paramCols.Key))

	revisionCols      = storecols.Revisions
	revisionIncrement = mustStoreRows(gql.Rows(revisionCols).
				Where(gql.Match(revisionCols.Domain, "eq", gql.Param("v2"))).
				Update(gql.Set(revisionCols.UpdatedAt, gql.Param("v1"))).
				UpdateExpr(gql.Set(revisionCols.Revision, gql.Object(gql.Arg("add", gql.List(revisionCols.Revision, 1))))))

	reviewCols   = storecols.HumanReviews
	reviewUpdate = mustStoreDocument(gql.From(reviewCols).
			Where(reviewCols.ID.EqParam("v5"), reviewCols.Version.EqParam("v6")).
			Update(storeBindings(reviewCols.Audience, reviewCols.State, reviewCols.Version, reviewCols.Document)).
			Returning("affected_rows"))

	approvalCols          = storecols.Approvals
	approvalOutcomeUpdate = mustStoreDocument(gql.From(approvalCols).
				Where(approvalCols.ID.EqParam("v4"), approvalCols.OutcomeStatus.EqParam("v5"), approvalCols.OutcomeCheckedAt.EqParam("v6")).
				Update(storeBindings(approvalCols.OutcomeStatus, approvalCols.OutcomeValue, approvalCols.OutcomeCheckedAt)).
				Returning("affected_rows"))

	receiptCols   = storecols.WorkflowReceipts
	receiptFinish = mustStoreDocument(gql.From(receiptCols).
			Where(receiptCols.ID.EqParam("v4"), receiptCols.State.EqParam("v5")).
			Update(storeBindings(receiptCols.State, receiptCols.FinishedAt, receiptCols.ResultHash)).
			Returning("affected_rows"))

	publicationCols   = storecols.MetricPublications
	publicationUpdate = mustStoreDocument(gql.From(publicationCols).
				Where(publicationCols.ID.EqParam("v3"), publicationCols.Version.EqParam("v4")).
				Update(storeBindings(publicationCols.Version, publicationCols.Document)).Returning("affected_rows"))
	personalCols         = storecols.PersonalMetrics
	personalMetricUpdate = mustStoreDocument(gql.From(personalCols).
				Where(personalCols.ID.EqParam("v3"), personalCols.Version.EqParam("v4")).
				Update(storeBindings(personalCols.Version, personalCols.Document)).Returning("affected_rows"))
	workCols         = storecols.WorkMetrics
	workMetricUpdate = mustStoreDocument(gql.From(workCols).
				Where(workCols.ID.EqParam("v3"), workCols.OwnerScope.EqParam("v4"), workCols.Version.EqParam("v5")).
				Update(storeBindings(workCols.Version, workCols.Document)).Returning("affected_rows"))
	reviewRuleCols   = storecols.ReviewRules
	reviewRuleUpdate = mustStoreDocument(gql.From(reviewRuleCols).
				Where(reviewRuleCols.ID.EqParam("v3"), reviewRuleCols.TeamScope.EqParam("v4"), reviewRuleCols.Version.EqParam("v5")).
				Update(storeBindings(reviewRuleCols.Version, reviewRuleCols.Document)).Returning("affected_rows"))

	taskCols          = storecols.Tasks
	verificationClaim = mustStoreDocument(gql.From(taskCols).
				Where(taskCols.ID.EqParam("v3"), taskCols.VerifyStatus.EqParam("v4")).
				Update(storeBindings(taskCols.VerifyStatus, taskCols.UpdatedAt)).Returning("affected_rows"))
	verificationComplete = mustStoreDocument(gql.From(taskCols).
				Where(taskCols.ID.EqParam("v8"), taskCols.VerifyStatus.EqParam("v9")).
				Update(storeBindings(taskCols.Status, taskCols.Outcome, taskCols.VerifyStatus, taskCols.LastEntryAt,
			taskCols.UpdatedAt, taskCols.ClosedAt, taskCols.VerifyAfter)).Returning("affected_rows"))

	eventCols           = storecols.WatchEvents
	eventDeliveryUpdate = mustStoreDocument(gql.From(eventCols).
				Where(eventCols.ID.EqParam("v5"), eventCols.DeliveryStatus.EqParam("v6")).
				Update(storeBindings(eventCols.DeliveryStatus, eventCols.DeliveryAttempts, eventCols.ReceiptJSON, eventCols.UpdatedAt)).
				Returning("affected_rows"))

	watchCols            = storecols.Watches
	scheduleClaims       = watchClaimDocuments(watchCols.NextFireAt)
	metricScheduleClaims = watchClaimDocuments(watchCols.NextFireAt, watchCols.MetricStateJSON, watchCols.LastError, watchCols.UpdatedAt)
)

type watchClaims struct{ first, next core.Document }

func watchClaimDocuments(cols ...storeColumn) watchClaims {
	q := gql.From(watchCols).Update(storeBindings(cols...)).Returning("affected_rows").
		Where(watchCols.ID.EqParam(gql.Param(fmt.Sprintf("v%d", len(cols)+1))))
	return watchClaims{
		first: mustStoreDocument(q.Where(watchCols.NextFireAt.IsNull(true))),
		next:  mustStoreDocument(q.Where(watchCols.NextFireAt.EqParam(gql.Param(fmt.Sprintf("v%d", len(cols)+2))))),
	}
}
