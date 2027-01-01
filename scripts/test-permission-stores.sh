#!/usr/bin/env bash
# Build once and give each server a fresh directory. The test fixture owns
# the temporary databases, containers and anonymous volumes.
set -euo pipefail
cd "$(dirname "$0")/../serv"
work="$(mktemp -d)"
trap 'rm -f "$work/store.test"; rmdir "$work"' EXIT
go test -c -o "$work/store.test" .
if [[ $# -eq 0 ]]; then set -- sqlite postgres mysql mariadb; fi
failed=0
for database in "$@"; do
  echo "Testing permissions on $database"
  GJ_TEST_CHAT_DB="$database" "$work/store.test" -test.v -test.timeout=6m -test.run='^TestPermissionStoreDialect$' || failed=1
done
exit "$failed"
