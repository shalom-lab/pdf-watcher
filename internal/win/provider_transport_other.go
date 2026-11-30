//go:build !windows

package win

import "net/http"

func ProviderTransport() http.RoundTripper { return http.DefaultTransport }
