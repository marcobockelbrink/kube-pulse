package httpx

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestRetryAfterRoundsUp(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{{time.Nanosecond, "1"}, {1500 * time.Millisecond, "2"}, {time.Hour, "3600"}} {
		w := httptest.NewRecorder()
		Problem(w, 429, "rate_limited", c.d)
		if got := w.Header().Get("Retry-After"); got != c.want {
			t.Errorf("%v: %q want %q", c.d, got, c.want)
		}
	}
}
