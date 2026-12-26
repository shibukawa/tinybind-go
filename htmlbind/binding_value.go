package htmlbind

import "context"

// bindingValueKey is the context key of one typed binding value. It is a struct
// of its own type, so no other package's context value can collide with it.
type bindingValueKey struct{ key string }

// WithBindingValue returns ctx carrying value under key, for a template's typed
// implicit binding to read. Generated code calls it; an application does not.
//
// A route tree's generated handler puts each directory context's value here
// before it renders, and every template that context covers reads it back with
// [BindingValue]. A later call with the same key shadows an earlier one for
// whoever holds the returned context.
func WithBindingValue(ctx context.Context, key string, value any) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, bindingValueKey{key: key}, value)
}

// BindingValue returns the value [WithBindingValue] stored under key, or the
// zero value of T when ctx carries none of that type. Generated code calls it;
// an application does not.
//
// A zero value rather than an error, because a template reads the binding as an
// ordinary value: a render the framework started without the value is the
// framework's mistake, and the generated handler never makes it.
func BindingValue[T any](ctx context.Context, key string) T {
	if ctx != nil {
		if value, ok := ctx.Value(bindingValueKey{key: key}).(T); ok {
			return value
		}
	}
	var zero T
	return zero
}
