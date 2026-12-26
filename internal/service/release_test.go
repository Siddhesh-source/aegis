package service

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/decision"
	"github.com/Siddhesh-source/seki/internal/policy"
	"github.com/Siddhesh-source/seki/internal/storage"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// Version n has two policies with a limit of 1000+n each. After 100 changes
// under load, every answer has the numbers of the one version that it names.
func TestChangesUnderLoad(t *testing.T) {
	b, err := storage.OpenRedis(t.Context(), storage.RedisOptions{Addrs: []string{testenv.Redis(t).Addr}, Pool: 8, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	release := func(n int) *decision.Release {
		one := `{"id":%q,"match":{"user":"*"},"algorithm":{"type":"fixed_window","limit":%d,"window":"1h"},
			"profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}}`
		set, err := policy.Parse(strings.NewReader(fmt.Sprintf(`{"namespace":"shop","policies":[`+one+`,`+one+`]}`, "a", 1000+n, "b", 1000+n)))
		if err != nil {
			t.Fatal(err)
		}
		c, problems := policy.Compile(set, decision.Offers(b), []byte("0123456789abcdef0123456789abcdef"))
		if len(problems) > 0 {
			t.Fatal(problems)
		}
		return &decision.Release{Version: int64(n), Engine: decision.New(c, b)}
	}
	s, _ := with(t, slog.New(slog.DiscardHandler), map[string]*decision.Release{"shop": release(1)})
	client := &Client{Name: "c", Namespaces: []string{"shop"}}

	var over atomic.Bool
	var answers atomic.Int64
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			last := int64(0)
			for n := 0; !over.Load(); n++ {
				p, _, bad := s.plan(client, Question{Descriptors: map[string]string{"user": fmt.Sprint(i, "-", n)}, Cost: 1})
				if bad != nil {
					t.Error(bad.Text)
					return
				}
				d, err := p.Decide(t.Context())
				if err != nil {
					t.Error(err)
					return
				}
				if len(d.Limits) != 2 || d.Limits[0].Capacity != 1000+d.Version || d.Limits[1].Capacity != 1000+d.Version || d.Version < last {
					t.Errorf("an answer mixes versions: %+v after version %d", d, last)
					return
				}
				last = d.Version
				answers.Add(1)
			}
		})
	}
	for n := 2; n <= 101; n++ {
		s.SetRelease("shop", release(n))
		time.Sleep(5 * time.Millisecond)
	}
	over.Store(true)
	wg.Wait()
	if answers.Load() < 100 {
		t.Errorf("only %d answers during 100 changes", answers.Load())
	}
}
