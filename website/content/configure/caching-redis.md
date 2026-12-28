---
title: "Caching And Redis"
description: "Configure response caching, stale-while-revalidate, Redis backend selection, and invalidation."
nav_group: "configure"
doc_kind: "reference"
weight: 40
---

## Response cache

```yaml
caching:
  disable: false
  ttl: 3600
  fresh_ttl: 300
  exclude_tables:
    - audit_logs
```

`ttl` is the hard expiry. `fresh_ttl` controls stale-while-revalidate behavior. Mutations invalidate cache entries through tracked table and primary-key references.

{{< verified by="TestCacheKeyBuilder_DatabaseIsolation" file="core/cache_key_test.go" line="337" >}}
{{< verified by="TestRedisCache_PerEntryTTLsCapButDoNotExtendDefaults" file="serv/cache_redis_test.go" line="180" >}}

Cache keys include query/APQ identity, variables, role, user identity, and database scope. This is important in multi-database deployments: the same GraphQL operation against two source databases must not share a response entry.

{{< verified by="TestCacheKeyBuilder_RoleIsolation" file="core/cache_key_test.go" line="88" >}}
{{< verified by="TestBuildCacheKey_DatabaseScope" file="core/cache_key_test.go" line="350" >}}

## Redis backend

```yaml
redis:
  url: redis://cache.example.com:6379/0
```

Redis is useful when multiple DeepORG instances need shared cache state.

Replicas can use the same Redis or Valkey endpoint for cached responses,
background tasks and discovery. One instance publishes the active schema and
semantic search index. Each replica checks the snapshot and keeps a copy
in memory. A new replica can start without a shared directory.

When several replicas see the same stale response, one gets a short lease
to refresh it. If that replica stops, a later request can trigger a fresh
lookup after the lease expires. The query runs on the replica that received
the request.

A single DeepORG process can run discovery and semantic search without Redis.

See [Discovery Cache And Semantic Search](/configure/discovery-semantic-search/)
for cold and warm startup behavior and the Redis outage matrix.

## Remote fragments and filesystems

Remote fragments, OpenAPI calls, and filesystem tables add source-specific cache refs. Filesystem list queries include prefix refs so a write to `users/1/avatar.png` can invalidate both the exact key and affected list prefixes.

{{< verified by="TestRemoteFragmentRefs_FilesystemListIncludesRootPrefix" file="core/cache_response_test.go" line="61" >}}
{{< verified by="TestRedisCache_FilterExcludedSourceScopedRefs" file="serv/cache_redis_test.go" line="210" >}}
