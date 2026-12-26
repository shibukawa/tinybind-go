package raw

import "net/http"

// Load owns the whole response, so the route runs no directory context.
func Load(w http.ResponseWriter, r *http.Request) {
	_ = Page(PageParams{})
	w.Write([]byte("raw"))
}
