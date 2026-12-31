package htmlbind

import (
	"context"
	"sync"

	"github.com/shibukawa/tinybind-go/internal/bindcore/bindlite"
)

// Loaded is the value of one template load together with its identity: the
// callee and the argument values it was called with.
//
// The identity travels with the value because a component that receives a load
// from its caller, rather than calling it, still has to key a cached rendering
// on what that value stands for.
type Loaded[T any] struct {
	Value T
	Key   string
}

// LoadError reports a template load whose callee failed. It is returned before
// anything is written when the load belongs to a chain member, so a framework's
// error writer can still choose the response: it unwraps to the callee's own
// error, which is what errors.Is and errors.As see.
type LoadError struct {
	// Name is the binding the template declared, such as user.
	Name string
	// Callee is the function the load called, qualified by its import path.
	Callee string
	Err    error
}

func (e *LoadError) Error() string {
	return "htmlbind: load " + e.Name + " (" + e.Callee + "): " + e.Err.Error()
}

func (e *LoadError) Unwrap() error { return e.Err }

// Load runs one template load. Generated code calls it; an application does not.
//
// Within one render a load is called once per callee and argument values,
// however many components read it and however many times the chain asks for it:
// the render entry points install a memo that every later call with the same
// identity reads. A call outside such a render runs the callee directly.
//
// A failure is memoized as well. It ends the render, so there is no second
// caller to give a fresh attempt to.
//
// A LoadHook installed with WithLoadHook runs before the callee. Its refusal is
// the load's outcome: the callee is not called, and the refusal is memoized and
// wrapped exactly as the callee's own error would be.
func Load[T any](ctx context.Context, name, callee, key string, call func(context.Context) (T, error)) (Loaded[T], error) {
	value, identity, err := runLoad(ctx, name, callee, key, call)
	if err != nil {
		return Loaded[T]{}, err
	}
	return Loaded[T]{Value: value, Key: identity}, nil
}

// LoadOptional runs one template load declared as possibly absent, written
// `load name? = ...`. Generated code calls it; an application does not.
//
// It is [Load], except for a failure the render's absence rule accepts (see
// [WithAbsentLoad]): that makes the value absent, a nil Value, rather than
// ending the render. Any other failure is returned exactly as Load returns it.
//
// The memo holds the callee's outcome, not the decision, so a plain load and an
// optional load of the same identity in one render share one call: the plain
// one fails on what the optional one reads as absent.
//
// An absent value's Key differs from every present one's, so a cached component
// handed the load never serves a rendering made with the value to a render
// without it, whatever else the cache key holds.
func LoadOptional[T any](ctx context.Context, name, callee, key string, call func(context.Context) (T, error)) (Loaded[*T], error) {
	value, identity, err := runLoad(ctx, name, callee, key, call)
	if err != nil {
		if absentLoad(ctx, callee, err) {
			return Loaded[*T]{Key: identity + absentKeySuffix}, nil
		}
		return Loaded[*T]{}, err
	}
	return Loaded[*T]{Value: &value, Key: identity}, nil
}

// LoadOptionalPointer is [LoadOptional] for a callee whose result is already a
// pointer, which a template reads as optional anyway: an absent value is nil, as
// a nil result is, and only the Key tells the two apart. Generated code calls it.
func LoadOptionalPointer[T any](ctx context.Context, name, callee, key string, call func(context.Context) (*T, error)) (Loaded[*T], error) {
	value, identity, err := runLoad(ctx, name, callee, key, call)
	if err != nil {
		if absentLoad(ctx, callee, err) {
			return Loaded[*T]{Key: identity + absentKeySuffix}, nil
		}
		return Loaded[*T]{}, err
	}
	return Loaded[*T]{Value: value, Key: identity}, nil
}

// absentKeySuffix marks the identity of an absent load. A key is callee, NUL,
// then argument encodings, none of which contains this byte sequence at its end
// by accident: every argument encoding is length-prefixed.
const absentKeySuffix = "\x00absent"

// absentLoad reports whether a load's failure makes an optional load's value
// absent under the render's rule. Only a callee's or the hook's refusal is
// asked about; a render cancelled while waiting for another reader's call is
// not a failure of the load.
func absentLoad(ctx context.Context, callee string, err error) bool {
	rule, _ := ctx.Value(absentLoadKey{}).(AbsentLoadRule)
	if rule == nil {
		return false
	}
	loadErr, ok := err.(*LoadError)
	if !ok {
		return false
	}
	return rule(ctx, callee, loadErr.Err)
}

// runLoad is the call both load forms make: the hook, the memo, and the
// wrapping of a failure in *LoadError. It answers the value with its identity.
func runLoad[T any](ctx context.Context, name, callee, key string, call func(context.Context) (T, error)) (T, string, error) {
	var zero T
	identity := callee + "\x00" + key
	hook, _ := ctx.Value(loadHookKey{}).(LoadHook)
	if hook != nil {
		inner := call
		call = func(ctx context.Context) (T, error) {
			if err := hook(ctx, callee); err != nil {
				return zero, err
			}
			return inner(ctx)
		}
	}
	memo, _ := ctx.Value(loadMemoKey{}).(*loadMemo)
	if memo == nil {
		value, err := call(ctx)
		if err != nil {
			return zero, identity, &LoadError{Name: name, Callee: callee, Err: err}
		}
		return value, identity, nil
	}
	memo.mu.Lock()
	entry, started := memo.calls[identity]
	if !started {
		entry = &loadCall{done: make(chan struct{})}
		memo.calls[identity] = entry
	}
	memo.mu.Unlock()
	if !started {
		func() {
			// Closed whatever happens, so a callee that panics leaves no reader
			// of the same identity waiting for a value that never arrives.
			defer close(entry.done)
			value, err := call(ctx)
			if err != nil {
				entry.err = &LoadError{Name: name, Callee: callee, Err: err}
				return
			}
			entry.value = value
		}()
	} else {
		select {
		case <-entry.done:
		case <-ctx.Done():
			return zero, "", ctx.Err()
		}
	}
	if entry.err != nil {
		return zero, identity, entry.err
	}
	value, _ := entry.value.(T)
	return value, identity, nil
}

type loadMemoKey struct{}

type loadHookKey struct{}

type absentLoadKey struct{}

// AbsentLoadRule decides, for a load declared as possibly absent, whether a
// failure makes its value absent instead of ending the render. callee is the
// string a [LoadHook] receives, and err is the failure itself: the hook's
// refusal or the callee's own error alike, not the *LoadError wrapping it.
//
// It is asked only about an optional load. A plain load's failure ends the
// render whatever the rule would say. It may run from several goroutines at
// once, since a chain's loads run concurrently.
type AbsentLoadRule func(ctx context.Context, callee string, err error) bool

// WithAbsentLoad installs the absence rule for every optional template load of
// the render, including loads made by nested components. Without one, nothing
// is absent: an optional load fails exactly as a plain one does. A nil rule
// installs nothing.
//
// A framework whose resources refuse a signed-out caller would answer true for
// a refusal that signing in would lift, so a page can show what anyone may read
// and branch on the rest.
func WithAbsentLoad(rule AbsentLoadRule) Option {
	return func(o *renderOptions) { o.absentLoad = rule }
}

// LoadHook is consulted by every template load of a render before its callee
// runs. callee is the string Load receives, the function qualified by its
// import path, such as "example.com/app/resources/users.Get".
//
// Returning an error refuses the load: the callee is not called and the render
// fails with a *LoadError that unwraps to the returned error, so the route's
// error writer maps it as it maps the callee's own failures. The refusal is
// memoized with the load's identity, so a refused identity is asked about once
// per render.
//
// The hook covers template loads only; external calls do not pass through it.
// It may run from several goroutines at once, since a chain's loads run
// concurrently.
type LoadHook func(ctx context.Context, callee string) error

// WithLoadHook installs hook for every template load of the render, including
// loads made by nested components. A nil hook installs nothing.
func WithLoadHook(hook LoadHook) Option {
	return func(o *renderOptions) { o.loadHook = hook }
}

// withLoads returns ctx prepared for the render's template loads: carrying the
// options' hook and absence rule, if any, and a memo when the chain declares loads.
//
// A nil ctx stays nil when there is nothing to install, so a render supplied no
// context can still be told apart from one supplied context.Background.
func withLoads(ctx context.Context, opts *renderOptions, wrappers []Wrapper, leaf Fragment) context.Context {
	loads := chainLoads(wrappers, leaf)
	if opts.loadHook == nil && opts.absentLoad == nil && !loads {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.loadHook != nil {
		ctx = context.WithValue(ctx, loadHookKey{}, opts.loadHook)
	}
	if opts.absentLoad != nil {
		ctx = context.WithValue(ctx, absentLoadKey{}, opts.absentLoad)
	}
	if loads {
		ctx = withLoadMemo(ctx)
	}
	return ctx
}

// loadMemo is the per-render table of loads already started.
type loadMemo struct {
	mu    sync.Mutex
	calls map[string]*loadCall
}

type loadCall struct {
	done  chan struct{}
	value any
	err   error
}

// withLoadMemo returns ctx carrying a fresh memo, unless it already carries one:
// a render nested inside another shares its caller's.
func withLoadMemo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(loadMemoKey{}).(*loadMemo); ok {
		return ctx
	}
	return context.WithValue(ctx, loadMemoKey{}, &loadMemo{calls: map[string]*loadCall{}})
}

// chainLoads reports whether any member of a chain declares loads. Only such a
// chain pays for the memo, so a project declaring none renders exactly as it
// did before.
func chainLoads(wrappers []Wrapper, leaf Fragment) bool {
	if leaf.preload != nil {
		return true
	}
	for _, wrapper := range wrappers {
		if wrapper.preload != nil {
			return true
		}
	}
	return false
}

// preloadChain runs every chain member's loads together, before anything is
// written. A layout's loads would otherwise run when the layout renders, which
// is after the document shell above it has written its first bytes, and a
// failure there could no longer choose the response.
//
// Each member's loads land in the render's memo, so the render that follows
// reads them instead of calling again.
func preloadChain(ctx context.Context, wrappers []Wrapper, leaf Fragment) error {
	var tasks []func() error
	if leaf.preload != nil {
		tasks = append(tasks, func() error { return leaf.preload(ctx) })
	}
	for _, wrapper := range wrappers {
		if wrapper.preload != nil {
			tasks = append(tasks, func() error { return wrapper.preload(ctx) })
		}
	}
	switch len(tasks) {
	case 0:
		return nil
	case 1:
		return tasks[0]()
	}
	return Concurrent(ctx, tasks...)
}

// FieldError is one input field a load refused, the same value an HTTP binder
// reports for a field it refuses.
type FieldError = bindlite.FieldError

// InputField builds the failure of one load input field, named as a load
// argument names it. Generated code calls it.
func InputField(field, message string) FieldError {
	return bindlite.Field(field, "input", message)
}

// InvalidLoadInput is the outcome of a load whose input broke its check or
// enum tags, or nil when fields is empty. Generated code calls it before Load,
// so a refused input never reaches the callee or the load hook.
//
// The error is a *LoadError unwrapping to the 400 validation error BindObject
// returns for the same input, so the route's error writer answers a page and an
// MCP client alike.
func InvalidLoadInput(name, callee string, fields []FieldError) error {
	if len(fields) == 0 {
		return nil
	}
	return &LoadError{Name: name, Callee: callee, Err: bindlite.Validation(fields...)}
}

// CheckEmail, CheckUUID, CheckDate, CheckTime and CheckDateTime are the format
// rules of a check tag, for the code a load's input check generates.
func CheckEmail(s string) bool { return bindlite.CheckEmail(s) }

// CheckUUID reports whether s is a UUID. See [CheckEmail].
func CheckUUID(s string) bool { return bindlite.CheckUUID(s) }

// CheckDate reports whether s is an ISO date. See [CheckEmail].
func CheckDate(s string) bool { return bindlite.CheckDate(s) }

// CheckTime reports whether s is an ISO time. See [CheckEmail].
func CheckTime(s string) bool { return bindlite.CheckTime(s) }

// CheckDateTime reports whether s is an RFC 3339 datetime. See [CheckEmail].
func CheckDateTime(s string) bool { return bindlite.CheckDateTime(s) }
