package control

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

// database returns the DSN of an owner, and a store with the rights of a role.
func database(t *testing.T) (b *testenv.Backend, as func(role string) *Store) {
	b = testenv.Postgres(t)
	for range 2 { // again is harmless
		if err := Install(t.Context(), b.DSN()); err != nil {
			t.Fatal(err)
		}
	}
	return b, func(role string) *Store {
		dsn := b.DSN()
		if role != "" {
			dsn += "&role=" + role
		}
		s, err := Open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
}

// What was stored is what comes back.
func TestStore(t *testing.T) {
	_, as := database(t)
	s := as("seki_change")
	var last State
	for i, c := range []Change{change(Save, 0), change(Activate, 1), change(Rollback, 1)} {
		c.Document = `{"n": 1}`
		got, err := s.Apply(t.Context(), int64(i), c)
		if err != nil {
			t.Fatal(err)
		}
		last = got
	}
	if now, err := s.State(t.Context(), "shop"); err != nil || now != last || now.Active != 2 {
		t.Errorf("stored %+v %v, want %+v", now, err, last)
	}
	if text, err := s.Document(t.Context(), "shop", 2); err != nil || text != `{"n": 1}` {
		t.Errorf("the rollback has the content %q %v", text, err)
	}
	log, err := s.History(t.Context(), "shop", 0)
	if err != nil || len(log) != 3 || log[0].Action != Rollback || log[0].Actor != "ann" || log[0].At.IsZero() {
		t.Errorf("the log: %+v %v", log, err)
	}
}

// Of many who change the same revision, one gets through.
func TestConflict(t *testing.T) {
	_, as := database(t)
	s := as("seki_change")
	var through, conflicts atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			switch _, err := s.Apply(t.Context(), 0, change(Save, 0)); {
			case err == nil:
				through.Add(1)
			case errors.Is(err, ErrConflict):
				conflicts.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if through.Load() != 1 || conflicts.Load() != 9 {
		t.Errorf("%d changes and %d conflicts of 10", through.Load(), conflicts.Load())
	}
	if _, err := s.Apply(t.Context(), 0, change(Save, 0)); !errors.Is(err, ErrConflict) {
		t.Errorf("a change of an old revision: %v", err)
	}
}

// The program can add to the log, and nobody can edit it. Nodes only read.
func TestHistoryStays(t *testing.T) {
	_, as := database(t)
	if _, err := as("seki_change").Apply(t.Context(), 0, change(Save, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := as("seki_follow").Apply(t.Context(), 1, change(Activate, 1)); err == nil {
		t.Error("a node can change policies")
	}
	for role, reason := range map[string]string{"seki_follow": "permission denied", "seki_change": "permission denied", "": "never edited"} {
		s := as(role)
		for _, sql := range []string{"UPDATE seki_control.change SET actor = 'bob'", "DELETE FROM seki_control.change", "TRUNCATE seki_control.change"} {
			if _, err := s.pool.Exec(context.Background(), sql); err == nil || !strings.Contains(err.Error(), reason) {
				t.Errorf("%q may do %s: %v", role, sql, err)
			}
		}
	}
}
