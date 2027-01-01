#!/usr/bin/env bash
# Disposable mutation-driver matrix. The installation-store tests have their own fixtures.
set -euo pipefail
cd "$(dirname "$0")/.."
dir=$(mktemp -d)
ids=()
cleanup() {
  if (( ${#ids[@]} )); then docker rm -fv "${ids[@]}" >/dev/null; fi
  rm -rf "$dir"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
pw=Test$(openssl rand -hex 12)
export GOMAXPROCS=${GOMAXPROCS:-8}
start() {
  local id addr kind
  kind=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')
  if [[ $1 != REDIS && -n ${GJ_STRESS_DBS:-} && ,$GJ_STRESS_DBS, != *,"$kind",* ]]; then return; fi
  id=$(docker run --rm -d -p "127.0.0.1::$2" "${@:3}")
  ids+=("$id")
  addr=$(docker port "$id" "$2/tcp")
  export "GJ_STRESS_$1=$addr"
  printf '%s' "$id" > "$dir/$1"
}
ready() {
  local name=$1 i
  shift
  [[ -f "$dir/$name" ]] || return 0
  for ((i=0;i<150;i++)); do
    if docker exec "$(cat "$dir/$name")" "$@" >/dev/null 2>&1; then return; fi
    sleep 1
  done
  echo "Timed out starting $name" >&2
  return 1
}

start REDIS 6379 redis:8-alpine
start ORACLE 1521 -e ORACLE_PASSWORD="$pw" -e APP_USER=features -e APP_USER_PASSWORD="$pw" gvenzl/oracle-free:23-full
start MSSQL 1433 --platform linux/amd64 -e MSSQL_PID=Developer -e ACCEPT_EULA=Y -e MSSQL_SA_PASSWORD="$pw" -e MSSQL_MEMORY_LIMIT_MB=2048 mcr.microsoft.com/mssql/server:2022-latest
start CASSANDRA 9042 -e MAX_HEAP_SIZE=1G -e HEAP_NEWSIZE=150M cassandra:5
start MONGODB 27017 mongo:7 --replSet rs0 --bind_ip_all
start CLICKHOUSE 9000 -e CLICKHOUSE_USER=features -e CLICKHOUSE_PASSWORD="$pw" clickhouse/clickhouse-server:25.8
start POSTGRES 5432 -e POSTGRES_PASSWORD="$pw" postgres:15
start MYSQL 3306 -e MYSQL_ROOT_PASSWORD="$pw" -e MYSQL_DATABASE=features mysql:8.0
start MARIADB 3306 -e MYSQL_ROOT_PASSWORD="$pw" -e MYSQL_DATABASE=features mariadb:10.11
# Compile once while the servers start. GOFLAGS=-race enables race checking.
go test -c -o "$dir/revision.test" ./tests/revision
if [[ -f "$dir/MONGODB" ]]; then
  ready MONGODB mongosh --quiet --eval 'db.adminCommand({ping:1})'
  docker exec "$(cat "$dir/MONGODB")" mongosh --quiet --eval 'rs.initiate({_id:"rs0",members:[{_id:0,host:"localhost:27017"}]})'
  ready MONGODB mongosh --quiet --eval 'quit(db.hello().isWritablePrimary ? 0 : 1)'
fi
ready POSTGRES pg_isready -h 127.0.0.1 -U postgres
ready MYSQL mysql -h127.0.0.1 -uroot -p"$pw" features -e 'select 1'
ready MARIADB mariadb -h127.0.0.1 -uroot -p"$pw" features -e 'select 1'
ready ORACLE healthcheck.sh
ready MSSQL /opt/mssql-tools18/bin/sqlcmd -C -S localhost -U sa -P "$pw" -Q 'select 1'
ready CASSANDRA cqlsh -e 'describe keyspaces'
ready CLICKHOUSE clickhouse-client --user features --password "$pw" --query 'SELECT 1'

ready REDIS redis-cli ping

export GJ_REVISION_REDIS_URL="redis://$GJ_STRESS_REDIS"
[[ ! -f "$dir/MONGODB" ]] || export GJ_REVISION_MONGO_URI="mongodb://$GJ_STRESS_MONGODB/?directConnection=true&replicaSet=rs0"
[[ ! -f "$dir/CASSANDRA" ]] || export GJ_REVISION_CASSANDRA_ADDR="$GJ_STRESS_CASSANDRA"
[[ ! -f "$dir/CLICKHOUSE" ]] || export GJ_REVISION_CLICKHOUSE_ADDR="features:$pw@$GJ_STRESS_CLICKHOUSE"
[[ ! -f "$dir/POSTGRES" ]] || export GJ_STRESS_POSTGRES="postgres://postgres:$pw@$GJ_STRESS_POSTGRES/postgres?sslmode=disable"
[[ ! -f "$dir/MYSQL" ]] || export GJ_STRESS_MYSQL="root:$pw@tcp($GJ_STRESS_MYSQL)/features?multiStatements=true&parseTime=true"
[[ ! -f "$dir/MARIADB" ]] || export GJ_STRESS_MARIADB="root:$pw@tcp($GJ_STRESS_MARIADB)/features?multiStatements=true&parseTime=true"
[[ ! -f "$dir/MSSQL" ]] || export GJ_STRESS_MSSQL="sqlserver://sa:$pw@$GJ_STRESS_MSSQL?database=master&encrypt=disable"
[[ ! -f "$dir/ORACLE" ]] || export GJ_STRESS_ORACLE="oracle://features:$pw@$GJ_STRESS_ORACLE/FREEPDB1"
# Each driver runs its feature-specific contracts sequentially on both
# providers. Isolate their tables from discovery in the load test.
contracts() {
  local db=$1 dsn=$2 run log cache url
  run='CoreDataFeaturesSQL|RequireOneSQL|RevisionUpdates'
  case "$db" in
    sqlite|postgres|mysql|mariadb|mssql) run="$run|GoalSQL|OutcomeSQL" ;;
  esac
  case "$db" in
    postgres) run="$run|CoreFeaturesMixedSources" ;;
    bigquery|redshift|snowflake) run="$run|WarehouseMutationJournals" ;;
    native) run='RequireOneCassandra|RequireOneClickHouseFailsClosed|WideRevisionUpdates|RequireOneMongo|MongoRevisionUpdates|MongoMutationJournals' ;;
  esac
  run="^Test($run)$"
  if [[ $db == native ]]; then
    run="$run/^(cassandra|clickhouse|replica_set|GJ_REVISION_MONGO_URI)$"
  fi
  for cache in memory redis; do
    url=
    if [[ $cache == redis ]]; then url=$GJ_REVISION_REDIS_URL; fi
    log="$dir/$db-$cache.log"
    if ! GOMAXPROCS=2 GJ_REVISION_REDIS_URL="$url" GJ_REVISION_DB="$db" GJ_REVISION_DSN="$dsn" \
      "$dir/revision.test" -test.v -test.timeout=15m -test.run "$run" >"$log" 2>&1 ||
      grep -Eq -- '--- SKIP:|no tests to run' "$log"; then
      echo "Failed contracts on $db with $cache" >&2
      cat "$log" >&2
      return 1
    fi
    echo "Passed contracts on $db with $cache"
  done
}

if [[ -z ${GJ_STRESS_DBS:-} && ${GJ_STRESS_QUICK:-0} != 1 ]]; then
  pids=()
  for db in sqlite postgres mysql mariadb mssql oracle bigquery redshift snowflake native; do
    key=GJ_STRESS_$(printf '%s' "$db" | tr '[:lower:]' '[:upper:]')
    contracts "$db" "${!key:-}" &
    pids+=("$!")
  done
  failed=0
  for pid in "${pids[@]}"; do wait "$pid" || failed=1; done
  if (( failed )); then exit 1; fi
fi

GJ_DATA_STRESS=1 "$dir/revision.test" -test.v -test.timeout=30m -test.run '^TestMutationDriverLoad$'
