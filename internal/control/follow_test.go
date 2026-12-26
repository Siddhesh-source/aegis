package control

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// runner is a node that runs whatever does not contain "bad".
type runner struct {
	mu   sync.Mutex
	runs Snapshot
}

func (r *runner) now() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs
}

func (r *runner) follow(s *Store, folder string, every time.Duration) *Follower {
	return &Follower{Store: s, Folder: folder, Name: "one", Every: every, Log: slog.New(slog.DiscardHandler),
		Prepare: func(s *Snapshot) (func(), error) {
			if strings.Contains(s.ActiveDocument+s.TrialDocument, "bad") {
				return nil, errors.New("does not compile")
			}
			return func() {
				r.mu.Lock()
				defer r.mu.Unlock()
				r.runs = *s
			}, nil
		}}
}

func (r *runner) reaches(t *testing.T, revision int64, within time.Duration) {
	t.Helper()
	for end := time.Now().Add(within); r.now().Revision != revision; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("at revision %d after %v, want %d", r.now().Revision, within, revision)
		}
	}
}

func TestFollow(t *testing.T) {
	b, as := database(t)
	admin, folder := as("seki_change"), t.TempDir()
	var at int64
	apply := func(action string, version int64, document string) {
		t.Helper()
		c := change(action, version)
		c.Document = document
		if _, err := admin.Apply(t.Context(), at, c); err != nil {
			t.Fatal(err)
		}
		at++
	}
	apply(Save, 0, "first")
	apply(Activate, 1, "")

	run := func(f *Follower) (stop func()) {
		if err := f.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() { f.Run(ctx) })
		return func() { cancel(); wg.Wait() }
	}
	told, asks := &runner{}, &runner{}
	stop := run(told.follow(as("seki_follow"), folder, time.Hour))
	stopAsking := run(asks.follow(as("seki_follow"), t.TempDir(), 100*time.Millisecond))
	if r := told.now(); r.Revision != 2 || r.ActiveDocument != "first" {
		t.Fatalf("started with %+v", r)
	}
	time.Sleep(500 * time.Millisecond) // both listen
	apply(Save, 0, "second")
	apply(Shadow, 2, "")
	told.reaches(t, 4, 5*time.Second) // only a notification is that quick
	if r := told.now(); r.Trial != 2 || r.TrialDocument != "second" {
		t.Errorf("the trial is %+v", r)
	}
	silent := "INSERT INTO seki_control.change SELECT namespace, revision+1, 'withdraw', 2, actor, reason, now(), latest, active, 0, false, '', 0 FROM seki_control.change WHERE revision = 4"
	if _, err := as("").pool.Exec(t.Context(), silent); err != nil {
		t.Fatal(err)
	}
	at++
	asks.reaches(t, 5, 5*time.Second) // without a notification

	// Neither a version that does not compile nor a damaged one gets in.
	damaged := "INSERT INTO seki_control.change SELECT namespace, 9, 'activate', 4, actor, reason, now(), 4, 4, 0, false, '', 0, 'x', 'y' FROM seki_control.change WHERE revision = 5"
	apply(Save, 0, "bad")
	apply(Activate, 3, "")
	problem := func(want string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			nodes, err := admin.Nodes(t.Context())
			if err == nil && len(nodes) == 1 && strings.Contains(nodes[0].Problem, want) {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("the nodes say %+v %v, want %q", nodes, err, want)
			}
		}
		if r := asks.now(); r.Active != 1 || r.ActiveDocument != "first" {
			t.Errorf("runs %+v", r)
		}
	}
	problem("does not compile")
	if _, err := as("").pool.Exec(t.Context(), damaged); err != nil {
		t.Fatal(err)
	}
	problem("damaged")
	at = 9
	apply(Rollback, 1, "")
	asks.reaches(t, 10, 5*time.Second)
	told.reaches(t, 10, 5*time.Second)
	stopAsking()
	stop()

	// Without the store, a node starts with what is on its disk, if that is whole.
	away := as("seki_follow")
	b.Cut(t)
	again := &runner{}
	hour := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(folder, "shop.snapshot"), hour, hour); err != nil {
		t.Fatal(err)
	}
	f := again.follow(away, folder, time.Hour)
	if err := f.Start(t.Context()); f.Oldest() < time.Hour || time.Since(f.Confirmed("shop")) < time.Hour {
		t.Errorf("a restart makes the policies new: %v %v", f.Oldest(), err)
	} else if err != nil || again.now().Active != 5 || again.now().ActiveDocument != "first" {
		t.Errorf("restarted with %+v %v", again.now(), err)
	}
	file := filepath.Join(folder, "shop.snapshot")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(text), "first", "other", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := new(runner).follow(away, folder, time.Hour).Start(t.Context()); err == nil {
		t.Error("a damaged snapshot was used")
	}
}
