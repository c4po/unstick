#!/usr/bin/env bash
# A throw-away local Postgres 17 for the hub's tests (no Docker needed). It listens on 127.0.0.1 only, trusts local
# connections and runs with fsync off, so keep nothing in it that you care about.
#
#   hub/scripts/dev-db.sh start    create the cluster on first use, start it, make sure the test database exists
#   hub/scripts/dev-db.sh stop
#   hub/scripts/dev-db.sh status
#   hub/scripts/dev-db.sh url      print the connection string (this is also the default of the tests)
#
# Needs the Postgres 17 binaries: `brew install postgresql@17` (on Linux: the postgresql-17 package).
# Variables: UNSTICK_PG_BIN (directory with initdb and pg_ctl), UNSTICK_PG_DATA (data directory), UNSTICK_PG_PORT.
set -euo pipefail

port="${UNSTICK_PG_PORT:-54017}"
data="${UNSTICK_PG_DATA:-$HOME/.local/share/unstick-pg17}"
bin="${UNSTICK_PG_BIN:-}"
db=unstick_test
url="postgres://unstick@127.0.0.1:${port}/${db}?sslmode=disable"

if [ -z "$bin" ]; then
  for candidate in /opt/homebrew/opt/postgresql@17/bin /usr/local/opt/postgresql@17/bin /usr/lib/postgresql/17/bin; do
    if [ -x "$candidate/pg_ctl" ]; then bin="$candidate"; break; fi
  done
fi
if [ -z "$bin" ] && command -v pg_ctl >/dev/null 2>&1; then bin="$(dirname "$(command -v pg_ctl)")"; fi
if [ -z "$bin" ]; then
  echo "Postgres 17 binaries not found. Install them (brew install postgresql@17) or set UNSTICK_PG_BIN." >&2
  exit 1
fi

case "${1:-}" in
  start)
    if [ ! -f "$data/PG_VERSION" ]; then
      mkdir -p "$data"
      "$bin/initdb" --pgdata "$data" --username unstick --auth trust --encoding UTF8 >/dev/null
    fi
    if ! "$bin/pg_ctl" --pgdata "$data" status >/dev/null 2>&1; then
      "$bin/pg_ctl" --pgdata "$data" --wait --log "$data/server.log" \
        -o "-p ${port} -c listen_addresses=127.0.0.1 -c unix_socket_directories=${data} -c fsync=off -c synchronous_commit=off -c full_page_writes=off -c max_connections=400" \
        start >/dev/null
    fi
    if ! "$bin/psql" --host 127.0.0.1 --port "$port" --username unstick --dbname postgres --no-psqlrc --tuples-only \
      --command "SELECT 1 FROM pg_database WHERE datname = '${db}'" | grep -q 1; then
      "$bin/createdb" --host 127.0.0.1 --port "$port" --username unstick "$db"
    fi
    echo "$url"
    ;;
  stop)
    "$bin/pg_ctl" --pgdata "$data" --wait stop
    ;;
  status)
    "$bin/pg_ctl" --pgdata "$data" status
    ;;
  url)
    echo "$url"
    ;;
  *)
    echo "usage: $0 start|stop|status|url" >&2
    exit 2
    ;;
esac
