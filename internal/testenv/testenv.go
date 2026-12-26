// Package testenv starts real Redis and PostgreSQL servers for tests, and
// breaks them on request. Without Docker a test fails. It never skips.
package testenv

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	dockernet "github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	redisImage    = "redis:8.12.2"
	postgresImage = "postgres:18.7"
	envoyImage    = "envoyproxy/envoy:v1.40.0"
	proxyImage    = "ghcr.io/shopify/toxiproxy:2.13.0"
)

//go:embed Dockerfile
var dockerfile []byte

// Backend is one server that a test can break. All traffic to Addr passes a
// proxy, where it can be slowed or cut.
type Backend struct {
	Addr string // host:port

	server testcontainers.Container
	proxy  string // address of the proxy's own API
}

// Redis starts one Redis, with the settings that Seki asks for.
func Redis(t testing.TB) *Backend {
	t.Helper()
	return start(t, redisImage, 6379, nil,
		wait.ForLog("Ready to accept connections"),
		"redis-server", "--maxmemory-policy", "noeviction", "--save", "")
}

// Postgres starts one PostgreSQL. DSN gives its address.
func Postgres(t testing.TB) *Backend {
	t.Helper()
	return start(t, postgresImage, 5432, map[string]string{"POSTGRES_HOST_AUTH_METHOD": "trust"},
		// It starts twice: once to set itself up.
		wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
		"postgres")
}

// Envoy starts a real Envoy on the network of this machine, and returns the
// address of its listener. config gets the port for it.
func Envoy(t testing.TB, config func(port string) string) string {
	t.Helper()
	ports, addrs, _ := samePorts(t, 1)
	c, err := testcontainers.Run(t.Context(), envoyImage, testcontainers.WithCmd("envoy", "--config-yaml", config(ports[0])),
		testcontainers.WithHostConfigModifier(func(h *container.HostConfig) { h.NetworkMode = "host" }),
		testcontainers.WithWaitStrategy(wait.ForLog("starting main dispatch loop")))
	testcontainers.CleanupContainer(t, c)
	must(t, "start Envoy", err)
	return addrs[0]
}

// DSN is the connection string of a PostgreSQL backend.
func (b *Backend) DSN() string { return "postgres://postgres@" + b.Addr + "/postgres?sslmode=disable" }

func start(t testing.TB, base string, port int, env map[string]string, ready wait.Strategy, command ...string) *Backend {
	t.Helper()
	ctx := t.Context()
	nw, err := network.New(ctx)
	testcontainers.CleanupNetwork(t, nw)
	must(t, "Docker is needed for this test", err)

	server, err := testcontainers.Run(ctx, image(t, base),
		testcontainers.WithEnv(env), testcontainers.WithCmd(command...),
		network.WithNetwork([]string{"backend"}, nw), testcontainers.WithWaitStrategy(ready))
	testcontainers.CleanupContainer(t, server)
	must(t, "start "+base, err)

	proxy, err := testcontainers.Run(ctx, proxyImage, testcontainers.WithExposedPorts("8474/tcp", "1000/tcp"),
		network.WithNetwork([]string{"proxy"}, nw),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/version").WithPort("8474/tcp")))
	testcontainers.CleanupContainer(t, proxy)
	must(t, "start the proxy", err)

	b := &Backend{server: server}
	b.proxy, err = proxy.PortEndpoint(ctx, "8474/tcp", "http")
	must(t, "find the proxy", err)
	b.Addr, err = proxy.PortEndpoint(ctx, "1000/tcp", "")
	must(t, "find the proxy", err)
	b.ask(t, http.MethodPost, "/proxies", map[string]any{
		"name": "backend", "listen": "0.0.0.0:1000", "upstream": "backend:" + strconv.Itoa(port), "enabled": true})
	return b
}

// Slow delays every answer by d. Zero ends that.
func (b *Backend) Slow(t testing.TB, d time.Duration) {
	t.Helper()
	b.ask(t, http.MethodPost, "/reset", nil)
	if d > 0 {
		b.ask(t, http.MethodPost, "/proxies/backend/toxics", map[string]any{
			"type": "latency", "stream": "downstream", "attributes": map[string]any{"latency": d.Milliseconds()}})
	}
}

// Cut ends all connections and refuses new ones, until Join.
func (b *Backend) Cut(t testing.TB) {
	t.Helper()
	b.ask(t, http.MethodPost, "/proxies/backend", map[string]any{"enabled": false})
}

// Join lets connections through again.
func (b *Backend) Join(t testing.TB) {
	t.Helper()
	b.ask(t, http.MethodPost, "/proxies/backend", map[string]any{"enabled": true})
}

// Freeze stops the server without closing anything: connections stay open and
// nobody answers. Thaw lets it go on where it was.
func (b *Backend) Freeze(t testing.TB) {
	t.Helper()
	c := docker(t)
	defer c.Close()
	_, err := c.ContainerPause(t.Context(), b.server.GetContainerID(), client.ContainerPauseOptions{})
	must(t, "freeze", err)
}

// Thaw ends Freeze.
func (b *Backend) Thaw(t testing.TB) {
	t.Helper()
	c := docker(t)
	defer c.Close()
	_, err := c.ContainerUnpause(t.Context(), b.server.GetContainerID(), client.ContainerUnpauseOptions{})
	must(t, "thaw", err)
}

// Kill ends the server at once. What it did not write down is lost.
func (b *Backend) Kill(t testing.TB) {
	t.Helper()
	c := docker(t)
	defer c.Close()
	_, err := c.ContainerKill(t.Context(), b.server.GetContainerID(), client.ContainerKillOptions{Signal: "KILL"})
	must(t, "kill", err)
}

// Start starts a server that was killed.
func (b *Backend) Start(t testing.TB) {
	t.Helper()
	c := docker(t)
	defer c.Close()
	_, err := c.ContainerStart(t.Context(), b.server.GetContainerID(), client.ContainerStartOptions{})
	must(t, "start again", err)
}

// Config changes a setting of a running Redis.
func (b *Backend) Config(t testing.TB, name, value string) {
	t.Helper()
	code, _, err := b.server.Exec(t.Context(), []string{"redis-cli", "config", "set", name, value})
	must(t, "change a setting", err)
	if code != 0 {
		t.Fatalf("change a setting: redis-cli ended with %d", code)
	}
}

// ShiftClock sets the clock of the server to d from the real time. It may go
// back.
func (b *Backend) ShiftClock(t testing.TB, d time.Duration) {
	t.Helper()
	// The server reads the file all the time, so it must never see half of it.
	must(t, "shift the clock", b.server.CopyToContainer(t.Context(), fmt.Appendf(nil, "%+f\n", d.Seconds()), "/clock.new", 0o644))
	code, _, err := b.server.Exec(t.Context(), []string{"mv", "/clock.new", "/clock"})
	must(t, "shift the clock", err)
	if code != 0 {
		t.Fatalf("shift the clock: mv ended with %d", code)
	}
}

// RedisCluster starts three primaries, each with one replica, and returns
// their addresses.
func RedisCluster(t testing.TB) []string {
	t.Helper()
	// The bus between the nodes has no TLS here. Its ports are not published, and
	// the container lives as long as the test. Never do this in a deployment.
	ports, addrs, bindings := samePorts(t, 6)
	script := `
i=0
for p in ` + strings.Join(ports, " ") + `; do
  mkdir -p /tmp/$p && cd /tmp/$p
  redis-server --port $p --cluster-enabled yes --cluster-port $((7000 + i)) --cluster-announce-ip 127.0.0.1 \
    --cluster-bus-port-protected-mode no --cluster-node-timeout 2000 --maxmemory-policy noeviction --save "" --protected-mode no &
  i=$((i + 1))
done
for p in ` + strings.Join(ports, " ") + `; do until redis-cli -p $p ping; do sleep 0.1; done; done
redis-cli --cluster create ` + strings.Join(addrs, " ") + ` --cluster-replicas 1 --cluster-yes
for p in ` + strings.Join(ports, " ") + `; do until redis-cli -p $p cluster info | grep -q cluster_state:ok; do sleep 0.1; done; done
echo all nodes agree
wait`
	c, err := testcontainers.Run(t.Context(), redisImage, testcontainers.WithExposedPorts(ports...),
		testcontainers.WithHostConfigModifier(func(c *container.HostConfig) { c.PortBindings = bindings }),
		testcontainers.WithCmd("bash", "-c", script), testcontainers.WithWaitStrategy(wait.ForLog("all nodes agree")))
	testcontainers.CleanupContainer(t, c)
	must(t, "start the cluster", err)
	return addrs
}

// samePorts finds free ports for servers that tell clients their address. Such
// a server needs the same port inside and outside of its container.
func samePorts(t testing.TB, n int) (ports, addrs []string, bindings dockernet.PortMap) {
	t.Helper()
	bindings = dockernet.PortMap{}
	for tries := 0; len(ports) < n; tries++ {
		// Below the ports that the system gives to connections. Of those, one that
		// is free now may be taken before the container starts.
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(20000+rand.IntN(12000)))
		if err != nil && tries < 1000 {
			continue
		}
		must(t, "find a free port", err)
		defer l.Close() // held until all are found, so that they differ
		port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
		addrs, ports = append(addrs, l.Addr().String()), append(ports, port)
		bindings[dockernet.MustParsePort(port+"/tcp")] = []dockernet.PortBinding{{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: port}}
	}
	return ports, addrs, bindings
}

// image returns the name of the image for a base, and builds it if this
// machine does not have it yet.
//
// Tests of several packages run at the same time. Building an image again
// takes its name away for a moment, and then nobody can start it. So it is
// built once, under a lock, and its name changes with its content.
func image(t testing.TB, base string) string {
	t.Helper()
	lock, err := os.OpenFile(filepath.Join(os.TempDir(), "seki-test-image.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	must(t, "lock the images", err)
	defer lock.Close() // unlocks
	must(t, "lock the images", syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))

	name, tag, _ := strings.Cut(base, ":")
	name, tag = "seki-test-"+name, fmt.Sprintf("%s-%.6x", tag, sha256.Sum256(dockerfile))
	c := docker(t)
	defer c.Close()
	if _, err := c.ImageInspect(t.Context(), name+":"+tag); err == nil {
		return name + ":" + tag
	} else if !errdefs.IsNotFound(err) {
		must(t, "look for the image", err)
	}

	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	must(t, "pack the Dockerfile", w.WriteHeader(&tar.Header{Name: "Dockerfile", Mode: 0o644, Size: int64(len(dockerfile))}))
	_, err = w.Write(dockerfile)
	must(t, "pack the Dockerfile", err)
	must(t, "pack the Dockerfile", w.Close())
	provider, err := testcontainers.NewDockerProvider()
	must(t, "reach Docker", err)
	defer provider.Close()
	built, err := provider.BuildImage(t.Context(), &testcontainers.ContainerRequest{FromDockerfile: testcontainers.FromDockerfile{
		ContextArchive: bytes.NewReader(archive.Bytes()), Repo: name, Tag: tag,
		BuildArgs: map[string]*string{"BASE": &base}, KeepImage: true, BuildLogWriter: buildLog()}})
	must(t, "build "+name, err)
	return built
}

func buildLog() io.Writer {
	if os.Getenv("SEKI_BUILD_LOG") != "" {
		return os.Stderr
	}
	return io.Discard
}

func docker(t testing.TB) *testcontainers.DockerClient {
	t.Helper()
	c, err := testcontainers.NewDockerClientWithOpts(t.Context())
	must(t, "reach Docker", err)
	return c
}

// ask talks to the proxy's own API.
func (b *Backend) ask(t testing.TB, method, path string, body any) {
	t.Helper()
	text, err := json.Marshal(body)
	must(t, "proxy", err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, b.proxy+path, bytes.NewReader(text))
	must(t, "proxy", err)
	resp, err := http.DefaultClient.Do(req)
	must(t, "proxy", err)
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		answer, _ := io.ReadAll(resp.Body)
		t.Fatalf("proxy: %s %s: %s %s", method, path, resp.Status, answer)
	}
}

func must(t testing.TB, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}
