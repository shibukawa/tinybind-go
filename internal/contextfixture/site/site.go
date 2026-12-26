// Package site is what the context fixture's directory contexts return and
// its pages load from. It sits outside the route tree, because a value read
// below the route root cannot have a type the root package declares.
package site

import (
	"context"
	"sync"
)

// Session is the root context's value.
type Session struct {
	User  string
	Admin bool
}

type userKey struct{}

// WithUser stands in for a framework's authentication middleware.
func WithUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

// UserFrom reads what WithUser stored.
func UserFrom(ctx context.Context) string {
	user, _ := ctx.Value(userKey{}).(string)
	return user
}

// Trace records the order contexts and loads ran in, per test.
type Trace struct {
	mu    sync.Mutex
	Steps []string
}

type traceKey struct{}

// WithTrace installs a trace that Record appends to.
func WithTrace(ctx context.Context, trace *Trace) context.Context {
	return context.WithValue(ctx, traceKey{}, trace)
}

// Record appends one step to the trace ctx carries, if any.
func Record(ctx context.Context, step string) {
	if trace, ok := ctx.Value(traceKey{}).(*Trace); ok {
		trace.mu.Lock()
		trace.Steps = append(trace.Steps, step)
		trace.mu.Unlock()
	}
}

// GreetingInput is the input of Greeting.
type GreetingInput struct {
	Org  string `input:"org"`
	User string `input:"user"`
}

// Greeting is a load whose arguments come from two directory contexts.
func Greeting(ctx context.Context, in GreetingInput) (string, error) {
	Record(ctx, "load greeting")
	return "welcome to " + in.Org + ", " + in.User, nil
}
