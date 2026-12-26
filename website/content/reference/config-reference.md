---
title: "Config Reference"
description: "Map the major DeepORG configuration areas to focused guides and canonical source docs."
nav_group: "reference"
doc_kind: "reference"
weight: 20
---

## Start here

[How Configuration Works](/configure/how-it-works/) explains the database store, the setup screens and the settings an administrator can change.

## Major sections

| Area | Guide |
| --- | --- |
| How configuration works | [How Configuration Works](/configure/how-it-works/) |
| Connections | [Sources](/configure/sources-mode/) |
| Database config | [Database Config](/configure/database/) |
| Auth and RBAC | [Auth And RBAC](/configure/auth-rbac/) |
| Caching and Redis | [Caching And Redis](/configure/caching-redis/) |
| Discovery cache and semantic search | [Discovery Cache And Semantic Search](/configure/discovery-semantic-search/) |
| Uploads and filesystems | [Uploads And Filesystems](/configure/uploads-filesystems/) |
| OpenAPI | [OpenAPI Config](/configure/openapi-config/) |
| Environment and production | [Environment And Production](/configure/environment-production/) |
| MCP | [MCP](/agentic/mcp/) and [MCP OAuth](/agentic/oauth/) |
| Built-in agent | [Server-Side Agent](/agentic/server-agent/) |
| Agent environment (`GJ_ENV_*`) | [Environment CLI Reference](/environment/cli-reference/) |
| Declared tasks | [Durable Verified Tasks](/agentic/tasks/) |
| Federation | [Apollo Federation](/integrations/federation/) |

## Canonical source

The full field-by-field reference remains in `CONFIG.md`. This site turns that file into a progressive reading path but does not replace the checked-in reference.

## Common source-mode skeleton

```yaml
identity:
  user_id_claim: sub
  namespace_claim: account_id
  role_claims: [role, roles]

sources:
  - name: app
    kind: database
    type: postgres
    default: true
    connection_string: postgres://reader@db.example.com/app
    access:
      read: account
      write: blocked
      delete: blocked

system:
  root_access:
    gj_catalog: authenticated
    gj_security: admin
    gj_runtime: admin
```


## Validation surfaces

| Change | Tests to look near |
| --- | --- |
| New source capability | `core/sourcecap`, catalog, security, MCP registration, and source access tests |
| New built-in feature capability | `core/featurecap`, system policy, security, MCP registration, and direct GraphQL tests |
| New config field | config decode/validation tests plus store tests |
| New API or file provider | source-mode normalization and runtime init tests |
| New security default | `gj_security`, active settings, and caller capability profile tests |

## Validation

Configuration changes should be validated through the existing config and subsystem tests, especially when adding source capabilities, MCP settings, OpenAPI fields, or security defaults.
