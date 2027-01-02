package auth

import (
	"net/http/httptest"
	"testing"
)

func TestChallenge(t *testing.T) {
	for name, tc := range map[string]struct{ header, value, want string }{
		"no credentials":    {"", "", `Basic realm="x"`},
		"mobile client":     {"Authorization", "Basic dTpw", `Basic realm="x"`},
		"web session":       {"Authorization", "Bearer token", `Bearer realm="x"`},
		"image in the page": {"Sec-Fetch-Mode", "no-cors", `Bearer realm="x"`},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			if tc.header != "" {
				r.Header.Set(tc.header, tc.value)
			}
			if got := Challenge(r, "x"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
