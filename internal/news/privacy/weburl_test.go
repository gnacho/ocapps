package privacy

import "testing"

func TestWebURL(t *testing.T) {
	cases := map[string]string{
		"https://example.com/a?b=1": "https://example.com/a?b=1",
		" HTTP://example.com/ ":     "HTTP://example.com/",
		"javascript:alert(1)":       "",
		"JaVaScRiPt:alert(1)":       "",
		" javascript:alert(1)":      "",
		"data:text/html,<script>":   "",
		"vbscript:msgbox":           "",
		"intent://x#Intent;end":     "",
		"file:///etc/passwd":        "",
		"//example.com/relative":    "",
		"/relative/path":            "",
		"":                          "",
		"http://":                   "",
	}
	for in, want := range cases {
		if got := WebURL(in); got != want {
			t.Errorf("WebURL(%q) = %q, want %q", in, got, want)
		}
	}
}
