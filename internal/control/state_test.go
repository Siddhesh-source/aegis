package control

import (
	"errors"
	"testing"
)

func change(action string, version int64) Change {
	return Change{Action: action, Version: version, Actor: "ann", Reason: "test", Document: "{}", State: State{Namespace: "shop"}}
}

func TestLifeOfAVersion(t *testing.T) {
	now := State{Namespace: "shop"}
	canary := change(Canary, 3)
	canary.By, canary.Share = "user", 500
	silent := change(Save, 0)
	silent.Reason = ""
	for i, step := range []struct {
		do   Change
		want State // without namespace and revision
		err  error
	}{
		{change(Activate, 1), State{}, ErrNotFound},
		{change(Save, 0), State{Latest: 1}, nil},
		{silent, State{}, ErrInvalid},
		{change(Shadow, 1), State{}, ErrInvalid}, // nothing beside it
		{change(Activate, 1), State{Latest: 1, Active: 1}, nil},
		{change(Save, 0), State{Latest: 2, Active: 1}, nil},
		{change(Shadow, 2), State{Latest: 2, Active: 1, Trial: 2, Shadow: true}, nil},
		{change(Withdraw, 2), State{Latest: 2, Active: 1}, nil},
		{change(Save, 0), State{Latest: 3, Active: 1}, nil},
		{canary, State{Latest: 3, Active: 1, Trial: 3, By: "user", Share: 500}, nil},
		{change(Activate, 3), State{Latest: 3, Active: 3}, nil},
		{change(Activate, 1), State{}, ErrInvalid}, // that is a rollback
		{change(Rollback, 1), State{Latest: 4, Active: 4}, nil},
		{change(Activate, 9), State{}, ErrNotFound},
		{change("erase", 1), State{}, ErrInvalid},
	} {
		got, err := now.next(&step.do)
		if !errors.Is(err, step.err) {
			t.Fatalf("step %d: %v, want %v", i, err, step.err)
		}
		if err != nil {
			continue
		}
		step.want.Namespace, step.want.Revision = "shop", now.Revision+1
		if got != step.want {
			t.Fatalf("step %d: got %+v, want %+v", i, got, step.want)
		}
		now = got
	}
}
