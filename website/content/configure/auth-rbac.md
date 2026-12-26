---
title: "Auth And RBAC"
description: "Configure authentication, role queries, table permissions, row filters, and column blocking."
nav_group: "configure"
doc_kind: "reference"
weight: 30
---

## How people sign in

The first person to complete setup becomes the installation administrator. Admins can invite people, reset passwords and assign memberships. After sign-in, a person can switch between the accounts they belong to. Removing membership stops access to that account.

## How source permissions work

DeepORG uses the verified user and account when it evaluates a query. You can map trusted identity claims to source permissions in the [stored settings](/configure/how-it-works/).

```yaml
identity:
  user_id_claim: sub
  role_claims: [role, roles]
  namespace_claim: account_id
  admin_roles: [admin]

sources:
  - name: app
    kind: database
    type: postgres
    access:
      read: account
      write: blocked
      delete: blocked
      namespace_column: account_id
      public_tables: [countries, plans]
      admin_tables: [audit_logs]
      blocked_tables: [internal_events]
```

{{< verified by="TestApplySourceAccessRulesGeneratesAccountFiltersAndClassifications" file="core/source_access_test.go" line="14" >}}

## Role query

Roles can come from SQL or GraphQL role queries. GraphQL role queries return fields that role predicates match against.

{{< verified by="TestGraphQLRoleQueryMatchesConfiguredRole" file="core/role_query_graphql_test.go" line="14" >}}

## Table permissions

Set access rules under `sources[].access`. Use grants to restrict which rows and columns a role can read. For instance, a support role may read customer names and ticket status without seeing payment details. DeepORG rejects the old `roles[].tables` format.

## Column and aggregate enforcement

Column allow-lists also apply inside expressions and aggregate metrics. If a role cannot read `price`, `sum(of: price)` and expression aggregates that reference `price` should fail the same way a direct `price` field would.

{{< verified by="Example_queryWithExprRoleAllowlist" file="tests/query_test.go" line="2468" >}}
