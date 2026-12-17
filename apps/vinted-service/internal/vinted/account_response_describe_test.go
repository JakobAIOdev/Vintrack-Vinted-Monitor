package vinted

import (
	"strings"
	"testing"
)

func TestDescribeAccountResponseNeverIncludesValues(t *testing.T) {
	body := []byte(`{"code":0,"conversations":[{"body":"secret text"}],"pagination":{"current_page":1},"token":"abc.def.ghi","bad key":1}`)
	got := describeAccountResponse(200, "application/json; charset=utf-8", body)
	want := "status=200 type=application/json bytes="
	if !strings.HasPrefix(got, want) {
		t.Fatalf("unexpected prefix: %q", got)
	}
	if !strings.HasSuffix(got, "json=true keys=code,conversations,pagination,token") {
		t.Fatalf("unexpected keys: %q", got)
	}
	for _, leaked := range []string{"secret", "abc.def.ghi", "bad key", "current_page"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("summary leaked %q: %q", leaked, got)
		}
	}
}

func TestDescribeAccountResponseHTML(t *testing.T) {
	got := describeAccountResponse(404, "text/html; charset=utf-8", []byte("<!DOCTYPE html><title>x</title>"))
	if got != "status=404 type=text/html bytes=31 json=false" {
		t.Fatalf("got %q", got)
	}
}
