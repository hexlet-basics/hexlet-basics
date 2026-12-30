package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The client address follows the path a request takes to the pod: Cloudflare's
// header first, then the peer the ALB appended to X-Forwarded-For, then the
// connection itself. Headers a client can write but no proxy of ours sets are
// not read.
func TestTheClientAddressIsTheOneTheProxiesVouchFor(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{"cloudflare names the client", map[string]string{
			"CF-Connecting-IP": "8.8.8.8", "X-Forwarded-For": "8.8.8.8, 1.1.1.1",
		}, "8.8.8.8"},
		{"the peer the ALB appended, not what the client prepended", map[string]string{
			"X-Forwarded-For": "1.1.1.1, 10.0.0.5, 9.9.9.9",
		}, "9.9.9.9"},
		{"a header no proxy of ours sets is ignored", map[string]string{
			"X-Real-IP": "1.1.1.1",
		}, "4.4.4.4"},
		{"a direct connection", map[string]string{}, "4.4.4.4"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			r.RemoteAddr = "4.4.4.4:51234"

			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}

			var got string

			WithClientIP(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, _ = ClientIP(r.Context())
			})).ServeHTTP(httptest.NewRecorder(), r)

			assert.Equal(t, tc.want, got)
		})
	}
}
