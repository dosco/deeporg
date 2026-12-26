---
title: "Sources"
description: "Configure named sources and capabilities for databases, files, APIs, code, and system surfaces."
nav_group: "configure"
doc_kind: "reference"
weight: 10
---

## How to connect a source

Open **Admin → Setup** to connect a database. DeepORG keeps the connection and its access rules in the installation database. A fresh installation has an empty list of sources.

Here is one entry in the [stored settings](/configure/how-it-works/).

```yaml
sources:
  - name: orders
    kind: database
    type: postgres
    host: db.internal
    dbname: orders
    user: reports
    read_only: true
    access:
      read: authenticated
```

Use `kind: code` for a code index, `kind: file` for documents, or `kind: api` for an API with an inline OpenAPI document. Each source has its own capabilities and access rules. You can [connect several databases](/integrations/multi-database/) in the same installation.

## How access works

DeepORG checks the signed-in person’s membership in the selected account. Use [source access rules](/configure/auth-rbac/) to limit the rows and columns they can read. Saving a query gives it a name. Access is checked again every time someone runs it.

DeepORG 4 requires every provider to appear in `sources`. It rejects the older top-level `database` and `databases` settings.
