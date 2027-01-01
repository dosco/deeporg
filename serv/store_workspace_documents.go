package serv

import (
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

var (
	colWSAccess             = storecols.WorkspaceAccess
	colWSAccessEventChanges = storecols.WorkspaceAccessEventChanges
	colWSAccessEvents       = storecols.WorkspaceAccessEvents
	colWSAccountSources     = storecols.WorkspaceAccountSources
	colWSAccounts           = storecols.WorkspaceAccounts
	colWSDefaultLabels      = storecols.WorkspaceDefaultLabels
	colWSInvites            = storecols.WorkspaceInvites
	colWSLabelAssignments   = storecols.WorkspaceLabelAssignments
	colWSLabelRoles         = storecols.WorkspaceLabelRoles
	colWSLabelSources       = storecols.WorkspaceLabelSources
	colWSLabels             = storecols.WorkspaceLabels
	colWSMembers            = storecols.WorkspaceMembers
	colWSSkillAudiences     = storecols.WorkspaceSkillAudiences
	colWSTeamGrants         = storecols.WorkspaceTeamGrants
	colWSTeamTopics         = storecols.WorkspaceTeamTopics
	colWSTeams              = storecols.WorkspaceTeams
	colWSUsers              = storecols.WorkspaceUsers
)

var wsLabelCount = mustStoreRows(gql.Rows(colWSLabels).
	Where(gql.Match(colWSLabels.AccountID, "eq", gql.Param("v1"))).
	Select(rowExpression("value0", gql.Object(gql.Arg("count", "*")))))

var wsAccessVersion = mustStoreRows(gql.Rows(colWSAccess).
	Where(gql.Match(colWSAccess.AccountID, "eq", gql.Param("v1"))).
	Select(colWSAccess.Version))

var wsAccountDescription = mustStoreRows(gql.Rows(colWSAccounts).
	Where(gql.Match(colWSAccounts.ID, "eq", gql.Param("v1"))).
	Select(
		rowExpression("value0", rowCoalesce(colWSAccounts.Description, "")),
	))

var wsAccountSources = mustStoreRows(gql.Rows(colWSAccountSources).
	Where(gql.Match(colWSAccountSources.AccountID, "eq", gql.Param("v1"))).
	Select(colWSAccountSources.SourceName, colWSAccountSources.CanWrite))

var wsDefaultLabel = mustStoreRows(gql.Rows(colWSDefaultLabels).
	Where(gql.Match(colWSDefaultLabels.AccountID, "eq", gql.Param("v1"))).
	Select(colWSDefaultLabels.LabelID))

var wsLabelRoles = mustStoreRows(gql.Rows(colWSLabelRoles).
	Where(gql.Match(colWSLabelRoles.AccountID, "eq", gql.Param("v1"))).
	OrderBy(colWSLabelRoles.RoleName.Asc()).
	Select(colWSLabelRoles.RoleName))

var wsLabels = mustStoreRows(gql.Rows(colWSLabels).
	Where(gql.Match(colWSLabels.AccountID, "eq", gql.Param("v1"))).
	OrderBy(colWSLabels.LabelID.Asc()).
	Select(colWSLabels.LabelID, colWSLabels.Name, colWSLabels.Description, colWSLabels.RoleName))

var wsLabelGrants = mustStoreRows(gql.Rows(colWSLabelSources).
	Where(gql.Match(colWSLabelSources.AccountID, "eq", gql.Param("v1"))).
	Select(colWSLabelSources.LabelID, colWSLabelSources.SourceName, colWSLabelSources.CanWrite))

var wsTeams = mustStoreRows(gql.Rows(colWSTeams).
	Where(gql.Match(colWSTeams.AccountID, "eq", gql.Param("v1"))).
	OrderBy(colWSTeams.TeamID.Asc()).
	Select(colWSTeams.TeamID, colWSTeams.Name, colWSTeams.Description, colWSTeams.Archived))

var wsTeamTopics = mustStoreRows(gql.Rows(colWSTeamTopics).
	Where(gql.Match(colWSTeamTopics.AccountID, "eq", gql.Param("v1"))).
	OrderBy(colWSTeamTopics.TeamID.Asc(), colWSTeamTopics.Position.Asc()).
	Select(colWSTeamTopics.TeamID, colWSTeamTopics.Topic))

var wsMemberRole = mustStoreRows(gql.Rows(colWSMembers).As("m").
	Join("left", colWSAccess, "p",
		gql.At("p", gql.Match(colWSAccess.AccountID, "eq", gql.Ref("m", colWSMembers.AccountID))),
	).
	Join("left", colWSLabelAssignments, "a",
		gql.At("a",
			gql.Match(colWSLabelAssignments.AccountID, "eq", gql.Ref("m", colWSMembers.AccountID)),
			gql.Match(colWSLabelAssignments.MembershipID, "eq", gql.Ref("m", colWSMembers.ID)),
		),
	).
	Join("left", colWSLabels, "l",
		gql.At("l",
			gql.Match(colWSLabels.AccountID, "eq", gql.Ref("a", colWSLabelAssignments.AccountID)),
			gql.Match(colWSLabels.LabelID, "eq", gql.Ref("a", colWSLabelAssignments.LabelID)),
		),
		gql.Exists(
			gql.Rows(colWSLabelRoles).As("r").
				Where(
					gql.At("r",
						gql.Match(colWSLabelRoles.AccountID, "eq", gql.Ref("l", colWSLabels.AccountID)),
						gql.Match(colWSLabelRoles.RoleName, "eq", gql.Ref("l", colWSLabels.RoleName)),
					),
				),
		),
	).
	Where(
		gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Param("v1")),
			gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")),
			gql.Match(colWSMembers.Active, "eq", 1),
			gql.Match(colWSMembers.Role, "eq", gql.Param("v3")),
		),
	).
	Select(
		rowExpression("value0",
			rowCoalesce(gql.Ref("p", colWSAccess.Version), "0"),
		),
		rowExpression("value1",
			rowCoalesce(gql.Ref("l", colWSLabels.LabelID), ""),
		),
		rowExpression("value2",
			rowCoalesce(gql.Ref("l", colWSLabels.RoleName), ""),
		),
	))

var wsMemberSources = mustStoreRows(gql.Rows(colWSLabelSources).As("l").
	Join("inner", colWSAccountSources, "g",
		gql.At("g",
			gql.Match(colWSAccountSources.AccountID, "eq", gql.Ref("l", colWSLabelSources.AccountID)),
			gql.Match(colWSAccountSources.SourceName, "eq", gql.Ref("l", colWSLabelSources.SourceName)),
		),
	).
	Where(
		gql.At("l",
			gql.Match(colWSLabelSources.AccountID, "eq", gql.Param("v1")),
			gql.Match(colWSLabelSources.LabelID, "eq", gql.Param("v2")),
		),
	).
	Select(
		rowField("l", colWSLabelSources.SourceName),
		rowExpression("value1",
			rowCase(1, 0,
				gql.At("l", gql.Match(colWSLabelSources.CanWrite, "eq", 1)),
				gql.At("g", gql.Match(colWSAccountSources.CanWrite, "eq", 1)),
			),
		),
	))

var wsMemberTeams = mustStoreRows(gql.Rows(colWSTeams).As("t").
	Join("left", colWSTeamGrants, "g",
		gql.At("g",
			gql.Match(colWSTeamGrants.AccountID, "eq", gql.Ref("t", colWSTeams.AccountID)),
			gql.Match(colWSTeamGrants.TeamID, "eq", gql.Ref("t", colWSTeams.TeamID)),
			gql.Match(colWSTeamGrants.MembershipID, "eq", gql.Param("v1")),
		),
	).
	Where(
		gql.At("t",
			gql.Match(colWSTeams.AccountID, "eq", gql.Param("v2")),
			gql.Match(colWSTeams.Archived, "eq", 0),
		),
	).
	OrderBy(gql.Asc("t."+colWSTeams.TeamID.ColumnName())).
	Select(
		rowField("t", colWSTeams.TeamID),
		rowField("t", colWSTeams.Name),
		rowExpression("value2",
			rowCase(0, 1, gql.At("g", gql.Match(colWSTeamGrants.MembershipID, "is_null", true))),
		),
		rowExpression("value3",
			rowCoalesce(gql.Ref("g", colWSTeamGrants.CanReview), 0),
		),
		rowExpression("value4",
			rowCoalesce(gql.Ref("g", colWSTeamGrants.CanPublish), 0),
		),
		rowExpression("value5", teamHasRight(colWSTeamGrants.CanReview)),
		rowExpression("value6", teamHasRight(colWSTeamGrants.CanPublish)),
	))

var wsTeamReviewer = mustStoreRows(gql.Rows(colWSTeamGrants).As("g").
	Join("inner", colWSMembers, "m",
		gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Ref("g", colWSTeamGrants.MembershipID)),
			gql.Match(colWSMembers.AccountID, "eq", gql.Ref("g", colWSTeamGrants.AccountID)),
			gql.Match(colWSMembers.Active, "eq", 1),
		),
	).
	Join("inner", colWSTeams, "t",
		gql.At("t",
			gql.Match(colWSTeams.AccountID, "eq", gql.Ref("g", colWSTeamGrants.AccountID)),
			gql.Match(colWSTeams.TeamID, "eq", gql.Ref("g", colWSTeamGrants.TeamID)),
			gql.Match(colWSTeams.Archived, "eq", 0),
		),
	).
	Where(
		gql.At("g",
			gql.Match(colWSTeamGrants.AccountID, "eq", gql.Param("v1")),
			gql.Match(colWSTeamGrants.MembershipID, "eq", gql.Param("v2")),
			gql.Match(colWSTeamGrants.TeamID, "eq", gql.Param("v3")),
		),
	).
	Select(rowField("g", colWSTeamGrants.CanReview)))

var wsLabelDetails = mustStoreRows(gql.Rows(colWSLabels).
	Where(
		gql.Match(colWSLabels.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSLabels.LabelID, "eq", gql.Param("v2")),
	).
	Select(colWSLabels.Name, colWSLabels.Description, colWSLabels.RoleName))

var wsLabelSources = mustStoreRows(gql.Rows(colWSLabelSources).
	Where(
		gql.Match(colWSLabelSources.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSLabelSources.LabelID, "eq", gql.Param("v2")),
	).
	Select(colWSLabelSources.SourceName, colWSLabelSources.CanWrite))

var wsDeleteDefaultLabel = mustStoreRows(gql.Rows(colWSDefaultLabels).
	Where(gql.Match(colWSDefaultLabels.AccountID, "eq", gql.Param("v1"))).Delete())

var wsDeleteLabelAudiences = mustStoreRows(gql.Rows(colWSSkillAudiences).
	Where(
		gql.Match(colWSSkillAudiences.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSSkillAudiences.LabelID, "eq", gql.Param("v2")),
	).Delete())

var wsUpdateDescription = mustStoreRows(gql.Rows(colWSAccounts).
	Where(gql.Match(colWSAccounts.ID, "eq", gql.Param("v2"))).
	Update(rowParams(colWSAccounts.Description)...))

var wsInsertDefaultLabel = mustStoreRows(insertColumns(colWSDefaultLabels.Table, colWSDefaultLabels.AccountID, colWSDefaultLabels.LabelID))

var wsInsertAccess = mustStoreRows(gql.Rows(colWSAccess).
	Insert(
		gql.Set(colWSAccess.AccountID, gql.Param("v1")), gql.Set(colWSAccess.Version, gql.Param("v2")),
		gql.Set(colWSAccess.Restricted, 1), gql.Set(colWSAccess.Capped, 1),
	).
	IgnoreConflict(colWSAccess.AccountID))

var wsUpdateAccess = mustStoreRows(gql.Rows(colWSAccess).
	Where(gql.Match(colWSAccess.AccountID, "eq", gql.Param("v2"))).
	Update(
		gql.Set(colWSAccess.Version, gql.Param("v1")), gql.Set(colWSAccess.Restricted, 1),
		gql.Set(colWSAccess.Capped, 1),
	))

var wsAuditExists = mustStoreRows(gql.Rows(colWSAccessEvents).
	Where(
		gql.Match(colWSAccessEvents.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSAccessEvents.ID, "eq", gql.Param("v2")),
	).
	Select(rowExpression("value0", 1)))

var wsInviteLastAuditChange = mustStoreRows(gql.Rows(colWSAccessEventChanges).As("c").
	Join("inner", colWSAccessEvents, "e",
		gql.At("e", gql.Match(colWSAccessEvents.ID, "eq", gql.Ref("c", colWSAccessEventChanges.EventID)))).
	Where(
		gql.At("e", gql.Match(colWSAccessEvents.AccountID, "eq", gql.Param("v1"))),
		gql.At("c", gql.Match(colWSAccessEventChanges.Resource, "eq", "account_invite"),
			gql.Match(colWSAccessEventChanges.ResourceKey, "eq", gql.Param("v2"))),
	).
	OrderBy(colWSAccessEventChanges.EventID.Desc()).Limit(1).
	Select(rowExpression("value0", gql.Ref("e", colWSAccessEvents.Action)), colWSAccessEventChanges.AfterValue))

// Read the immutable membership recorded when this invitation was consumed.
var wsInviteAcceptance = mustStoreRows(gql.Rows(colWSAccessEventChanges).As("c").
	Join("inner", colWSAccessEvents, "e",
		gql.At("e", gql.Match(colWSAccessEvents.ID, "eq", gql.Ref("c", colWSAccessEventChanges.EventID)))).
	Where(
		gql.At("e", gql.Match(colWSAccessEvents.AccountID, "eq", gql.Param("v1")),
			gql.Match(colWSAccessEvents.Action, "eq", "account_invite_accepted")),
		gql.At("c", gql.Match(colWSAccessEventChanges.Resource, "eq", "account_invite"),
			gql.Match(colWSAccessEventChanges.ResourceKey, "eq", gql.Param("v2"))),
	).
	Limit(1).Select(rowExpression("membership_id", gql.Ref("e", colWSAccessEvents.MembershipID))))

var wsAuditChanges = mustStoreRows(gql.Rows(colWSAccessEventChanges).
	Where(
		gql.Match(colWSAccessEventChanges.EventID, "eq", gql.Param("v1")),
		gql.Match(colWSAccessEventChanges.Position, "gte", gql.Param("v2")),
	).
	OrderBy(colWSAccessEventChanges.Position.Asc()).Limit(gql.Param("v3")).
	Select(
		colWSAccessEventChanges.Resource, colWSAccessEventChanges.ResourceKey,
		colWSAccessEventChanges.BeforeValue, colWSAccessEventChanges.AfterValue,
	))

var wsUserID = mustStoreRows(gql.Rows(colWSUsers).
	Where(gql.Match(colWSUsers.CredentialKey, "eq", gql.Param("v1"))).
	Select(colWSUsers.ID))

var wsAdmittedUser = mustStoreRows(gql.Rows(colWSUsers).As("u").
	Where(
		gql.At("u", gql.Match(colWSUsers.CredentialKey, "eq", gql.Param("v1"))),
		gql.Exists(
			gql.Rows(colWSMembers).As("m").
				Where(gql.At("m", gql.Match(colWSMembers.UserID, "eq", gql.Ref("u", colWSUsers.ID)))),
		),
	).
	Select(rowField("u", colWSUsers.ID)))

var wsRegisterUser = mustStoreRows(insertColumns(colWSUsers.Table, colWSUsers.CredentialKey, colWSUsers.LocalID).
	IgnoreConflict(colWSUsers.CredentialKey))

var wsAccountsForUser = mustStoreRows(gql.Rows(colWSAccounts).As("a").
	Join("inner", colWSMembers, "m",
		gql.At("a", gql.Match(colWSAccounts.ID, "eq", gql.Ref("m", colWSMembers.AccountID))),
	).
	Where(
		gql.At("m",
			gql.Match(colWSMembers.UserID, "eq", gql.Param("v1")),
			gql.Match(colWSMembers.Active, "eq", 1),
		),
	).
	OrderBy(gql.Asc("a."+colWSAccounts.ID.ColumnName())).
	Select(
		rowField("a", colWSAccounts.ID), rowField("a", colWSAccounts.Name), rowField("m", colWSMembers.Role),
		rowField("m", colWSMembers.ID),
	))

var wsFirstAccount = mustStoreRows(gql.Rows(colWSAccounts).
	OrderBy(colWSAccounts.ID.Asc()).Limit(1).
	Select(colWSAccounts.ID))

var wsPendingAccountInvite = mustStoreRows(gql.Rows(colWSInvites).
	Where(gql.Match(colWSInvites.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSInvites.ExpiresAt, "gt", gql.Param("v2"))).
	Limit(1).Select(rowExpression("value0", 1)))

var wsAllAccounts = mustStoreRows(gql.Rows(colWSAccounts).
	OrderBy(colWSAccounts.ID.Asc()).
	Select(
		colWSAccounts.ID, colWSAccounts.Name,
		rowExpression("value2", rowCoalesce(colWSAccounts.Description, "")),
	))

var wsInsertAccount = mustStoreRows(insertColumns(colWSAccounts.Table, colWSAccounts.AccountKey, colWSAccounts.Name, colWSAccounts.Description))

var wsAccountKey = mustStoreRows(gql.Rows(colWSAccounts).
	Where(gql.Match(colWSAccounts.AccountKey, "eq", gql.Param("v1"))).
	Select(colWSAccounts.ID))

var wsInsertAdmin = mustStoreRows(gql.Rows(colWSMembers).
	Insert(
		gql.Set(colWSMembers.UserID, gql.Param("v1")), gql.Set(colWSMembers.AccountID, gql.Param("v2")),
		gql.Set(colWSMembers.Role, "admin"), gql.Set(colWSMembers.Active, 1),
	))

var wsLockAccount = mustStoreRows(gql.Rows(colWSAccounts).
	Where(gql.Match(colWSAccounts.ID, "eq", gql.Param("v1"))).
	UpdateExpr(gql.Set(colWSAccounts.Name, colWSAccounts.Name)))

var wsActiveAdmin = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.ID, "eq", gql.Param("v1")),
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")), gql.Match(colWSMembers.Active, "eq", 1),
		gql.Match(colWSMembers.Role, "eq", "admin"),
	).
	Select(colWSMembers.Active))

var wsAssignLabel = mustStoreRows(insertColumns(colWSLabelAssignments.Table, colWSLabelAssignments.AccountID, colWSLabelAssignments.MembershipID,
	colWSLabelAssignments.LabelID,
))

var wsMembership = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.UserID, "eq", gql.Param("v1")),
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")), gql.Match(colWSMembers.Active, "eq", 1),
	).
	Select(colWSMembers.ID, colWSMembers.Role))

var wsDeleteIssuerInvites = mustStoreRows(gql.Rows(colWSInvites).
	Where(
		gql.Match(colWSInvites.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSInvites.IssuerMembershipID, "eq", gql.Param("v2")),
	).Delete())

var wsRetireMember = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.ID, "eq", gql.Param("v1")),
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")),
	).
	Update(gql.Set(colWSMembers.Active, nil)))

var wsUpdateRole = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.ID, "eq", gql.Param("v2")),
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v3")),
	).
	Update(rowParams(colWSMembers.Role)...))

var wsAddMember = mustStoreRows(gql.Rows(colWSMembers).
	InsertFrom(
		gql.Rows(colWSUsers).As("u").
			Join("cross", colWSAccounts, "a").
			Where(
				gql.At("u", gql.Match(colWSUsers.ID, "eq", gql.Param("v2"))),
				gql.At("a", gql.Match(colWSAccounts.ID, "eq", gql.Param("v3"))),
			),
		gql.Set(colWSMembers.UserID, gql.Ref("u", colWSUsers.ID)),
		gql.Set(colWSMembers.AccountID, gql.Ref("a", colWSAccounts.ID)),
		gql.Set(colWSMembers.Role, gql.Param("v1")),
		gql.Set(colWSMembers.Active, 1),
	).
	IgnoreConflict(colWSMembers.UserID, colWSMembers.AccountID, colWSMembers.Active))

var wsMemberID = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.UserID, "eq", gql.Param("v1")),
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")), gql.Match(colWSMembers.Active, "eq", 1),
	).
	Select(colWSMembers.ID))

var wsGrantLogin = mustStoreRows(gql.Rows(colWSMembers).As("m").
	Join("inner", colWSUsers, "u",
		gql.At("m", gql.Match(colWSMembers.UserID, "eq", gql.Ref("u", colWSUsers.ID))),
	).
	Where(
		gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Param("v1")),
			gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")),
			gql.Match(colWSMembers.Active, "eq", 1),
		),
	).
	Select(
		rowField("u", colWSUsers.ID), rowField("u", colWSUsers.CredentialKey),
		rowField("u", colWSUsers.LocalID), rowField("m", colWSMembers.Role),
	))

var wsVerifyGrant = mustStoreRows(gql.Rows(colWSMembers).As("m").
	Join("inner", colWSUsers, "u",
		gql.At("u", gql.Match(colWSUsers.ID, "eq", gql.Ref("m", colWSMembers.UserID))),
	).
	Where(
		gql.At("u", gql.Match(colWSUsers.CredentialKey, "eq", gql.Param("v1"))),
		gql.At("m",
			gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")),
			gql.Match(colWSMembers.Active, "eq", 1),
		),
	).
	Select(rowField("m", colWSMembers.ID), rowField("m", colWSMembers.Role)))

var wsOtherAccounts = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.UserID, "eq", gql.Param("v1")),
		gql.Match(colWSMembers.AccountID, "neq", gql.Param("v2")),
	).Limit(1).
	Select(rowExpression("present", 1)))

var wsAccountExists = mustStoreRows(gql.Rows(colWSAccounts).
	Where(gql.Match(colWSAccounts.ID, "eq", gql.Param("v1"))).
	Select(colWSAccounts.ID))

var wsInvitePayload = mustStoreRows(gql.Rows(colWSInvites).
	Where(
		gql.Match(colWSInvites.TokenHash, "eq", gql.Param("v1")),
		gql.Match(colWSInvites.ExpiresAt, "gt", gql.Param("v2")),
	).
	Select(colWSInvites.Data))

var wsInviteIssuer = mustStoreRows(gql.Rows(colWSUsers).As("u").
	Join("inner", colWSMembers, "m",
		gql.At("m", gql.Match(colWSMembers.UserID, "eq", gql.Ref("u", colWSUsers.ID))),
	).
	Where(
		gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Param("v1")),
			gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")),
			gql.Match(colWSMembers.UserID, "eq", gql.Param("v3")),
			gql.Match(colWSMembers.Active, "eq", 1),
		),
	).
	Select(
		rowField("u", colWSUsers.CredentialKey), rowField("u", colWSUsers.LocalID),
		rowField("m", colWSMembers.Role),
	))

var wsIssuerLogin = mustStoreRows(gql.Rows(colWSUsers).
	Where(gql.Match(colWSUsers.ID, "eq", gql.Param("v1"))).
	Select(colWSUsers.CredentialKey, colWSUsers.LocalID))

var wsActiveTeam = mustStoreRows(gql.Rows(colWSTeams).
	Where(
		gql.Match(colWSTeams.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSTeams.TeamID, "eq", gql.Param("v2")), gql.Match(colWSTeams.Archived, "eq", 0),
	).
	Select(rowExpression("value0", 1)))

var wsInviteAdmin = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.UserID, "eq", gql.Param("v1")),
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")), gql.Match(colWSMembers.Active, "eq", 1),
		gql.Match(colWSMembers.Role, "eq", "admin"),
	).
	Select(colWSMembers.ID))

var wsInvitedMember = mustStoreRows(gql.Rows(colWSMembers).As("m").
	Join("inner", colWSUsers, "u",
		gql.At("u", gql.Match(colWSUsers.ID, "eq", gql.Ref("m", colWSMembers.UserID))),
	).
	Where(
		gql.At("m",
			gql.Match(colWSMembers.AccountID, "eq", gql.Param("v1")),
			gql.Match(colWSMembers.Active, "eq", 1),
		),
		gql.At("u", gql.Match(colWSUsers.CredentialKey, "eq", gql.Param("v2"))),
	).
	Select(rowExpression("value0", 1)))

var wsLatestMember = mustStoreRows(gql.Rows(colWSAccounts).As("a").
	Join("left", colWSMembers, "m",
		gql.At("m", gql.Match(colWSMembers.AccountID, "eq", gql.Ref("a", colWSAccounts.ID))),
	).
	Where(gql.At("a", gql.Match(colWSAccounts.ID, "eq", gql.Param("v1")))).
	GroupBy("a.id").
	Select(
		rowExpression("value0",
			rowCoalesce(gql.Object(gql.Arg("max", "m.id")), 0),
		),
	))

var wsInviteByEmail = mustStoreRows(gql.Rows(colWSInvites).
	Where(
		gql.Match(colWSInvites.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSInvites.Email, "eq", gql.Param("v2")),
		gql.Match(colWSInvites.ExpiresAt, "gt", gql.Param("v3")),
	).
	Select(colWSInvites.ID))

var wsPruneInvites = mustStoreRows(gql.Rows(colWSInvites).
	Where(
		gql.Match(colWSInvites.AccountID, "eq", gql.Param("v1")),
		gql.AnyOf(
			gql.Match(colWSInvites.Email, "eq", gql.Param("v2")),
			gql.Match(colWSInvites.ExpiresAt, "lte", gql.Param("v3")),
		),
	).Delete())

var wsInsertInvite = mustStoreRows(insertColumns(colWSInvites.Table, colWSInvites.ID, colWSInvites.AccountID, colWSInvites.Email,
	colWSInvites.TokenHash, colWSInvites.IssuerMembershipID, colWSInvites.ExpiresAt, colWSInvites.Data,
))

var wsInviteEmail = mustStoreRows(gql.Rows(colWSInvites).
	Where(
		gql.Match(colWSInvites.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSInvites.ID, "eq", gql.Param("v2")),
		gql.Match(colWSInvites.ExpiresAt, "gt", gql.Param("v3")),
	).
	Select(colWSInvites.Email))

var wsDeleteInvite = mustStoreRows(gql.Rows(colWSInvites).
	Where(
		gql.Match(colWSInvites.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSInvites.ID, "eq", gql.Param("v2")),
	).Delete())

var wsPendingInvites = mustStoreRows(gql.Rows(colWSInvites).
	Where(
		gql.Match(colWSInvites.Email, "eq", gql.Param("v1")),
		gql.Match(colWSInvites.ExpiresAt, "gt", gql.Param("v2")),
	).
	Select(colWSInvites.Data))

var wsExistingMember = mustStoreRows(gql.Rows(colWSMembers).
	Where(
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSMembers.UserID, "eq", gql.Param("v2")),
		gql.AnyOf(gql.Match(colWSMembers.Active, "eq", 1), gql.Match(colWSMembers.ID, "gt", gql.Param("v3"))),
	).Limit(1).
	Select(rowExpression("value0", 1)))

var wsListInvites = mustStoreRows(gql.Rows(colWSInvites).
	Where(
		gql.Match(colWSInvites.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSInvites.ExpiresAt, "gt", gql.Param("v2")),
	).
	OrderBy(colWSInvites.ExpiresAt.Desc(), colWSInvites.ID.Asc()).
	Select(colWSInvites.Data))

var wsAccountName = mustStoreRows(gql.Rows(colWSAccounts).
	Where(gql.Match(colWSAccounts.ID, "eq", gql.Param("v1"))).
	Select(colWSAccounts.Name))

var wsAllowedRoles = mustStoreRows(gql.Rows(colWSLabelRoles).
	Where(gql.Match(colWSLabelRoles.AccountID, "eq", gql.Param("v1"))).
	Select(colWSLabelRoles.RoleName))

var wsActiveRole = mustStoreRows(gql.Rows(colWSMembers).As("m").
	Join("left", colWSAccess, "p",
		gql.At("p", gql.Match(colWSAccess.AccountID, "eq", gql.Ref("m", colWSMembers.AccountID))),
	).
	Where(
		gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Param("v1")),
			gql.Match(colWSMembers.AccountID, "eq", gql.Param("v2")),
			gql.Match(colWSMembers.Active, "eq", 1),
			gql.Match(colWSMembers.Role, "eq", gql.Param("v3")),
		),
		gql.At("p", gql.Match(colWSAccess.Version, "coalesce_eq", gql.List("0", gql.Param("v4")))),
	).
	Select(rowExpression("value0", 1)))

var wsAssignmentQuery = gql.Rows(colWSLabelAssignments).As("a").
	Join("inner", colWSMembers, "m",
		gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Ref("a", colWSLabelAssignments.MembershipID)),
			gql.Match(colWSMembers.AccountID, "eq", gql.Ref("a", colWSLabelAssignments.AccountID)),
		),
	).
	Where(
		gql.At("a", gql.Match(colWSLabelAssignments.AccountID, "eq", gql.Param("v1"))),
		gql.At("m", gql.Match(colWSMembers.Active, "eq", 1)),
	).
	Select(rowField("a", colWSLabelAssignments.MembershipID), rowField("a", colWSLabelAssignments.LabelID))
var wsAssignmentAll = mustStoreRows(wsAssignmentQuery)
var wsAssignmentWindow = mustStoreRows(wsAssignmentQuery.Where(memberWindowFilter))

var wsGrantQuery = gql.Rows(colWSTeamGrants).As("g").
	Join("inner", colWSMembers, "m",
		gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Ref("g", colWSTeamGrants.MembershipID)),
			gql.Match(colWSMembers.AccountID, "eq", gql.Ref("g", colWSTeamGrants.AccountID)),
		),
	).
	Where(
		gql.At("g", gql.Match(colWSTeamGrants.AccountID, "eq", gql.Param("v1"))),
		gql.At("m", gql.Match(colWSMembers.Active, "eq", 1)),
	).
	Select(
		rowField("g", colWSTeamGrants.TeamID), rowField("g", colWSTeamGrants.MembershipID),
		rowField("g", colWSTeamGrants.CanReview), rowField("g", colWSTeamGrants.CanPublish),
	)
var wsGrantAll = mustStoreRows(wsGrantQuery)
var wsGrantWindow = mustStoreRows(wsGrantQuery.Where(memberWindowFilter))

var memberWindowFilter = gql.At("m", gql.Match(colWSMembers.UserID, "gt", gql.Param("v2")), gql.Match(colWSMembers.UserID, "lte", gql.Param("v3")))

var wsAuditInsert = insertColumns(colWSAccessEvents.Table, colWSAccessEvents.AccountID, colWSAccessEvents.Version,
	colWSAccessEvents.UserID, colWSAccessEvents.MembershipID, colWSAccessEvents.Action,
	colWSAccessEvents.Comment, colWSAccessEvents.ChangeCount, colWSAccessEvents.CreatedAt,
)
var wsAuditExec = mustStoreRows(wsAuditInsert)
var wsAuditReturning = mustStoreRows(wsAuditInsert.Returning(colWSAccessEvents.ID))
var wsHistory = gql.Rows(colWSAccessEvents).
	Where(gql.Match(colWSAccessEvents.AccountID, "eq", gql.Param("v1"))).
	OrderBy(colWSAccessEvents.ID.Desc()).
	Select(colWSAccessEvents.ID, colWSAccessEvents.Version, colWSAccessEvents.UserID, colWSAccessEvents.MembershipID, colWSAccessEvents.Action, colWSAccessEvents.Comment, colWSAccessEvents.ChangeCount, colWSAccessEvents.CreatedAt)
var wsInviteHistory = wsHistory.Where(gql.AnyOf(
	gql.Match(colWSAccessEvents.Action, "eq", "account_invite_issued"),
	gql.Match(colWSAccessEvents.Action, "eq", "account_invite_revoked"),
	gql.Match(colWSAccessEvents.Action, "eq", "account_invite_accepted"),
))
var wsInviteHistoryFirst = mustStoreRows(wsInviteHistory.Limit(gql.Param("v2")))
var wsInviteHistoryBefore = mustStoreRows(wsInviteHistory.Where(gql.Match(colWSAccessEvents.ID, "lt", gql.Param("v2"))).Limit(gql.Param("v3")))

var wsHistoryFirst = mustStoreRows(wsHistory.Limit(gql.Param("v2")))
var wsHistoryBefore = mustStoreRows(wsHistory.Where(gql.Match(colWSAccessEvents.ID, "lt", gql.Param("v2"))).Limit(gql.Param("v3")))

var colWSAccountSourcesSection = newAccessSection(
	colWSAccountSources.Table,
	"account_source",
	colWSAccountSources.AccountID,
	[]storeColumn{colWSAccountSources.SourceName},
	colWSAccountSources.CanWrite,
)

var colWSLabelRolesSection = newAccessSection(
	colWSLabelRoles.Table,
	"delegated_role",
	colWSLabelRoles.AccountID,
	[]storeColumn{colWSLabelRoles.RoleName},
)

var colWSLabelsSection = newAccessSection(
	colWSLabels.Table,
	"label",
	colWSLabels.AccountID,
	[]storeColumn{colWSLabels.LabelID},
	colWSLabels.Name,
	colWSLabels.Description,
	colWSLabels.RoleName,
)

var colWSLabelSourcesSection = newAccessSection(
	colWSLabelSources.Table,
	"label_source",
	colWSLabelSources.AccountID,
	[]storeColumn{colWSLabelSources.LabelID, colWSLabelSources.SourceName},
	colWSLabelSources.CanWrite,
)

var colWSLabelAssignmentsSection = newAccessSection(
	colWSLabelAssignments.Table,
	"label_assignment",
	colWSLabelAssignments.AccountID,
	[]storeColumn{colWSLabelAssignments.MembershipID},
	colWSLabelAssignments.LabelID,
)

var colWSTeamsSection = newAccessSection(
	colWSTeams.Table,
	"team",
	colWSTeams.AccountID,
	[]storeColumn{colWSTeams.TeamID},
	colWSTeams.Name,
	colWSTeams.Description,
	colWSTeams.Archived,
)

var colWSTeamTopicsSection = newAccessSection(
	colWSTeamTopics.Table,
	"review_topic",
	colWSTeamTopics.AccountID,
	[]storeColumn{colWSTeamTopics.TeamID, colWSTeamTopics.Position},
	colWSTeamTopics.Topic,
)

var colWSTeamGrantsSection = newAccessSection(
	colWSTeamGrants.Table,
	"team_member",
	colWSTeamGrants.AccountID,
	[]storeColumn{colWSTeamGrants.TeamID, colWSTeamGrants.MembershipID},
	colWSTeamGrants.CanReview,
	colWSTeamGrants.CanPublish,
)

var wsMembersQuery = gql.Rows(colWSMembers).As("m").
	Join("inner", colWSUsers, "u",
		gql.At("u", gql.Match(colWSUsers.ID, "eq", gql.Ref("m", colWSMembers.UserID))),
	).
	Where(
		gql.Match(colWSMembers.AccountID, "eq", gql.Param("v1")), gql.Match(colWSMembers.Active, "eq", 1),
		gql.Match(colWSMembers.UserID, "gt", gql.Param("v2")),
	).
	OrderBy(colWSMembers.UserID.Asc()).
	Select(
		colWSMembers.UserID, colWSMembers.Role, colWSMembers.ID, rowField("u", colWSUsers.LocalID),
		rowField("u", colWSUsers.CredentialKey),
	)
var wsMembersAll = mustStoreRows(wsMembersQuery)
var wsMembersPage = mustStoreRows(wsMembersQuery.Limit(gql.Param("v3")))

var wsDeleteAssignment = mustStoreRows(gql.Rows(colWSLabelAssignments).
	Where(
		gql.Match(colWSLabelAssignments.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSLabelAssignments.MembershipID, "eq", gql.Param("v2")),
	).Delete())

var wsDeleteTeamGrants = mustStoreRows(gql.Rows(colWSTeamGrants).
	Where(
		gql.Match(colWSTeamGrants.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSTeamGrants.MembershipID, "eq", gql.Param("v2")),
	).Delete())

// The member's own grant and the presence of any active reviewer or
// publisher are different questions. Correlate both checks to the same team.
func teamHasRight(right storeColumn) any {
	grant := gql.Rows(colWSTeamGrants).As("r").
		Join("inner", colWSMembers, "m", gql.At("m",
			gql.Match(colWSMembers.ID, "eq", gql.Ref("r", colWSTeamGrants.MembershipID)),
			gql.Match(colWSMembers.Active, "eq", 1))).
		Where(gql.At("r",
			gql.Match(colWSTeamGrants.AccountID, "eq", gql.Ref("t", colWSTeams.AccountID)),
			gql.Match(colWSTeamGrants.TeamID, "eq", gql.Ref("t", colWSTeams.TeamID)),
			gql.Match(right, "eq", 1)))
	return rowCase(1, 0, gql.Exists(grant))
}
