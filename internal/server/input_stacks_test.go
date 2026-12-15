package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseContainerLogs(t *testing.T) {
	cases := []struct {
		query string
		host  string
		id    string
		tail  int
	}{
		{"hostId=h1&id=c1", "h1", "c1", 200},
		{"hostId=h1&id=c1&tail=500", "h1", "c1", 500},
		{"hostId=h1&id=c1&tail=0", "h1", "c1", 200},
		{"hostId=h1&id=c1&tail=99999", "h1", "c1", 2000},
		{"hostId=h1&id=c1&tail=nope", "h1", "c1", 200},
		{"hostId=%20h1%20&id=%20c1%20", "h1", "c1", 200},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/stacks/resources/containers/logs?"+tc.query, nil)
		in := parseContainerLogs(req)
		if in.HostID != tc.host || in.ID != tc.id || in.Tail != tc.tail {
			t.Fatalf("%s parsed as %+v", tc.query, in)
		}
	}
}
