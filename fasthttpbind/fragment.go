package fasthttpbind

import (
	"context"

	"github.com/shibukawa/tinybind-go/internal/bindcore"
	"github.com/shibukawa/tinygodriver/fasthttp"
)

// ErrNoFragment reports a fragment render of a route whose own handler owns the
// response. It is the same value on every transport.
var ErrNoFragment = bindcore.ErrNoFragment

// NoFragment returns an error wrapping [ErrNoFragment] for the route pattern.
// A generated RenderFragment returns it for a path that matches such a route.
func NoFragment(pattern string) error { return bindcore.NoFragment(pattern) }

// FragmentRequest builds the request a route tree's generated RenderFragment
// decodes, for a page rendered outside any HTTP response. It is the net/http
// runtime's FragmentRequest on this transport: the path values of the matched
// pattern are stored as the user values [PathValue] reads, as a router would.
//
// A RequestCtx carries no caller context, so ctx is not stored on it; the
// generated RenderFragment renders and runs the route's contexts under ctx
// itself and reads only the route out of the request.
func FragmentRequest(ctx context.Context, target string, paths []string) (*fasthttp.RequestCtx, int, error) {
	_ = ctx
	matched, err := bindcore.MatchFragment(paths, target)
	if err != nil {
		return nil, -1, err
	}
	var request fasthttp.Request
	request.Header.SetMethod(fasthttp.MethodGet)
	request.SetRequestURI(matched.RequestURI)
	out := &fasthttp.RequestCtx{}
	out.Init(&request, nil, nil)
	for i, name := range matched.Names {
		out.SetUserValue(name, matched.Values[i])
	}
	return out, matched.Index, nil
}
