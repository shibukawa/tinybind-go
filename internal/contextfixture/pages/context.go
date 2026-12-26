package pages

import (
	"context"

	"github.com/shibukawa/tinybind-go/httpbind"
	"github.com/shibukawa/tinybind-go/internal/contextfixture/site"
)

// Context is the root directory context: every page reads the session.
func Context(ctx context.Context, route RouteParams) (site.Session, error) {
	site.Record(ctx, "context /")
	user := site.UserFrom(ctx)
	switch user {
	case "":
		return site.Session{}, httpbind.Redirect("/login")
	case "mallory":
		return site.Session{}, httpbind.Forbidden(httpbind.Problem{Code: "banned", Message: "banned"})
	}
	return site.Session{User: user, Admin: user == "root"}, nil
}
