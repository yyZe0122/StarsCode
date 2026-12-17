package providerhttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func transportFailure(err error) *providerapi.Failure {
	if f := providerapi.FailureOf(err); f != nil {
		return f
	}
	var op *net.OpError
	var dns *net.DNSError
	var network net.Error
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var ca x509.UnknownAuthorityError
	var host x509.HostnameError
	var invalid x509.CertificateInvalidError
	code := "transport_unknown"
	switch {
	case errors.As(err, &op) && op.Op == "proxyconnect":
		code = "proxy_connect"
	case errors.As(err, &dns):
		code = "dns"
	case errors.Is(err, syscall.ECONNREFUSED):
		code = "connection_refused"
	case errors.As(err, &cert) || errors.As(err, &record) || errors.As(err, &alert) || errors.As(err, &ca) || errors.As(err, &host) || errors.As(err, &invalid):
		code = "tls"
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout():
		code = "timeout"
	case errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, ErrStreamEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EPIPE):
		code = "connection_interrupted"
	}
	return providerapi.NewFailure(code)
}

// A CONNECT challenge otherwise loses its status inside net/http.
func NewTransport() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	t := base.Clone()
	t.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, r *http.Response) error {
		if r.StatusCode == 407 {
			return providerapi.WithFailure(errors.New("proxy authentication required"), StatusFailure(r, ""))
		}
		return nil
	}
	return t
}

// StatusFailure never authorizes a retry or a switch to a different model.
func StatusFailure(r *http.Response, evidence providerapi.RequestRejection) *providerapi.Failure {
	code := "http_unknown"
	switch r.StatusCode {
	case 400, 422:
		code = "http_invalid_request"
	case 401:
		code = "http_authentication"
	case 403:
		code = "http_permission"
	case 407:
		code = "proxy_authentication"
	case 429:
		switch evidence {
		case providerapi.RejectedRateLimit:
			code = "http_rate_limit"
		case providerapi.RejectedQuota:
			code = "http_quota"
		}
	default:
		if r.StatusCode >= 500 && r.StatusCode <= 599 {
			code = "http_upstream"
		}
	}
	f := providerapi.NewFailure(code)
	f.HTTPStatus = r.StatusCode
	if r.StatusCode == 429 || r.StatusCode == 503 {
		if wait := ParseRetryAfter(r.Header.Get("Retry-After")); wait > 0 && wait <= 24*time.Hour {
			f.RetryAfterSeconds = int64(wait / time.Second)
		}
	}
	return f
}

func ResponseFailure(err error) *providerapi.Failure {
	f := transportFailure(err)
	if f.Code == "transport_unknown" {
		return providerapi.NewFailure("response_invalid")
	}
	return f
}
