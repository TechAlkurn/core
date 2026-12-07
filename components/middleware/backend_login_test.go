package middleware

// This file's name contains "backend", so RequireLogin called from here
// picks BackendMiddleware; require_login_test.go's path has neither word,
// so it gets FrontendMiddleware.

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TechAlkurn/core/config"
	"github.com/gin-gonic/gin"
)

func TestRequireLoginDetectsBackendCaller(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origGet := config.GetString
	config.GetString = func(string) string { return "" }
	defer func() { config.GetString = origGet }()

	passes := func(h gin.HandlerFunc, key string) bool {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/x?key="+key, nil)
		h(c)
		return !c.IsAborted()
	}

	// "config" is public only for BackendMiddleware, "categories" only for
	// FrontendMiddleware.
	h := RequireLogin(nil)
	if !passes(h, "config") || passes(h, "categories") {
		t.Error("RequireLogin from a backend file should use BackendMiddleware")
	}
	h = RequireLogin(map[string]any{"auth": "frontend"})
	if passes(h, "config") || !passes(h, "categories") {
		t.Error("explicit auth=frontend should win over the caller path")
	}
	if h := frontendCaller(); passes(h, "config") || !passes(h, "categories") {
		t.Error("RequireLogin from a non-backend file should use FrontendMiddleware")
	}
}
