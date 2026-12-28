package serv

import (
	"fmt"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

// The order of each access section's keys and values is shared by the
// diff, its write statements and the audit log. All keys include account_id.
type accessSection struct {
	resource               string
	keys, columns          []string
	insert, update, remove core.Document
}

func newAccessSection(table gql.Table, resource string, account storeColumn, keys []storeColumn, values ...storeColumn) *accessSection {
	section := &accessSection{resource: resource}
	for _, c := range keys {
		section.keys = append(section.keys, c.ColumnName())
	}
	for _, c := range values {
		section.columns = append(section.columns, c.ColumnName())
	}
	key := append([]storeColumn{account}, keys...)
	conflict := make([]any, len(key))
	for i, col := range key {
		conflict[i] = col
	}
	base := gql.Rows(table)
	byKey := func(offset int) gql.RowQuery {
		q := base
		for i, col := range key {
			q = q.Where(gql.Match(col, "eq", gql.Param(fmt.Sprintf("v%d", offset+i+1))))
		}
		return q
	}
	insert := insertColumns(table, append(key, values...)...)
	section.insert = mustStoreRows(insert.IgnoreConflict(conflict...))
	section.remove = mustStoreRows(byKey(0).Delete())
	if len(values) != 0 {
		section.update = mustStoreRows(byKey(len(values)).Update(rowParams(values...)...))
	}
	return section
}

type workspaceFormatProbe struct {
	name string
	doc  core.Document
}

// Only these row kinds count as pre-existing identity state during bootstrap.
var workspaceFormatProbes = func() []workspaceFormatProbe {
	auth := gql.Rows(authCols).Where(gql.AnyOf(
		gql.Match(authCols.Kind, "eq", "account"), gql.Match(authCols.Kind, "eq", "invite"),
		gql.Match(authCols.Kind, "eq", "password_reset"), gql.Match(authCols.Kind, "eq", "routine_audience")))
	probe := func(q gql.RowQuery) core.Document {
		return mustStoreRows(q.Limit(1).Select(rowExpression("present", 1)))
	}
	checks := []workspaceFormatProbe{
		{workspaceUsers, probe(gql.Rows(colWSUsers))},
		{workspaceAccounts, probe(gql.Rows(colWSAccounts))},
		{authStoreTable, probe(auth)},
	}
	for _, table := range []gql.Table{
		storecols.Artifacts.Table, storecols.Threads.Table, storecols.Messages.Table,
		storecols.Runs.Table, storecols.RunEvents.Table, storecols.Tasks.Table,
		storecols.TaskEntries.Table, storecols.Watches.Table, storecols.WatchEvents.Table,
		storecols.Notifications.Table, storecols.Approvals.Table, storecols.AgentUsage.Table,
		storecols.HumanReviews.Table, storecols.PersonalMetrics.Table, storecols.MetricContributions.Table,
		storecols.MetricPublications.Table, storecols.WorkflowReceipts.Table, storecols.ReviewRules.Table,
		storecols.WorkMetrics.Table,
	} {
		checks = append(checks, workspaceFormatProbe{table.TableName(), probe(gql.Rows(table))})
	}
	return checks
}()
