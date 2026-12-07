package authorization

import "testing"

func TestTokenIssuer(t *testing.T) {
	t.Setenv("SITE_NAME", "Alkurn")
	t.Setenv("DOMAIN_NAME", "")
	if got := tokenIssuer("backend"); got != "Alkurn" {
		t.Errorf("no DOMAIN_NAME: got %q, want SITE_NAME", got)
	}
	t.Setenv("DOMAIN_NAME", "example.com")
	if got := tokenIssuer("backend"); got != "beapi.example.com" {
		t.Errorf("backend: got %q", got)
	}
	if got := tokenIssuer("frontend"); got != "feapi.example.com" {
		t.Errorf("frontend: got %q", got)
	}
}
