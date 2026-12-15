package pipeline

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestTransientNetError(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("catalogue empty"), false},
		{fmt.Errorf(`mmc1.pdf: Post "https://api.openai.com/v1/files": net/http: TLS handshake timeout`), true},
		{errors.New("i/o timeout"), true},
		{errors.New("connection reset by peer"), true},
	}
	for _, c := range cases {
		if got := transientNetError(c.err); got != c.want {
			t.Fatalf("%v: got %v want %v", c.err, got, c.want)
		}
	}
	if d := retryDelayFor(errors.New("TLS handshake timeout")); d != netRetryDelay {
		t.Fatalf("net delay=%s", d)
	}
	if d := retryDelayFor(errors.New("no AI profiles")); d != aiRetryDelay {
		t.Fatalf("ai delay=%s", d)
	}
	if netRetryDelay >= aiRetryDelay || netRetryDelay < 30*time.Second {
		t.Fatalf("unexpected delays net=%s ai=%s", netRetryDelay, aiRetryDelay)
	}
}
