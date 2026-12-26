package bindcore

import (
	"errors"
	"testing"
)

func TestMatchFragmentChoosesLikeServeMux(t *testing.T) {
	paths := []string{"/", "/users/{id}", "/users/new", "/docs/{rest...}", "/docs/intro", "/about"}
	cases := []struct {
		target string
		index  int
		values []string
	}{
		{"/", 0, nil},
		{"/users/42?tab=x", 1, []string{"42"}},
		{"/users/new", 2, nil},
		{"/users/a%2Fb", 1, []string{"a/b"}},
		{"/docs/", 3, []string{""}},
		{"/docs/a/b", 3, []string{"a/b"}},
		{"/docs/intro", 4, nil},
		{"/about", 5, nil},
	}
	for _, c := range cases {
		got, err := MatchFragment(paths, c.target)
		if err != nil {
			t.Errorf("%s: %v", c.target, err)
			continue
		}
		if got.Index != c.index || len(got.Values) != len(c.values) {
			t.Errorf("%s: matched %d %v, want %d %v", c.target, got.Index, got.Values, c.index, c.values)
			continue
		}
		for i := range c.values {
			if got.Values[i] != c.values[i] {
				t.Errorf("%s: value %d = %q, want %q", c.target, i, got.Values[i], c.values[i])
			}
		}
	}
	for _, target := range []string{"/users", "/users/", "/docs", "/about/", "/nope", "/users/1/x"} {
		if _, err := MatchFragment(paths, target); err == nil {
			t.Errorf("%s matched", target)
		} else if httpErr, ok := errors.AsType[*HTTPError](err); !ok || httpErr.Status != 404 {
			t.Errorf("%s: %v, want a 404", target, err)
		}
	}
	if _, err := MatchFragment(paths, "https://example.com/about"); err == nil {
		t.Error("an absolute URL matched")
	}
	got, _ := MatchFragment(paths, "/users/7?tab=a&tab=b")
	if got.RequestURI != "/users/7?tab=a&tab=b" {
		t.Errorf("RequestURI = %q", got.RequestURI)
	}
	if !errors.Is(NoFragment("GET /x"), ErrNoFragment) {
		t.Error("NoFragment does not wrap ErrNoFragment")
	}
}
