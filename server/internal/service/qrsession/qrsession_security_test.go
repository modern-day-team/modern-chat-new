package qrsession

import "testing"

func TestIssueBoundRequiresMatchingBind(t *testing.T) {
	s := NewStore()
	token, _, err := s.IssueBound("browser-a")
	if err != nil {
		t.Fatal(err)
	}
	if !s.ConfirmBound(token, 7, "sid-1", 3) {
		t.Fatal("confirm failed")
	}
	res := s.TakeResult(token)
	if res.State != Confirmed || res.Bind != "browser-a" || !res.Bound || res.SID != "sid-1" || res.TV != 3 {
		t.Fatalf("unexpected result: %+v", res)
	}
}
