---
title: "Source Mode"
description: "Use source-local configuration, capabilities, and reloads for agentic deployments."
nav_group: "agentic"
doc_kind: "guide"
weight: 40
---

## Sources as the unit of ownership

Source mode replaces one monolithic database assumption with named external sources. A source can represent a database, filesystem, code index, or OpenAPI surface. DeepORG system roots and workflows are built-in features configured through the optional top-level `system:` and `workflows:` sections, not sources.

```yaml
sources:
  - name: app
    kind: database
    type: postgres
    capabilities:
      data.read: true
      data.write: true
  - name: docs
    kind: file
    capabilities:
      files.list: true
      files.read: true
```

External-source capabilities are centralized in the source capability registry. Built-in system and workflow capabilities use the separate feature capability registry. Neither category should be invented ad hoc by catalog, security, MCP, or config code.

{{< verified by="TestSourceCardsUseCapabilityRegistry" file="core/internal/catalog/build_test.go" line="84" >}}
{{< verified by="TestSecurityNanoRowsCoverSourceCapabilityRegistry" file="serv/control_plane_graphql_test.go" line="1550" >}}

## Access defaults

```yaml
identity:
  namespace_claim: account_id
  user_id_claim: sub

sources:
  - name: app
    kind: database
    type: postgres
    access:
      read: account
      write: blocked
      delete: blocked
      namespace_column: account_id
      missing_namespace_column: block
```

The generated filters use trusted identity values from the request context. Client variables named `account_id` or `user_id` are not trusted for generated source-mode checks.

## Artifact identity

DeepORG binds each request to a verified login and an active account. Personal queries, fragments and workflows live in `gj_artifacts` in the managed store. Named operations run dynamically. They never save themselves.

{{< verified by="TestDynamicQueriesNeverSaveImplicitly" file="serv/artifact_overlay_test.go" line="96" >}}

## Agentic environment

Use [Setup](/start/quick-start/) to connect databases. The server reads settings from the store on startup. See [Deployment](/configure/environment-production/) for the environment variables used to locate and unlock it.

## Source-scoped reloads

Config updates that touch only one source can use a source-scoped reload path. DeepORG stages the config, validates the runtime, swaps the changed source, and preserves unrelated sources when the transaction succeeds.

{{< verified by="TestHandleUpdateCurrentConfig_SourcePatchUsesSourceScopedReload" file="serv/mcp_config_transaction_test.go" line="598" >}}
{{< verified by="TestGraphQLConfigUpdateSourcesPatchPreservesSourcesAndRecordsCatalogEvent" file="serv/control_plane_graphql_test.go" line="1827" >}}
