#!/bin/bash
# Starts PostgreSQL with a synchronous standby for B05, or removes both.
# Everything is on the disk of the machine, and every commit is written there
# twice before it counts.
#
#   bench/postgres-pair.sh up      prints the DSN
#   bench/postgres-pair.sh down
set -euo pipefail
image=postgres:18.7
if [ "${1:-}" = down ]; then
  docker rm -f -v aegis-b05-a aegis-b05-b > /dev/null
  docker network rm aegis-b05 > /dev/null
  exit
fi
[ "${1:-}" = up ] || { sed -n '2,8p' "$0"; exit 1; }
docker network create aegis-b05 > /dev/null
docker run -d --name aegis-b05-a --network aegis-b05 -p 127.0.0.1:15432:5432 -e POSTGRES_HOST_AUTH_METHOD=trust "$image" \
  postgres -c max_connections=100 > /dev/null
until docker logs aegis-b05-a 2>&1 | grep -q 'init process complete' && docker exec aegis-b05-a pg_isready -q -h 127.0.0.1; do sleep 0.2; done
docker exec -u postgres aegis-b05-a bash -c 'echo "host replication all all trust" >> "$PGDATA/pg_hba.conf"; psql -qc "SELECT pg_reload_conf()" > /dev/null'
docker run -d --name aegis-b05-b --network aegis-b05 -u postgres --entrypoint bash "$image" -c '
  pg_basebackup -h aegis-b05-a -U postgres -D /var/lib/postgresql/standby -R -c fast && exec postgres -D /var/lib/postgresql/standby' > /dev/null
docker exec -u postgres aegis-b05-a psql -qc "ALTER SYSTEM SET synchronous_standby_names = '*'" -c "SELECT pg_reload_conf()" > /dev/null
until [ "$(docker exec -u postgres aegis-b05-a psql -Atc "SELECT count(*) FROM pg_stat_replication WHERE sync_state = 'sync'")" = 1 ]; do sleep 0.2; done
echo "postgres://postgres@127.0.0.1:15432/postgres?sslmode=disable"
