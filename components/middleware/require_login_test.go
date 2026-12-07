package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TechAlkurn/core/config"
	"github.com/TechAlkurn/core/reqctx"
	"github.com/gin-gonic/gin"
)

func TestRequireLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	orig := verifyToken
	verifyToken = func(string) (reqctx.Identity, error) { return reqctx.Identity{UserID: 7}, nil }
	origGet := config.GetString
	config.GetString = func(string) string { return "" }
	defer func() { verifyToken = orig; config.GetString = origGet }()

	run := func(h gin.HandlerFunc, key, token string) bool {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/x?key="+key, nil)
		if token != "" {
			c.Request.Header.Set("Authorization", token)
		}
		h(c)
		return !c.IsAborted()
	}

	cases := []struct {
		name  string
		h     gin.HandlerFunc
		key   string
		token string
		want  bool
	}{
		{"frontend default needs token", RequireLogin(nil), "save", "", false},
		{"frontend with token", RequireLogin(nil), "save", "tok", true},
		{"skip passes", RequireLogin(map[string]any{"skip": []string{"list"}}), "list", "", true},
		{"not required passes", RequireLogin(map[string]any{"required": []string{"save"}}), "list", "", true},
		{"backend needs token", RequireLogin(map[string]any{"auth": "backend"}), "save", "", false},
		{"backend public page", RequireLogin(map[string]any{"auth": "backend", "public": []string{"inquiry"}}), "inquiry", "", true},
		{"frontend helper public page", RequireFrontendLogin(nil, "inquiry"), "inquiry", "", true},
		{"backend helper config built-in public", RequireBackendLogin(nil), "config", "", true},
		{"backend helper needs token", RequireBackendLogin(nil), "save", "", false},
	}
	for _, tc := range cases {
		if got := run(tc.h, tc.key, tc.token); got != tc.want {
			t.Errorf("%s: passed=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRequireLoginBadAuthPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic for unknown auth")
		}
	}()
	RequireLogin(map[string]any{"auth": "admin"})
}
