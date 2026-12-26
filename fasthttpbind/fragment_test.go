package fasthttpbind

import (
	"context"
	"testing"
)

func TestFragmentRequestCarriesPathAndQuery(t *testing.T) {
	r, index, err := FragmentRequest(context.Background(), "/users/7?tab=a&tab=b", []string{"/", "/users/{id}"})
	if err != nil {
		t.Fatal(err)
	}
	if index != 1 {
		t.Errorf("index = %d", index)
	}
	if got := PathValue(r, "id"); got != "7" {
		t.Errorf("id = %q", got)
	}
	if got := QueryLookupAll(Queries(r), "tab"); len(got) != 2 || got[1] != "b" {
		t.Errorf("tab = %v", got)
	}
	if _, _, err := FragmentRequest(context.Background(), "/nope", []string{"/"}); err == nil {
		t.Error("an unknown path matched")
	}
}
