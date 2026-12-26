package org_

import (
	"context"
	"strings"

	"github.com/shibukawa/tinybind-go/htmlbind"
	"github.com/shibukawa/tinybind-go/httpbind"
	"github.com/shibukawa/tinybind-go/internal/contextfixture/site"
)

// Org is this directory's context value. Its type is declared here, so the
// layout beside it reads it without importing anything.
type Org struct {
	Slug   string
	Name   string
	Viewer string
}

// Context runs after the root's, so the session it put in ctx is already there.
func Context(ctx context.Context, route RouteParams) (Org, error) {
	site.Record(ctx, "context orgs/org_")
	switch route.Org {
	case "missing":
		return Org{}, httpbind.NotFound(httpbind.Problem{Code: "no_org", Message: "no such org"})
	case "old":
		return Org{}, httpbind.Redirect("/orgs/new/projects")
	}
	session := htmlbind.BindingValue[site.Session](ctx, "")
	return Org{Slug: route.Org, Name: strings.ToUpper(route.Org), Viewer: session.User}, nil
}
