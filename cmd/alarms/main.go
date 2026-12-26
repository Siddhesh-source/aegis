// Command alarms triggers every alarm of Seki on purpose, in the containers of
// deploy/compose, and waits until each has gone through Prometheus and
// Alertmanager and arrives at a receiver. It takes about 20 minutes, because
// some alarms compare with what was ten minutes ago.
//
//	docker build -f deploy/docker/Dockerfile -t seki . && go run ./cmd/alarms
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/Siddhesh-source/seki/internal/evidence"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "alarms:", err)
		os.Exit(1)
	}
}

// bell notes when an alarm arrives.
type bell struct {
	mu    sync.Mutex
	rang  map[string]time.Time
	where map[string]string
}

func (b *bell) ServeHTTP(_ http.ResponseWriter, r *http.Request) {
	var got struct {
		Alerts []struct {
			Status string
			Labels map[string]string
		}
	}
	if json.NewDecoder(r.Body).Decode(&got) != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range got.Alerts {
		name := a.Labels["alertname"]
		if _, known := b.rang[name]; !known && a.Status == "firing" {
			b.rang[name], b.where[name] = time.Now(), strings.Trim(r.URL.Path, "/")
			fmt.Printf("%s %s arrived at %s\n", time.Now().Format(time.TimeOnly), name, b.where[name])
		}
	}
}

func (b *bell) at(alarm string) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rang[alarm]
}

// arrived is one alarm in the raw output.
type arrived struct {
	Alarm   string  `json:"alarm"`
	Cause   string  `json:"cause"`
	Where   string  `json:"arrived_at"`
	Seconds float64 `json:"seconds_after_the_cause"`
}

// cause is something that goes wrong, and the alarms that have to ring.
type cause struct {
	what   string
	alarms []string
	do     func(context.Context) error
	undo   func(context.Context) error
	within time.Duration
}

func compose(ctx context.Context, args ...string) (string, error) {
	c := exec.CommandContext(ctx, "docker", append([]string{"compose", "-f", "deploy/compose/compose.yaml", "-f", "cmd/alarms/compose.yaml",
		"--profile", "monitoring", "--progress", "quiet"}, args...)...)
	c.Stderr = os.Stderr
	out, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("docker compose %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func run(ctx context.Context) error {
	b := &bell{rang: map[string]time.Time{}, where: map[string]string{}}
	go func() {
		s := &http.Server{Addr: ":9094", Handler: b, ReadHeaderTimeout: time.Second}
		fmt.Fprintln(os.Stderr, "receiver:", s.ListenAndServe())
	}()
	defer func() { _, _ = compose(context.WithoutCancel(ctx), "down", "-v") }()
	if err := prepare(ctx); err != nil {
		return err
	}
	loaded := make(chan struct{})
	busy, stop := context.WithCancel(ctx)
	go func() { defer close(loaded); load(busy) }()
	defer func() { stop(); <-loaded }()

	start := time.Now()
	fmt.Println(start.Format(time.TimeOnly), "all is well for two minutes")
	time.Sleep(2 * time.Minute)
	b.mu.Lock()
	early := len(b.rang)
	b.mu.Unlock()
	if early > 0 {
		return fmt.Errorf("%d alarms without a cause", early)
	}
	var all []arrived
	for _, together := range causes(start) {
		var wg sync.WaitGroup
		results, failed := make([][]arrived, len(together)), make([]error, len(together))
		for i, c := range together {
			wg.Go(func() { results[i], failed[i] = c.happen(ctx, b) })
		}
		wg.Wait()
		for i := range together {
			if failed[i] != nil {
				return failed[i]
			}
			all = append(all, results[i]...)
		}
	}
	return evidence.SaveRaw("alarms", all)
}

// explain prints what each part knew, so that one can see where an alarm got
// lost.
func explain(ctx context.Context) {
	for _, url := range []string{"localhost:9090/api/v1/alerts", "localhost:9090/api/v1/query?query=%7Bjob%3D%22seki-probe%22%2C__name__%3D~%22seki_.*%22%7D",
		"localhost:9090/api/v1/targets?state=active", "localhost:9093/api/v2/alerts"} {
		text, err := exec.CommandContext(ctx, "curl", "-s", "-m", "5", url).Output()
		fmt.Printf("%s\n%s %v\n", url, text, err)
	}
	text, err := compose(ctx, "logs", "--no-log-prefix", "--tail", "20", "probe", "alertmanager", "prometheus")
	fmt.Println(text, err)
}

func (c cause) happen(ctx context.Context, b *bell) (all []arrived, err error) {
	for _, a := range c.alarms {
		if !b.at(a).IsZero() {
			return nil, fmt.Errorf("%s rang before %q", a, c.what)
		}
	}
	since := time.Now()
	fmt.Println(since.Format(time.TimeOnly), c.what)
	limited, cancel := context.WithTimeout(ctx, c.within)
	defer cancel()
	trouble := make(chan error, 1)
	go func() { trouble <- c.do(limited) }()
	for _, a := range c.alarms {
		for b.at(a).IsZero() {
			select {
			case <-limited.Done():
				explain(context.WithoutCancel(ctx))
				return nil, fmt.Errorf("%s did not arrive after %q", a, c.what)
			case err := <-trouble:
				if err != nil {
					return nil, fmt.Errorf("%s: %w", c.what, err)
				}
				trouble = nil // done, and the alarm is still to come
			case <-time.After(time.Second):
			}
		}
		b.mu.Lock()
		all = append(all, arrived{a, c.what, b.where[a], b.rang[a].Sub(since).Seconds()})
		b.mu.Unlock()
	}
	cancel()
	return all, c.undo(ctx)
}
