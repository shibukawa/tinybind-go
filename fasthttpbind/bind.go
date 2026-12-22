package fasthttpbind

import (
	"github.com/shibukawa/tinybind-go/jsonbind"
	"github.com/shibukawa/tinygodriver/fasthttp"
)

// Bind maps a fasthttp request into a typed request value.
// Dispatch uses a registry of generated binders; field mapping does not use reflect.
//
// Every field the binder fills is copied out of the pooled request, so the
// returned value stays valid after the handler returns.
func Bind[T any](ctx *fasthttp.RequestCtx) (T, error) {
	var zero T
	fn, ok := lookupBinder[T]()
	if !ok {
		return zero, missingBinderError()
	}
	out, err := fn(ctx)
	if err != nil {
		return zero, mapJSONError(err)
	}
	return out, nil
}

// MapBindError translates an error a generated binder returned into the error
// Bind returns for it: a field-level codec failure becomes a 400 validation
// problem naming the field, and an oversize body a 413. An error that is
// already an *HTTPError passes through unchanged, and so does nil.
//
// Generated BindObject functions call it, so a binder that never saw a request
// fails with the value Bind would have returned for the same JSON.
func MapBindError(err error) error {
	if err == nil {
		return nil
	}
	return mapJSONError(err)
}

func mapJSONError(err error) error {
	je, ok := jsonbind.AsError(err)
	if !ok {
		return err
	}
	problem := Problem{Code: je.Code, Message: je.Message}
	if je.Code == "payload_too_large" {
		return PayloadTooLarge(problem, err)
	}
	if je.Field != "" {
		return Validation(Field(je.Field, "payload", je.Message))
	}
	return BadRequest(problem, err)
}
