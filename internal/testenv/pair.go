package testenv

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/exec"
)

// Pair is a primary with one replica, which can take its place. Both run in
// one container.
type Pair struct {
	Addrs []string // of the Sentinels for Redis, of both servers for PostgreSQL

	c     testcontainers.Container
	ports []string // of the two servers
	first bool     // whether ports[0] is the primary
	lib   string   // shell functions
}

// Master is the name under which Sentinel knows the primary.
const Master = "aegis"

// Sentinel stops for 30 seconds when its clock jumps, as it can in a virtual
// machine. So the longest wait is much longer than a failover.
const redisPair = `
server() {
  mkdir -p /tmp/$1; rm -f /tmp/$1/dump.rdb # left from copying: a killed server has lost its memory
  redis-server --port $1 --dir /tmp/$1 --daemonize yes --save "" --repl-diskless-sync-delay 0 --maxmemory-policy noeviction --protected-mode no --pidfile /tmp/$1.pid "${@:2}"
}
until_ok() { SECONDS=0; while [ $SECONDS -lt 90 ]; do eval "$1" && return; sleep 0.05; done; echo "never: $1"; exit 1; }
watched() { redis-cli -p $S1 sentinel get-master-addr-by-name ` + Master + ` | tail -1; }
in_sync() { redis-cli -p $1 info replication | grep -q master_link_status:up; }
known() { for s in $S1 $S2 $S3; do redis-cli -p $s info sentinel | grep -q "status=ok,address=127.0.0.1:$1,slaves=1,sentinels=3" || return 1; done; }
`

// RedisPair starts a primary, a replica and three Sentinels.
func RedisPair(t testing.TB) *Pair {
	t.Helper()
	p, addrs := pair(t, redisImage, "", 5)
	p.Addrs = addrs[2:]
	p.lib = "S1=" + p.port(2) + " S2=" + p.port(3) + " S3=" + p.port(4) + redisPair
	p.run(t, `
server $1
server $2 --replicaof 127.0.0.1 $1
until_ok "in_sync $2"
for s in $S1 $S2 $S3; do
  printf 'port %s\nprotected-mode no\nsentinel monitor `+Master+` 127.0.0.1 %s 2\nsentinel down-after-milliseconds `+Master+` 1000\nsentinel failover-timeout `+Master+` 2000\n' $s $1 > /tmp/$s.conf
  redis-server /tmp/$s.conf --sentinel --daemonize yes
done
until_ok "known $1"`)
	return p
}

const postgresPair = `
start() { pg_ctl -D /tmp/$1 -o "-p $1" -l /tmp/$1.log -w start > /dev/null || { tail /tmp/$1.log; exit 1; }; }
until_ok() { SECONDS=0; while [ $SECONDS -lt 60 ]; do eval "$1" && return; sleep 0.05; done; echo "never: $1"; tail /tmp/*.log; exit 1; }
copy() { rm -rf /tmp/$2; pg_basebackup -h 127.0.0.1 -p $1 -D /tmp/$2 -R -c fast && start $2; }
in_sync() { [ "$(psql -h 127.0.0.1 -p $1 -Atc "SELECT count(*) FROM pg_stat_replication WHERE sync_state = 'sync' AND state = 'streaming'")" = 1 ]; }
`

// PostgresPair starts a primary whose commits wait for its standby.
func PostgresPair(t testing.TB) *Pair {
	t.Helper()
	p, addrs := pair(t, postgresImage, "postgres", 2)
	p.Addrs = addrs
	p.lib = postgresPair
	p.run(t, `
initdb -D /tmp/$1 -A trust > /dev/null
echo "host all all all trust
host replication all all trust" >> /tmp/$1/pg_hba.conf
echo "listen_addresses = '*'
unix_socket_directories = '/tmp'
max_connections = 200
wal_receiver_status_interval = 1
synchronous_standby_names = '*'" >> /tmp/$1/postgresql.conf
start $1
copy $1 $2
until_ok "in_sync $1"`)
	return p
}

// DSN is the connection string of both PostgreSQL servers.
func (p *Pair) DSN() string {
	return "postgres://postgres@" + strings.Join(p.Addrs, ",") + "/postgres?sslmode=disable"
}

// FailRedis takes the primary away and waits until Sentinel has replaced it.
// The old one is killed; or it only stops for that time, and then goes on
// until Sentinel tells it that it was replaced.
func (p *Pair) FailRedis(t testing.TB, kill bool) {
	t.Helper()
	signal, after := "STOP", "kill -CONT $(cat /tmp/$1.pid)\nuntil_ok \"in_sync $1\""
	if kill {
		signal, after = "KILL", "server $1 --replicaof 127.0.0.1 $2\nuntil_ok \"in_sync $1\""
	}
	p.run(t, `kill -`+signal+` $(cat /tmp/$1.pid)
until_ok "watched | grep -qx $2"
until_ok "redis-cli -p $2 role | grep -q master"
`+after+`
until_ok "known $2"`)
	p.first = !p.first
}

// FailPostgres promotes the standby. The old primary is stopped before, as it
// must be; or it goes on for a while, as if nobody could reach it. Then the
// old one becomes the new standby.
func (p *Pair) FailPostgres(t testing.TB, fence bool) {
	t.Helper()
	stop := "pg_ctl -D /tmp/$1 -m immediate stop > /dev/null\n"
	promote := "pg_ctl -D /tmp/$2 -w promote > /dev/null\n"
	if fence {
		p.run(t, stop+promote+"copy $2 $1\nuntil_ok \"in_sync $2\"")
	} else {
		p.run(t, promote+"sleep 1\n"+stop+"copy $2 $1\nuntil_ok \"in_sync $2\"")
	}
	p.first = !p.first
}

// StopStandby leaves the PostgreSQL primary alone until StartStandby.
func (p *Pair) StopStandby(t testing.TB) {
	t.Helper()
	p.run(t, "pg_ctl -D /tmp/$2 -m immediate stop > /dev/null")
}

// StartStandby ends StopStandby.
func (p *Pair) StartStandby(t testing.TB) {
	t.Helper()
	p.run(t, "start $2\nuntil_ok \"in_sync $1\"")
}

// SQL runs a statement on the PostgreSQL primary.
func (p *Pair) SQL(t testing.TB, sql string) string {
	t.Helper()
	return p.run(t, "psql -h 127.0.0.1 -p $1 -Atc \"$3\"", sql)
}

func pair(t testing.TB, image, user string, n int) (*Pair, []string) {
	t.Helper()
	ports, addrs, bindings := samePorts(t, n)
	c, err := testcontainers.Run(t.Context(), image, testcontainers.WithExposedPorts(ports...),
		testcontainers.WithConfigModifier(func(c *container.Config) { c.User = user }),
		testcontainers.WithHostConfigModifier(func(c *container.HostConfig) {
			c.PortBindings = bindings
			c.Tmpfs = map[string]string{"/tmp": "mode=1777"} // these tests stop programs, not machines
		}),
		testcontainers.WithEntrypoint("sleep", "infinity"))
	testcontainers.CleanupContainer(t, c, testcontainers.StopTimeout(time.Second))
	must(t, "start "+image, err)
	return &Pair{c: c, ports: ports, first: true}, addrs
}

func (p *Pair) port(i int) string { return p.ports[i] }

// run runs a script where $1 is the primary and $2 the other server.
func (p *Pair) run(t testing.TB, script string, args ...string) string {
	t.Helper()
	a, b := p.ports[0], p.ports[1]
	if !p.first {
		a, b = b, a
	}
	code, out, err := p.c.Exec(t.Context(), append([]string{"bash", "-c", "set -e\n" + p.lib + script, "pair", a, b}, args...), exec.Multiplexed())
	must(t, "run in the container", err)
	text, err := io.ReadAll(out)
	must(t, "run in the container", err)
	if code != 0 {
		t.Fatalf("the pair of servers: exit %d: %s", code, text)
	}
	return strings.TrimSpace(string(text))
}
