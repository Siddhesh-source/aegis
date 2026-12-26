// Command nodes measures whole nodes over gRPC: B06, B07 and B08 with one
// node, then B09 with one and with three.
//
//	nodes -redis ADDRESS -cluster ADDRESS,ADDRESS,... -for 10m
//
// B06 uses the one Redis. B09 asks how nodes scale, so its backend must not be
// the limit: it uses the cluster, for one node and for three, and is no result
// if a primary was busy more than 90% of the time.
// It builds and starts the nodes itself. Add -machine and -topology to write
// accepted results.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	pb "github.com/Siddhesh-source/seki/api/seki/v1"
	"github.com/Siddhesh-source/seki/internal/bound"
	"github.com/Siddhesh-source/seki/internal/evidence"
	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/service"
)

// The limit of each key, and the traffic of bench/targets.json.
const (
	keys      = 100_000
	skew      = 1.1
	burst     = 20
	perMinute = 6
	interval  = 60 * 1e6 / perMinute
	timeout   = time.Second // far below interval, see bound.Rate.Slack
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "nodes:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	single := flag.String("redis", "127.0.0.1:6379", "the Redis of B06")
	cluster := flag.String("cluster", "", "the primaries of a Redis Cluster for B09")
	rate := flag.Int("rate", 11000, "decisions a second for B06")
	length := flag.Duration("for", 10*time.Minute, "length of one run of B06")
	short := flag.Duration("scaling", 20*time.Second, "length of one run of B09")
	size := flag.Int("size", 4, "GOMAXPROCS of the node in B06")
	cores := flag.Int("cores", 1, "GOMAXPROCS of each node in B09")
	machine := flag.String("machine", "", "CPU, cores, memory, system")
	topology := flag.String("topology", "", "what runs where")
	flag.Parse()
	runtime.GOMAXPROCS(4) // more threads than cores in use only wake each other up; see D-033

	var commit string
	if *machine != "" && *topology != "" {
		var err error
		if commit, err = evidence.Commit(); err != nil {
			return err
		}
	}
	folder, err := os.MkdirTemp("", "nodes")
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)
	r := &rig{folder: folder, picks: zipf()}
	if err := r.prepare(ctx); err != nil {
		return err
	}

	var throughput, p99, over, scaling []float64
	var one, both []load.Report
	keep := func(l load.Report, err error) (load.Report, error) {
		if err == nil && l.Failed > 0 {
			err = fmt.Errorf("%d of %d decisions failed", l.Failed, l.Sent)
		}
		if err == nil {
			over = append(over, float64(len(l.Violations)))
			err = evidence.Write(os.Stdout, l)
		}
		return l, err
	}
	r.redis = strings.Split(*single, ",")
	err = r.with(ctx, 1, *size, func(send sender) error {
		if _, err := load.Run(ctx, plan(*rate, 10*time.Second), nil, send); err != nil { // warm
			return err
		}
		for range 3 {
			l, err := keep(load.Run(ctx, plan(*rate, *length), r.bound(), send))
			if err != nil {
				return err
			}
			one = append(one, l)
			throughput, p99 = append(throughput, l.Achieved), append(p99, float64(l.P99)/1e6)
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.redis, r.cluster = strings.Split(*cluster, ","), true
	var busiest []float64
	for range 3 {
		var achieved [2]float64
		for i, n := range []int{1, 3} {
			err := r.with(ctx, n, *cores, func(send sender) error {
				// Far more than the nodes can do: what they achieve is their capacity.
				before, err := r.busy(ctx)
				if err != nil {
					return err
				}
				l, err := keep(load.Run(ctx, saturating(n, *short), r.bound(), send))
				if err != nil {
					return err
				}
				after, err := r.busy(ctx)
				if err != nil {
					return err
				}
				most := 0.0
				for i := range after {
					most = max(most, (after[i]-before[i])/l.Seconds)
				}
				both, busiest, achieved[i] = append(both, l), append(busiest, most), l.Achieved
				if most > .9 {
					return fmt.Errorf("a primary was busy %.0f%% of the time, so this measures Redis", 100*most)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		scaling = append(scaling, achieved[1]/achieved[0]/3)
	}
	fmt.Printf("B06 %.0f\nB07 %.2f\nB08 %.0f\nB09 %.2f\nbusiest primary %.2f\n", throughput, p99, over, scaling, busiest)
	if commit == "" {
		return nil
	}
	save := func(target string, runs []float64, raw any) error {
		return evidence.Save(evidence.Result{Target: target, Commit: commit, Machine: *machine, Topology: *topology,
			Command: "go run ./cmd/nodes " + strings.Join(os.Args[1:], " "), Offered: float64(*rate), Runs: runs}, raw)
	}
	return errors.Join(save("B06", throughput, one), save("B07", p99, one), save("B08", over, append(one, both...)), save("B09", scaling, map[string]any{"runs": both, "busiest_primary": busiest}))
}

func plan(rate int, length time.Duration) load.Plan {
	return load.Plan{Rate: rate, Duration: length, Workers: 512, Timeout: timeout}
}

// saturating keeps 64 requests under way at every node. The schedule is far
// ahead of them all the time, so it sets only the number of requests.
func saturating(nodes int, length time.Duration) load.Plan {
	return load.Plan{Rate: 40_000 * nodes, Duration: length, Workers: 64 * nodes, Timeout: timeout}
}

type sender = func(context.Context, int) (load.Answer, error)

type rig struct {
	folder, token string
	redis         []string
	cluster       bool
	picks         []uint32
	round         int // fresh keys for each start of nodes
	start         time.Time
}

func (r *rig) bound() bound.Bound {
	return bound.Rate{Burst: burst, Interval: interval, Slack: timeout.Microseconds()}
}

// zipf draws the keys before the run, so that drawing costs nothing in it.
func zipf() []uint32 {
	z := rand.NewZipf(rand.New(rand.NewPCG(1, 2)), skew, 1, keys-1)
	picks := make([]uint32, 1<<22)
	for i := range picks {
		picks[i] = uint32(z.Uint64())
	}
	return picks
}

// busy returns how many seconds of CPU each primary has used.
func (r *rig) busy(ctx context.Context) ([]float64, error) {
	var all []float64
	for _, a := range r.redis {
		c := redis.NewClient(&redis.Options{Addr: a})
		info, err := c.Info(ctx, "cpu").Result()
		c.Close()
		if err != nil {
			return nil, err
		}
		var used float64
		for line := range strings.Lines(info) {
			name, value, _ := strings.Cut(strings.TrimSpace(line), ":")
			if name == "used_cpu_sys_main_thread" || name == "used_cpu_user_main_thread" {
				v, err := strconv.ParseFloat(value, 64)
				if err != nil {
					return nil, err
				}
				used += v
			}
		}
		if used == 0 {
			return nil, errors.New("redis does not tell how much CPU it used")
		}
		all = append(all, used)
	}
	return all, nil
}

func (r *rig) prepare(ctx context.Context) error {
	token, hash := service.NewToken()
	r.token = token
	r.round = int(time.Now().Unix())
	files := map[string]string{
		"key":          "only for measuring, not a secret!",
		"clients.json": fmt.Sprintf(`{"clients":[{"name":"rig","namespaces":["bench"],"tokens":[{"sha256":%q}]}]}`, hash),
		"bench.json": fmt.Sprintf(`{"namespace":"bench","policies":[{"id":"user","match":{"user":"*"},"partition":"user",
			"algorithm":{"type":"gcra","limit":%d,"window":"1m","burst":%d},"profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}}]}`, perMinute, burst),
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(r.folder, name), []byte(text), 0o600); err != nil {
			return err
		}
	}
	build := exec.CommandContext(ctx, "go", "build", "-o", filepath.Join(r.folder, "seki"), "./cmd/seki")
	build.Stderr = os.Stderr
	return build.Run()
}

func free() string              { return "127.0.0.1:0" }
func addr(i int) string         { return fmt.Sprintf("127.0.0.1:%d", 18081+i) }
func (r *rig) key(i int) string { return fmt.Sprintf("%d-%d", r.round, r.picks[i%len(r.picks)]) }

func (r *rig) configure() error {
	for i := range 3 {
		config, err := json.Marshal(map[string]any{
			"listen":    map[string]string{"rest": free(), "grpc": addr(i), "admin": free()},
			"plaintext": true, "redis": map[string]any{"addresses": r.redis, "cluster": r.cluster, "pool": 64},
			"key_secret_file": "key", "clients": "clients.json", "policies": []string{"bench.json"}, "drain": "0s"})
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(r.folder, fmt.Sprintf("node%d.json", i)), config, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// with starts n nodes, and stops them after f.
func (r *rig) with(ctx context.Context, n, cores int, f func(sender) error) error {
	if err := r.configure(); err != nil {
		return err
	}
	r.round++
	r.start = time.Now()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var clients []pb.DecisionServiceClient
	for i := range n {
		c := exec.CommandContext(ctx, filepath.Join(r.folder, "seki"), "-config", filepath.Join(r.folder, fmt.Sprintf("node%d.json", i)))
		c.Stderr = os.Stderr
		c.Env = append(os.Environ(), fmt.Sprintf("GOMAXPROCS=%d", cores))
		if err := c.Start(); err != nil {
			return err
		}
		defer func() {
			_ = c.Process.Signal(syscall.SIGTERM) // it may be gone already
			_ = c.Wait()
		}()
		if err := listening(ctx, addr(i)); err != nil {
			return err
		}
		for range 4 { // connections
			conn, err := grpc.NewClient(addr(i), grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				return err
			}
			defer conn.Close()
			clients = append(clients, pb.NewDecisionServiceClient(conn))
		}
	}
	return f(func(ctx context.Context, i int) (load.Answer, error) {
		key := r.key(i)
		sent := time.Since(r.start).Microseconds()
		d, err := clients[i%n*4+i/n%4].Decide(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+r.token),
			&pb.DecideRequest{Descriptors: map[string]string{"user": key}})
		if err != nil {
			return load.Answer{}, err
		}
		if d.Degraded {
			return load.Answer{}, errors.New("degraded: the backend was not asked")
		}
		return load.Answer{Key: key, Admitted: d.Allowed, At: sent, Cost: 1}, nil
	})
}

func listening(ctx context.Context, addr string) error {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", addr)
		if err == nil {
			return c.Close()
		}
	}
	return errors.New(addr + ": nobody listens")
}
