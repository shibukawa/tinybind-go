// Package bindcore holds the declarations both transport runtimes need and
// neither should own: the error model, the uploaded-file value, and the check
// helpers. Keeping them here is what lets an error cross between the net/http
// and fasthttp surfaces and still match, and what keeps a model struct naming
// File from pulling a transport in behind it.
//
// It imports no transport package. The error model and the check helpers are
// declared in bindlite, which imports even less, and are re-declared here.
package bindcore

import "github.com/shibukawa/tinybind-go/internal/bindcore/bindlite"

// Problem is an application error payload carried by status helpers.
type Problem = bindlite.Problem

// FieldError describes a single field-level validation failure.
type FieldError = bindlite.FieldError

// HTTPError is an HTTP-mapped error with optional RFC 9457 details and cause.
type HTTPError = bindlite.HTTPError

// Field builds a field-level validation error.
func Field(field, location, message string) FieldError {
	return bindlite.Field(field, location, message)
}

// StatusText returns the reason phrase of an HTTP status code.
func StatusText(status int) string { return bindlite.StatusText(status) }

func statusError(status int, title string, problem Problem, cause ...error) error {
	return bindlite.StatusError(status, title, problem, cause...)
}

// BadRequest returns a 400 Bad Request error.
func BadRequest(problem Problem, cause ...error) error { return bindlite.BadRequest(problem, cause...) }

// Unauthorized returns a 401 Unauthorized error.
func Unauthorized(problem Problem, cause ...error) error {
	return bindlite.Unauthorized(problem, cause...)
}

// Forbidden returns a 403 Forbidden error.
func Forbidden(problem Problem, cause ...error) error { return bindlite.Forbidden(problem, cause...) }

// NotFound returns a 404 Not Found error.
func NotFound(problem Problem, cause ...error) error { return bindlite.NotFound(problem, cause...) }

// Redirect returns an error that ends the response with a redirect to target.
// See bindlite.Redirect.
func Redirect(target string, status ...int) error { return bindlite.Redirect(target, status...) }

// RedirectTarget reports the target and status of a redirect error.
func RedirectTarget(err error) (string, int, bool) { return bindlite.RedirectTarget(err) }

// Conflict returns a 409 Conflict error.
func Conflict(problem Problem, cause ...error) error { return bindlite.Conflict(problem, cause...) }

// PayloadTooLarge returns a 413 Payload Too Large error.
func PayloadTooLarge(problem Problem, cause ...error) error {
	return bindlite.PayloadTooLarge(problem, cause...)
}

// Internal returns a 500 Internal Server Error that wraps err.
func Internal(err error) error { return bindlite.Internal(err) }

// Validation returns a 400 Bad Request validation error with field details.
func Validation(fields ...FieldError) error { return bindlite.Validation(fields...) }

// AsHTTPError extracts *HTTPError from err if present.
func AsHTTPError(err error) (*HTTPError, bool) { return bindlite.AsHTTPError(err) }

// BindError is returned when binding fails for a specific field/source.
func BindError(field, location, message string) error {
	return bindlite.BindError(field, location, message)
}
