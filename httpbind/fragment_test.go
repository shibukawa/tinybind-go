package httpbind

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestFragmentRequestAgreesWithServeMux holds the matcher to the router a
// served request goes through, so a fragment and a page of one path never
// reach different routes.
func TestFragmentRequestAgreesWithServeMux(t *testing.T) {
	paths := []string{"/", "/users/{id}", "/users/new", "/docs/{rest...}", "/docs/intro", "/about"}
	mux := http.NewServeMux()
	for i, path := range paths {
		pattern := "GET " + path
		if path == "/" {
			pattern = "GET /{$}"
		}
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Index", string(rune('0'+i)))
			w.Header().Set("X-Id", r.PathValue("id")+r.PathValue("rest"))
		})
	}
	for _, target := range []string{"/", "/users/42", "/users/new", "/users/", "/users", "/docs/", "/docs", "/docs/a/b", "/docs/intro", "/about", "/about/", "/nope", "/users/a%2Fb"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		served := rec.Code == http.StatusOK

		r, index, err := FragmentRequest(context.Background(), target, paths)
		if served != (err == nil) {
			t.Errorf("%s: ServeMux status %d, FragmentRequest error %v", target, rec.Code, err)
			continue
		}
		if !served {
			continue
		}
		if got := string(rune('0' + index)); got != rec.Header().Get("X-Index") {
			t.Errorf("%s: matched %d, ServeMux chose %s", target, index, rec.Header().Get("X-Index"))
		}
		if got := r.PathValue("id") + r.PathValue("rest"); got != rec.Header().Get("X-Id") {
			t.Errorf("%s: path value %q, ServeMux read %q", target, got, rec.Header().Get("X-Id"))
		}
	}
}

func TestFragmentRequestCarriesTheQueryAndContext(t *testing.T) {
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "v")
	r, _, err := FragmentRequest(ctx, "/users/7?tab=a&tab=b", []string{"/users/{id}"})
	if err != nil {
		t.Fatal(err)
	}
	if got := QueryLookupAll(Queries(r), "tab"); len(got) != 2 || got[1] != "b" {
		t.Errorf("tab = %v", got)
	}
	if r.Context().Value(key{}) != "v" {
		t.Error("the request does not carry the caller's context")
	}
	if !errors.Is(NoFragment("GET /x"), ErrNoFragment) {
		t.Error("NoFragment does not wrap ErrNoFragment")
	}
}
