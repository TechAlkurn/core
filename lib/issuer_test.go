package lib

import (
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func issuerOf(t *testing.T, tok string) string {
	t.Helper()
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(tok, claims); err != nil {
		t.Fatal(err)
	}
	iss, _ := claims["iss"].(string)
	return iss
}

func TestTokenIssuer(t *testing.T) {
	t.Setenv("SECRET_KEY", "k")
	t.Setenv("SITE_NAME", "Alkurn")
	t.Setenv("API_ENDPOINT", "https://api.example.com")

	t.Setenv("DOMAIN_NAME", "")
	t.Setenv("DOMAIN_BACKEND_API", "")
	t.Setenv("DOMAIN_FRONTEND_API", "")
	if got := TokenIssuer("backend"); got != "" {
		t.Errorf("no DOMAIN_NAME: TokenIssuer = %q, want empty", got)
	}
	if got := issuerOf(t, JwtGenerate(1)); got != "Alkurn" {
		t.Errorf("JwtGenerate fallback iss = %q", got)
	}
	tok, err := GenerateJWT(1)
	if err != nil {
		t.Fatal(err)
	}
	if got := issuerOf(t, tok); got != "https://api.example.com" {
		t.Errorf("GenerateJWT fallback iss = %q", got)
	}

	t.Setenv("DOMAIN_NAME", "example.com")
	if got := TokenIssuer("backend"); got != "beapi.example.com" {
		t.Errorf("backend: %q", got)
	}
	// This test file's path has neither "backend" nor "frontend".
	if got := issuerOf(t, JwtGenerate(1)); got != "feapi.example.com" {
		t.Errorf("JwtGenerate iss = %q", got)
	}
	tok, _ = GenerateJWT(1)
	if got := issuerOf(t, tok); got != "feapi.example.com" {
		t.Errorf("GenerateJWT iss = %q", got)
	}

	t.Setenv("DOMAIN_BACKEND_API", "https://beapi.amlakserv.com")
	t.Setenv("DOMAIN_FRONTEND_API", "https://feapi.amlakserv.com")
	if got := TokenIssuer("backend"); got != "https://beapi.amlakserv.com" {
		t.Errorf("backend API env: %q", got)
	}
	if got := issuerOf(t, JwtGenerate(1)); got != "https://feapi.amlakserv.com" {
		t.Errorf("JwtGenerate API env iss = %q", got)
	}
	tok, _ = GenerateJWT(1)
	if got := issuerOf(t, tok); got != "https://feapi.amlakserv.com" {
		t.Errorf("GenerateJWT API env iss = %q", got)
	}
}
