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
		{"public pgs pass", RequireLogin(nil, "inquiry"), "inquiry", "", true},
		{"public pgs other key needs token", RequireLogin(nil, "inquiry"), "save", "", false},
		{"backend config built-in public", RequireLogin(map[string]any{"auth": "backend"}), "config", "", true},
		{"backend pgs public", RequireLogin(map[string]any{"auth": "backend"}, "payment-confirmed"), "payment-confirmed", "", true},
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

func TestRequireLoginAppliesDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origGet := config.GetString
	config.GetString = func(string) string { return "" }
	defer func() { config.GetString = origGet }()

	var hasDeadline bool
	var inFlight int
	r := gin.New()
	r.Use(RequireLogin(map[string]any{"skip": []string{"list"}}))
	r.Use(HandlerFuncs...) // installing both must not take two slots
	r.GET("/x", func(c *gin.Context) {
		_, hasDeadline = c.Request.Context().Deadline()
		inFlight = len(defaultLimiter.sem)
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x?key=list", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if !hasDeadline {
		t.Error("request context has no deadline")
	}
	if inFlight != 1 {
		t.Errorf("limiter slots held = %d, want 1", inFlight)
	}
	if n := len(defaultLimiter.sem); n != 0 {
		t.Errorf("limiter slots after request = %d, want 0", n)
	}
}

// frontendCaller calls RequireLogin from this file, whose path contains
// neither "backend" nor "frontend".
func frontendCaller() gin.HandlerFunc { return RequireLogin(nil) }
