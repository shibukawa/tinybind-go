package httpbind

import (
	"context"
	"net/http"

	"github.com/shibukawa/tinybind-go/internal/bindcore"
)

// ErrNoFragment reports a fragment render of a route whose own handler owns the
// response. It is the same value on every transport.
var ErrNoFragment = bindcore.ErrNoFragment

// NoFragment returns an error wrapping [ErrNoFragment] for the route pattern.
// A generated RenderFragment returns it for a path that matches such a route.
func NoFragment(pattern string) error { return bindcore.NoFragment(pattern) }

// FragmentRequest builds the GET request a route tree's generated
// RenderFragment decodes, for a page rendered outside any HTTP response.
//
// target is a path with an optional query, and paths are the tree's route
// patterns without their method, in net/http spelling. The one net/http's
// ServeMux would choose is matched, and its index returned together with a
// request carrying target's query and that pattern's path values, so the
// route's DecodeRoute reads it exactly as it reads a served request. The
// request carries ctx.
//
// No match is a 404 Problem error, and a target that is not an absolute path a
// 400 one.
func FragmentRequest(ctx context.Context, target string, paths []string) (*http.Request, int, error) {
	matched, err := bindcore.MatchFragment(paths, target)
	if err != nil {
		return nil, -1, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, matched.RequestURI, nil)
	if err != nil {
		return nil, -1, BadRequest(Problem{Code: "invalid_fragment_path", Message: err.Error()})
	}
	for i, name := range matched.Names {
		r.SetPathValue(name, matched.Values[i])
	}
	return r, matched.Index, nil
}
