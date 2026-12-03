package middleware

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsOriginAllowedWildcardHardening(t *testing.T) {
	t.Parallel()

	allowed := []string{
		"https://*.cafemood.app",
		"https://cafemood.app",
	}

	cases := []struct {
		name   string
		origin string
		want   bool
	}{
		{name: "valid subdomain", origin: "https://staging.cafemood.app", want: true},
		{name: "valid nested subdomain", origin: "https://pr-42.staging.cafemood.app", want: true},
		{name: "exact apex match", origin: "https://cafemood.app", want: true},
		{name: "reject query bypass", origin: "https://evil.com?.cafemood.app", want: false},
		{name: "reject userinfo bypass", origin: "https://evil.com@.cafemood.app", want: false},
		{name: "reject path bypass", origin: "https://evil.com/.cafemood.app", want: false},
		{name: "reject fragment bypass", origin: "https://evil.com#.cafemood.app", want: false},
		{name: "reject wrong scheme", origin: "http://sub.cafemood.app", want: false},
		{name: "reject empty label", origin: "https://..cafemood.app", want: false},
		{name: "reject leading hyphen label", origin: "https://-sub.cafemood.app", want: false},
		{name: "reject trailing hyphen label", origin: "https://sub-.cafemood.app", want: false},
		{name: "reject suffix without dot", origin: "https://evilcafemood.app", want: false},
		{name: "reject empty origin", origin: "", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, isOriginAllowed(tc.origin, allowed))
		})
	}
}
