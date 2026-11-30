//go:build windows

package win

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/mattn/go-ieproxy"
)

// ProviderTransport follows the user's proxy settings for external model requests.
var ProviderTransport = sync.OnceValue(func() http.RoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	proxy := ieproxy.GetProxyFunc()
	transport.Proxy = func(req *http.Request) (*url.URL, error) {
		host := req.URL.Hostname()
		if strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback() {
			return nil, nil
		}
		u, err := proxy(req)
		if u != nil && u.Scheme == "" {
			copy := *u
			copy.Scheme = "http"
			return &copy, err
		}
		return u, err
	}
	return transport
})
