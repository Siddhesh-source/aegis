#!/bin/bash
# Starts one Redis for B06, one more for a second region on port 6394, and a cluster of three primaries for B09, or removes
# them. They listen on this machine only. The bus of the cluster has no TLS:
# never do that in a deployment. cmd/overload uses the one of B06, for B10 to B12.
#
#   bench/redis.sh up      prints the options of cmd/nodes
#   bench/redis.sh down
set -euo pipefail
image=redis:8.12.2
if [ "${1:-}" = down ]; then
  docker rm -f seki-bench seki-bench-region seki-bench-1 seki-bench-2 seki-bench-3 > /dev/null
  exit
fi
[ "${1:-}" = up ] || { sed -n '2,8p' "$0"; exit 1; }
start() { docker run -d --name "$1" --network host "$image" redis-server --bind 127.0.0.1 --port "$2" --save '' --maxmemory-policy noeviction "${@:3}" > /dev/null; }
start seki-bench 6390
start seki-bench-region 6394
for i in 1 2 3; do
  start "seki-bench-$i" "639$i" --cluster-enabled yes --cluster-port "1639$i" --cluster-bus-port-protected-mode no
done
for i in 0 1 2 3; do until docker exec seki-bench redis-cli -p "639$i" ping > /dev/null 2>&1; do sleep 0.1; done; done
docker exec seki-bench redis-cli --cluster create 127.0.0.1:6391 127.0.0.1:6392 127.0.0.1:6393 --cluster-yes > /dev/null
for i in 1 2 3; do until docker exec seki-bench redis-cli -p "639$i" cluster info | grep -q cluster_state:ok; do sleep 0.1; done; done
echo "-redis 127.0.0.1:6390 -cluster 127.0.0.1:6391,127.0.0.1:6392,127.0.0.1:6393"
