---
title: "Configure"
description: "Configure sources, databases, auth, caching, uploads, OpenAPI, and production settings."
nav_group: "configure"
weight: 5
---

Start with [How Configuration Works](/configure/how-it-works/) to see how the server stores settings. Choose a guide below to change a connection or its permissions.

| Page | What it covers |
| --- | --- |
| [How Configuration Works](/configure/how-it-works/) | Set up the database, review a proposed change or replace the stored settings. |
| [Sources](/configure/sources-mode/) | Connect databases, files, APIs and code repositories. |
| [Database Config](/configure/database/) | Single and multi-database connection settings, pools, TLS, table mapping, and relationships. |
| [Auth And RBAC](/configure/auth-rbac/) | JWT/OIDC auth, identity claims, role queries, source access, table rules, and column controls. |
| [Caching And Redis](/configure/caching-redis/) | Response cache keys, stale-while-revalidate, Redis sharing, and invalidation. |
| [Discovery Cache And Semantic Search](/configure/discovery-semantic-search/) | Cache-first schema generations, single-node and horizontal coordination, Ax embeddings, dimensions, and hybrid catalog retrieval. |
| [Uploads And Filesystems](/configure/uploads-filesystems/) | File sources, uploads, local/S3/GCS backends, presigned URLs, and read-only policy. |
| [OpenAPI Config](/configure/openapi-config/) | API sources, spec discovery, auth, joins, result paths, and operation overrides. |
| [Environment And Production](/configure/environment-production/) | Choose a store and keep the secret key safe. |

Use `sources` to describe the databases, APIs and other systems DeepORG can query.
