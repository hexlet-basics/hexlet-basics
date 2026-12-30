package handlers

import (
	"context"
	"net/http"

	"github.com/realclientip/realclientip-go"
)

type clientIPKey struct{}

// clientIPStrategy follows the path a request takes: Cloudflare (proxied
// records, terraform/cloudflare.tf), then the Yandex Cloud ALB, then the pod.
// Cloudflare names the client in CF-Connecting-IP. Without it, the ALB appends
// the address it was connected from to X-Forwarded-For, so the rightmost
// address outside the private ranges is the peer; whatever a client wrote to
// the left of it is skipped. A request with neither is a direct connection.
// CF-Connecting-IP is trusted as long as the origin answers only through
// Cloudflare (k8s/app-chart/values.yaml, the ingress note).
func clientIPStrategy() realclientip.ChainStrategy {
	cloudflare, err := realclientip.NewSingleIPHeaderStrategy("CF-Connecting-IP")
	if err != nil {
		panic(err) // a static header name: cannot fail
	}

	forwarded, err := realclientip.NewRightmostNonPrivateStrategy("X-Forwarded-For")
	if err != nil {
		panic(err) // a static header name: cannot fail
	}

	return realclientip.NewChainStrategy(cloudflare, forwarded, realclientip.RemoteAddrStrategy{})
}

// requestInfo is what an Audit Record needs from the HTTP request and a
// security handler or MCP tool cannot read from a context otherwise.
type requestInfo struct {
	userAgent string
	requestID string
}

type requestInfoKey struct{}

// WithClientIP puts the submitting client's address into the request context,
// together with the user agent and the caller's request id, which the audit
// trail records for refusals too (a refusal happens in the security handler,
// where only a context is at hand).
// ogen hands operations only a context, and lead attribution needs the IP
// legacy took from ahoy's visit (ADR-0015). Behind the ingress RemoteAddr is
// the proxy, so clientIPStrategy reads the forwarding headers first; the value
// is attribution and audit data and an in-memory rate-limit key, never an
// authorization decision.
func WithClientIP(next http.Handler) http.Handler {
	strategy := clientIPStrategy()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), requestInfoKey{}, requestInfo{
			userAgent: r.UserAgent(),
			requestID: r.Header.Get(requestIDHeader),
		})

		ip := strategy.ClientIP(r.Header, r.RemoteAddr)
		if ip != "" {
			ctx = context.WithValue(ctx, clientIPKey{}, ip)
		}

		r = r.WithContext(ctx)
		next.ServeHTTP(w, r)
	})
}

// ClientIP returns the address WithClientIP resolved, if any.
func ClientIP(ctx context.Context) (string, bool) {
	ip, ok := ctx.Value(clientIPKey{}).(string)

	return ip, ok
}
