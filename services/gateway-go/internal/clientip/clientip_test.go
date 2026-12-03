package clientip

import (
	"net/http/httptest"
	"testing"
)

func TestKey(t *testing.T) {
	cases := []struct {
		name    string
		trusted string
		remote  string
		xff     []string
		want    string
	}{
		{"no proxy trusted: the connection's address", "", "203.0.113.7:5123", nil, "203.0.113.7"},
		{"no proxy trusted: the header is ignored", "", "203.0.113.7:5123", []string{"198.51.100.1"}, "203.0.113.7"},
		{"untrusted sender: the header is ignored", "172.18.0.0/16", "203.0.113.7:5123", []string{"198.51.100.1"}, "203.0.113.7"},
		{"trusted proxy: the address it saw", "172.18.0.0/16", "172.18.0.3:40000", []string{"198.51.100.1"}, "198.51.100.1"},
		{"trusted proxy: the client's own entries are skipped", "172.18.0.0/16", "172.18.0.3:40000", []string{"1.2.3.4, 198.51.100.1"}, "198.51.100.1"},
		{"two trusted proxies, two headers", "172.18.0.0/16, 10.0.0.5", "172.18.0.3:40000", []string{"1.2.3.4", "198.51.100.1, 10.0.0.5"}, "198.51.100.1"},
		{"trusted proxy without the header", "172.18.0.3", "172.18.0.3:40000", nil, "172.18.0.3"},
		{"trusted proxy with an unreadable entry", "172.18.0.3", "172.18.0.3:40000", []string{"1.2.3.4, nonsense"}, "172.18.0.3"},
		{"IPv4-mapped IPv6 is IPv4", "", "[::ffff:203.0.113.7]:5123", nil, "203.0.113.7"},
		{"IPv6 is grouped by /64", "", "[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:5123", nil, "2001:db8:1:2::/64"},
		{"IPv6 client behind a proxy", "172.18.0.0/16", "172.18.0.3:40000", []string{"2001:db8:1:2::99"}, "2001:db8:1:2::/64"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := New(tc.trusted)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
			req.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := r.Key(req); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNew_RefusesBadEntries(t *testing.T) {
	for _, s := range []string{"localhost", "172.18.0.0/99", "1.2.3"} {
		if _, err := New(s); err == nil {
			t.Errorf("%q: expected an error", s)
		}
	}
}
