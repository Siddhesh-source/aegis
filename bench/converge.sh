#!/bin/bash
# Starts what cmd/converge needs, runs it with the given options, and removes
# the servers. They listen on this machine only.
set -euo pipefail
trap 'docker rm -f seki-b13-redis seki-b13-postgres > /dev/null' EXIT
docker run -d --name seki-b13-redis --network host redis:8.12.2 redis-server --bind 127.0.0.1 --port 6395 --save '' --maxmemory-policy noeviction > /dev/null
docker run -d --name seki-b13-postgres --network host -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18.7 -c listen_addresses=127.0.0.1 -c port=5435 > /dev/null
until docker exec seki-b13-redis redis-cli -p 6395 ping > /dev/null 2>&1; do sleep 0.1; done
# The first start of PostgreSQL has no network, so this waits for the second.
until docker exec seki-b13-postgres pg_isready -q -h 127.0.0.1 -p 5435; do sleep 0.2; done
go run ./cmd/converge -redis 127.0.0.1:6395 -postgres "postgres://postgres@127.0.0.1:5435/postgres?sslmode=disable" "$@"
