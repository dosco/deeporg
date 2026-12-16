-- Match the major * 10000 + minor * 100 + patch convention used by the compiler.
WITH version_parts AS (
    SELECT CAST(sqlite_version() AS INTEGER) AS major,
           substr(sqlite_version(), instr(sqlite_version(), '.') + 1) AS minor_patch
)
SELECT major * 10000 + CAST(minor_patch AS INTEGER) * 100 +
       CAST(substr(minor_patch, instr(minor_patch, '.') + 1) AS INTEGER) AS db_version,
       'main' AS db_schema, 'sqlite' AS db_name
FROM version_parts;
