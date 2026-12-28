-- Compute the FTS metadata once. A correlated scan of sqlite_master for
-- every column makes discovery of wide schemas exceed the startup timeout.
WITH fts_tables AS (
  SELECT name, sql FROM sqlite_master
  WHERE type = 'table' AND sql LIKE '%using fts%'
)
SELECT
  'main' as "schema",
  m.name as "table",
  p.name as "column",
  COALESCE(NULLIF(LOWER(p.type), ''), 'text') as "type",
  (p."notnull" > 0) as not_null,
  (p.pk > 0) as primary_key,
  EXISTS (
    SELECT 1
    FROM pragma_index_list(m.name) il
    JOIN pragma_index_info(il.name) ii ON ii.name = p.name
    WHERE il."unique" = 1
      AND il.partial = 0
    GROUP BY il.name
    HAVING COUNT(*) = 1
  ) as unique_key,
  (LOWER(p.type) IN ('json', 'jsonb') OR p.name = 'tags' OR p.name LIKE '%\_ids' ESCAPE '\') as is_array,
  (m.name, p.name) IN (
    SELECT content.name, fp.name
    FROM fts_tables fm
    JOIN sqlite_master content ON fm.sql LIKE '%content=''' || content.name || '''%'
    JOIN pragma_table_info(fm.name) fp
    WHERE fm.sql LIKE '%using fts5%'
  ) as full_text,
  'main' as foreignkey_schema,
  COALESCE(fk."table", '') as foreignkey_table,
  COALESCE(fk."to", '') as foreignkey_column,
  -- INTEGER PRIMARY KEY aliases the rowid unless SQLite built a separate
  -- primary key index (composite, WITHOUT ROWID or inline DESC).
  CASE WHEN p.pk = 1 AND lower(p.type) = 'integer' THEN
    NOT EXISTS (SELECT 1 FROM pragma_index_list(m.name) pk WHERE pk.origin = 'pk')
  ELSE 0 END as is_auto_increment
FROM sqlite_master m
JOIN pragma_table_info(m.name) p
LEFT JOIN pragma_foreign_key_list(m.name) fk ON fk."from" = p.name
WHERE (m.type = 'table' OR m.type = 'view')
AND m.name NOT LIKE 'sqlite\_%' ESCAPE '\'
AND m.name NOT LIKE '\_gj\_%' ESCAPE '\'
AND (m.sql IS NULL OR LOWER(m.sql) NOT LIKE '%using fts%')
AND NOT EXISTS (
  SELECT 1 FROM fts_tables fm
  WHERE m.name IN (
      fm.name || '_data',
      fm.name || '_idx',
      fm.name || '_content',
      fm.name || '_docsize',
      fm.name || '_config'
    )
)
ORDER BY m.name, p.cid;
