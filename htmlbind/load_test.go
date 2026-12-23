package htmlbind

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestLoadCallsOncePerIdentityWithinARender(t *testing.T) {
	ctx := withLoadMemo(context.Background())
	var calls atomic.Int32
	call := func(context.Context) (string, error) { calls.Add(1); return "ada", nil }
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			loaded, err := Load(ctx, "user", "users.Get", "id=1", call)
			if err != nil || loaded.Value != "ada" || loaded.Key != "users.Get\x00id=1" {
				t.Errorf("loaded = %+v, err = %v", loaded, err)
			}
		}()
	}
	wg.Wait()
	if _, err := Load(ctx, "user", "users.Get", "id=2", call); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want one per identity", got)
	}
	if withLoadMemo(ctx) != ctx {
		t.Error("a nested render replaced its caller's memo")
	}
}

func TestLoadWrapsAFailureTheCallerCanStillRead(t *testing.T) {
	cause := errors.New("absent")
	for name, ctx := range map[string]context.Context{"memo": withLoadMemo(context.Background()), "direct": context.Background()} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(ctx, "user", "users.Get", "", func(context.Context) (int, error) { return 0, cause })
			var loadErr *LoadError
			if !errors.As(err, &loadErr) || loadErr.Name != "user" || loadErr.Callee != "users.Get" || !errors.Is(err, cause) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
