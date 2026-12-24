package htmlbind

import (
	"context"
	"errors"
	"io"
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

func TestALoadHookRefusalSkipsTheCalleeAndIsMemoized(t *testing.T) {
	refused := errors.New("forbidden")
	var asked, called atomic.Int32
	var hook LoadHook = func(_ context.Context, callee string) error {
		asked.Add(1)
		if callee != "example.com/app/resources/users.Get" {
			t.Errorf("callee = %q", callee)
		}
		return refused
	}
	call := func(context.Context) (string, error) { called.Add(1); return "ada", nil }
	opts := &renderOptions{loadHook: hook}
	for name, ctx := range map[string]context.Context{
		"memo":   withLoadMemo(context.WithValue(context.Background(), loadHookKey{}, hook)),
		"direct": withLoads(context.Background(), opts, nil, Fragment{}),
	} {
		t.Run(name, func(t *testing.T) {
			asked.Store(0)
			for range 2 {
				_, err := Load(ctx, "user", "example.com/app/resources/users.Get", "id=1", call)
				var loadErr *LoadError
				if !errors.As(err, &loadErr) || loadErr.Name != "user" || !errors.Is(err, refused) {
					t.Fatalf("err = %v", err)
				}
			}
			want := int32(1)
			if name == "direct" {
				want = 2
			}
			if got := asked.Load(); got != want {
				t.Errorf("asked = %d, want %d", got, want)
			}
		})
	}
	if called.Load() != 0 {
		t.Error("a refused load called its callee")
	}
}

func TestALoadHookThatAllowsRunsTheCallee(t *testing.T) {
	var hook LoadHook = func(context.Context, string) error { return nil }
	ctx := withLoads(context.Background(), &renderOptions{loadHook: hook}, nil, Fragment{})
	loaded, err := Load(ctx, "user", "users.Get", "", func(context.Context) (string, error) { return "ada", nil })
	if err != nil || loaded.Value != "ada" {
		t.Fatalf("loaded = %+v, err = %v", loaded, err)
	}
}

func TestEveryRenderEntryInstallsTheLoadHook(t *testing.T) {
	refused := errors.New("forbidden")
	var called atomic.Int32
	plan := &Plan[struct{}]{
		Ops: staticPlan("<p>ok</p>").Ops,
		Preload: func(ctx context.Context, _ struct{}) error {
			_, err := Load(ctx, "user", "users.Get", "", func(context.Context) (int, error) { called.Add(1); return 1, nil })
			return err
		},
	}
	hook := WithLoadHook(func(context.Context, string) error { return refused })
	entries := map[string]func() error{
		"RenderChain": func() error { return RenderChain(io.Discard, nil, plan.Bind(struct{}{}), hook) },
		"CollectChain": func() error {
			_, err := CollectChain(io.Discard, nil, nil, plan.Bind(struct{}{}), hook)
			return err
		},
		"RenderChainAsync": func() error {
			for _, err := range RenderChainAsync(context.Background(), io.Discard, nil, plan.Bind(struct{}{}), hook) {
				if err != nil {
					return err
				}
			}
			return nil
		},
	}
	for name, run := range entries {
		t.Run(name, func(t *testing.T) {
			var loadErr *LoadError
			if err := run(); !errors.As(err, &loadErr) || !errors.Is(err, refused) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if called.Load() != 0 {
		t.Error("a refused load called its callee")
	}
	if err := RenderChain(io.Discard, nil, plan.Bind(struct{}{})); err != nil || called.Load() != 1 {
		t.Fatalf("without a hook: err = %v, calls = %d", err, called.Load())
	}
}
