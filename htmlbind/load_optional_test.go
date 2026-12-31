package htmlbind

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

var errSignIn = errors.New("sign in required")

func signInRule(_ context.Context, _ string, err error) bool { return errors.Is(err, errSignIn) }

func withRule(ctx context.Context, rule AbsentLoadRule) context.Context {
	return context.WithValue(ctx, absentLoadKey{}, rule)
}

func TestAnOptionalLoadIsAbsentOnlyByTheRule(t *testing.T) {
	failing := func(err error) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return "", err }
	}
	base := withLoadMemo(context.Background())

	loaded, err := LoadOptional(withRule(base, signInRule), "viewer", "me.Get", "", failing(errSignIn))
	if err != nil || loaded.Value != nil || loaded.Key != "me.Get\x00"+absentKeySuffix {
		t.Fatalf("absent: loaded = %+v, err = %v", loaded, err)
	}

	// Without a rule nothing is absent.
	_, err = LoadOptional(withLoadMemo(context.Background()), "viewer", "me.Get", "", failing(errSignIn))
	var loadErr *LoadError
	if !errors.As(err, &loadErr) || !errors.Is(err, errSignIn) {
		t.Fatalf("no rule: err = %v", err)
	}

	// A failure the rule refuses ends the render as a plain load's does.
	broken := errors.New("database down")
	_, err = LoadOptional(withRule(withLoadMemo(context.Background()), signInRule), "viewer", "me.Get", "", failing(broken))
	if !errors.As(err, &loadErr) || !errors.Is(err, broken) {
		t.Fatalf("refused by the rule: err = %v", err)
	}

	present, err := LoadOptional(withRule(withLoadMemo(context.Background()), signInRule), "viewer", "me.Get", "",
		func(context.Context) (string, error) { return "ada", nil })
	if err != nil || present.Value == nil || *present.Value != "ada" || present.Key != "me.Get\x00" {
		t.Fatalf("present: loaded = %+v, err = %v", present, err)
	}
}

func TestTheRuleSeesTheUnwrappedFailureAndTheCallee(t *testing.T) {
	var seen error
	var callee string
	rule := func(_ context.Context, c string, err error) bool { seen, callee = err, c; return true }
	refused := errors.New("refused")
	ctx := withRule(context.WithValue(withLoadMemo(context.Background()), loadHookKey{}, LoadHook(func(context.Context, string) error { return refused })), rule)
	if _, err := LoadOptional(ctx, "viewer", "me.Get", "", func(context.Context) (int, error) { return 1, nil }); err != nil {
		t.Fatal(err)
	}
	if seen != refused || callee != "me.Get" {
		t.Fatalf("rule saw %v for %q", seen, callee)
	}
}

func TestAPlainAndAnOptionalLoadShareOneCall(t *testing.T) {
	var calls atomic.Int32
	call := func(context.Context) (string, error) { calls.Add(1); return "", errSignIn }
	ctx := withRule(withLoadMemo(context.Background()), signInRule)
	if _, err := Load(ctx, "viewer", "me.Get", "", call); !errors.Is(err, errSignIn) {
		t.Fatalf("plain: err = %v", err)
	}
	loaded, err := LoadOptional(ctx, "viewer", "me.Get", "", call)
	if err != nil || loaded.Value != nil {
		t.Fatalf("optional: loaded = %+v, err = %v", loaded, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestAnOptionalPointerLoadKeepsItsPointer(t *testing.T) {
	ctx := withRule(withLoadMemo(context.Background()), signInRule)
	value := "ada"
	loaded, err := LoadOptionalPointer(ctx, "prefs", "me.Prefs", "", func(context.Context) (*string, error) { return &value, nil })
	if err != nil || loaded.Value != &value {
		t.Fatalf("present: loaded = %+v, err = %v", loaded, err)
	}
	absent, err := LoadOptionalPointer(ctx, "prefs", "me.Prefs", "x", func(context.Context) (*string, error) { return nil, errSignIn })
	if err != nil || absent.Value != nil || absent.Key == "me.Prefs\x00x" {
		t.Fatalf("absent: loaded = %+v, err = %v", absent, err)
	}
}

func TestACancelledWaitIsNotAbsent(t *testing.T) {
	ctx, cancel := context.WithCancel(withRule(withLoadMemo(context.Background()), func(context.Context, string, error) bool { return true }))
	release := make(chan struct{})
	started := make(chan struct{})
	go func() {
		_, _ = LoadOptional(ctx, "viewer", "me.Get", "", func(context.Context) (int, error) {
			close(started)
			<-release
			return 1, nil
		})
	}()
	<-started
	cancel()
	_, err := LoadOptional(ctx, "viewer", "me.Get", "", func(context.Context) (int, error) { return 1, nil })
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestEveryRenderEntryInstallsTheAbsenceRule(t *testing.T) {
	ctx := withLoads(nil, &renderOptions{absentLoad: signInRule}, nil, Fragment{})
	if ctx == nil || ctx.Value(absentLoadKey{}) == nil {
		t.Fatal("the rule was not installed")
	}
	if withLoads(nil, &renderOptions{}, nil, Fragment{}) != nil {
		t.Fatal("a render with no rule, hook, or loads gained a context")
	}
}
