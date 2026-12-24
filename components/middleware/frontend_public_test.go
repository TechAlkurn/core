package middleware

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TechAlkurn/core/config"
	"github.com/TechAlkurn/core/reqctx"
	"github.com/gin-gonic/gin"
)

// A bad token on a public page is ignored (guest); on a private page it is rejected.
func TestFrontendMiddlewareInvalidToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	orig := verifyToken
	origGet := config.GetString
	config.GetString = func(string) string { return "" }
	defer func() { verifyToken = orig; config.GetString = origGet }()
	verifyToken = func(string) (reqctx.Identity, error) {
		return reqctx.Identity{}, errors.New("token signature is invalid: signature is invalid")
	}

	cases := []struct {
		url       string
		wantReach bool
	}{
		{"/catalog/index?key=tag-types", true},
		{"/catalog/index?key=wishlist", false},
	}
	for _, tc := range cases {
		e := gin.New()
		reached := false
		var uid uint32 = 99
		e.Any("/catalog/index", FrontendMiddleware("search", "view"), func(c *gin.Context) {
			reached = true
			id, _ := reqctx.From(c.Request.Context())
			uid = id.UserID
			c.Status(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		req.Header.Set("Authorization", "Bearer bad")
		e.ServeHTTP(httptest.NewRecorder(), req)
		if reached != tc.wantReach {
			t.Errorf("%s: reached handler = %v, want %v", tc.url, reached, tc.wantReach)
		}
		if reached && uid != 0 {
			t.Errorf("%s: guest request carried UserID %d", tc.url, uid)
		}
	}
}
