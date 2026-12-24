package middleware

// rbac.middleware.go — gate an admin route group with the RBAC
// engine ported from yii\rbac\DbManager. Chained AFTER
// BackendMiddleware / FrontendMiddleware so that the request context identity is
// already populated by the time CheckAccess runs.
//
// Usage (backend controller):
//
//     gr.Use(middleware.BackendMiddleware())
//     gr.Use(middleware.RbacMiddleware(
//         middleware.RbacOptions{
//             Prefix:     "core",
//             Exceptions: []string{"config", "translate"},
//         },
//     ))
//
// A request that hits /core?key=auth-item with POST is checked
// against the following permission names, in order — the first hit
// wins:
//
//     1. core:auth-item:post      (prefix + key + method — most specific)
//     2. core:auth-item           (prefix + key)
//     3. auth-item:post           (key + method — no prefix)
//     4. auth-item                (key alone — the loosest)
//
// Admins list whichever names they want to gate in auth_item / edges
// via /core?key=auth-item; the middleware doesn't invent items and
// won't mint permissions on the fly.

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/TechAlkurn/core/components/rbac"
	"github.com/TechAlkurn/core/cons"

	"github.com/TechAlkurn/core/reqctx"

	"github.com/TechAlkurn/core/action"
	"github.com/TechAlkurn/core/lib"

	"github.com/gin-gonic/gin"
)

// RbacOptions configures one call-site's behaviour without needing
// per-route middleware definitions.
type RbacOptions struct {
	// Prefix is prepended to every candidate permission name — set
	// to the route group's own tag ("core", "user", "catalog") so
	// permission names stay unambiguous across groups.
	Prefix string

	// Exceptions is the set of ?key= values that bypass the check.
	// Match BackendMiddleware's `pgs` semantics: passthrough for
	// endpoints that are already public or authorised elsewhere.
	Exceptions []string

	// AllowIfAdmin skips the CheckAccess call when the caller's
	// user id equals cons.ADMIN_ID. Default true. Turn off for the
	// rare case where you want admins to be subject to the same
	// permission rows as everyone else.
	AllowIfAdmin bool

	// AllowIfNoAssignments returns true from CheckAccess for users
	// with no auth_assignment rows at all. Default false — Yii2's
	// hasNoAssignments returns true so the manager short-circuits,
	// but we treat that as a hard deny at the middleware layer.

	// DenyMessage overrides the abort message. Defaults to
	// cons.NoPermission.
	DenyMessage string
}

// RbacMiddleware returns a gin handler that runs CheckAccess against
// the derived permission name(s) and aborts with 403 when nothing
// matches. Accepts either variadic RbacOptions (uses the first) or
// nothing (uses defaults).
func RbacMiddleware(opts ...RbacOptions) gin.HandlerFunc {
	o := RbacOptions{AllowIfAdmin: true}
	if len(opts) > 0 {
		o = opts[0]
		// Zero-value bool defaults to false when the caller passes
		// a struct — restore the intended default explicitly.
		if !opts[0].AllowIfAdmin && opts[0].DenyMessage == "" && len(opts[0].Exceptions) == 0 && opts[0].Prefix == "" {
			o.AllowIfAdmin = true
		}
	}
	deny := o.DenyMessage
	if deny == "" {
		deny = cons.NoPermission
	}

	return func(c *gin.Context) {
		key := deriveKey(c)
		if key != "" && lib.InArray(key, o.Exceptions) {
			c.Next()
			return
		}
		id, _ := reqctx.From(c.Request.Context())
		userId := id.UserID
		if userId == 0 {
			action.NewResponse(c).Abort(errors.New(cons.AuthorizationNotValid))
			return
		}
		if o.AllowIfAdmin && userId == cons.ADMIN_ID {
			c.Next()
			return
		}
		method := strings.ToLower(c.Request.Method)
		params := map[string]any{
			"user_id": userId,
			"method":  method,
			"path":    c.Request.URL.Path,
			"key":     key,
		}
		for _, name := range candidateNames(o.Prefix, key, method) {
			if name == "" {
				continue
			}
			if rbac.Rbac().CheckAccess(userId, name, params) {
				c.Next()
				return
			}
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": deny})
	}
}

// deriveKey matches BackendMiddleware's own key resolution:
// ?key=<pg> when set, otherwise the last URL segment (so /core/foo
// still has "foo" to gate on when the caller omits ?key).
func deriveKey(c *gin.Context) string {
	if k := c.Query("key"); k != "" {
		return k
	}
	segs := strings.Split(strings.Trim(c.Request.URL.Path, "/"), "/")
	if len(segs) == 0 {
		return ""
	}
	return segs[len(segs)-1]
}

// candidateNames returns the permission names to try, most-specific
// first. Empty prefix / key are dropped so a caller that omits one
// still gets sensible checks against the other.
func candidateNames(prefix, key, method string) []string {
	var out []string
	switch {
	case prefix != "" && key != "":
		out = append(out, prefix+":"+key+":"+method, prefix+":"+key)
	case prefix != "" && key == "":
		out = append(out, prefix+":"+method, prefix)
	}
	if key != "" {
		out = append(out, key+":"+method, key)
	}
	return out
}

// RequireLogin is the one login gate for every controller, frontend and
// backend. It runs the token check for the selected ?key= values, lets every
// other request straight through, and applies the register.HandlerFuncs
// limits (DefaultMaxConcurrent in flight, DefaultRequestTimeout deadline) to
// every request, login or not.
//
// Frontend or backend is picked from the file that calls RequireLogin, the
// same rule as the JWT issuer (lib.CallerSource): a path containing
// "backend" gets BackendMiddleware, anything else FrontendMiddleware. The
// path is fixed when routes are set up, so a request can't change it.
// params["auth"] = "frontend" | "backend" overrides it.
//
// pgs (and params["public"]) are the public keys: they work without a token
// but still pick up the caller's identity when one is sent. On top of these,
// BackendMiddleware always treats "config" as public, FrontendMiddleware
// "categories", "tag-types" and "tags", and both add the permitted_pages
// setting.
//
//	gr.Use(middleware.RequireLogin(nil))                         // every key needs login
//	gr.Use(middleware.RequireLogin(nil, "inquiry"))              // all but "inquiry" (public)
//	gr.Use(middleware.RequireLogin(map[string]any{"skip": []string{"list"}}))
//	gr.Use(middleware.RequireLogin(map[string]any{"required": []string{"save", "delete"}}))
//	gr.Use(middleware.RequireLogin(map[string]any{"auth": "backend"}, "inquiry"))
//	gr.Use(middleware.RequireLogin(map[string]any{"login_to_write": true}, "search", "view")) // public keys are read-only for guests
//
// params keys:
/*
┌──────────────────────────────────────────┬────────────────────────────────────────────────────┐
│                  params                  │          Which ?key= values need a login           │
├──────────────────────────────────────────┼────────────────────────────────────────────────────┤
│ nil                                      │ every key except the public ones                   │
├──────────────────────────────────────────┼────────────────────────────────────────────────────┤
│ {"skip": []string{"list"}}               │ every key except list (no auth run at all)         │
├──────────────────────────────────────────┼────────────────────────────────────────────────────┤
│ {"required": []string{"save", "delete"}} │ only save and delete                               │
├──────────────────────────────────────────┼────────────────────────────────────────────────────┤
│ both set                                 │ the required keys, minus any that are also in skip │
└──────────────────────────────────────────┴────────────────────────────────────────────────────┘
*/
// "skip" bypasses auth entirely (no identity even with a token); "public"
// runs auth but allows a missing token. The lists may be []string, []any (as
// decoded from JSON) or a single string.
//
// "login_to_write": true also requires a login for every request that isn't
// GET, HEAD or OPTIONS, public and non-required keys included; only "skip"
// keys are exempt. It replaces a separate LoginToWrite on the group. Leave it
// off when guests must POST to a public key (inquiry forms, webhooks).
//
// RequireLogin replaces FrontendMiddleware / BackendMiddleware and
// register.HandlerFuncs on a group; don't install those too, or the token is
// verified twice.

func RequireLogin(params map[string]any, pgs ...string) gin.HandlerFunc {
	public, _ := stringList(params, "public")
	public = append(append([]string{}, public...), pgs...)
	auth := lib.ToString(params["auth"])
	if lib.IsEmpty(auth) {
		auth = lib.CallerSource(2) // the file that called RequireLogin
	}
	var check gin.HandlerFunc
	switch auth {
	case "frontend":
		check = FrontendMiddleware(public...)
	case "backend":
		check = BackendMiddleware(public...)
	default:
		panic("middleware.RequireLogin: params[\"auth\"] must be \"frontend\" or \"backend\", got " + auth)
	}
	required, hasRequired := stringList(params, "required")
	skip, _ := stringList(params, "skip")
	loginToWrite := false
	if v, ok := params["login_to_write"]; ok {
		if loginToWrite, ok = v.(bool); !ok {
			panic("middleware.RequireLogin: params[\"login_to_write\"] must be a bool")
		}
	}
	return func(c *gin.Context) {
		withDefaults(c, func() {
			key := c.Query("key")
			write := loginToWrite && !isRead(c.Request.Method)
			if slices.Contains(skip, key) || (hasRequired && !write && !slices.Contains(required, key)) {
				c.Next()
				return
			}
			// check lets a public key through without a token, or with one
			// that fails to verify, so a write needs a valid login here.
			if write {
				token := c.GetHeader("Authorization")
				if token == "" {
					action.NewResponse(c).Abort(errors.New(cons.AuthorizationNotValid))
					return
				}
				if authenticate(c, token) {
					c.Next()
				}
				return
			}
			check(c) // aborts without a valid token, otherwise calls c.Next()
		})
	}
}

// stringList reads params[name] as a list of strings. ok reports whether
// the entry was present at all, so an explicit empty "required" list still
// means "no key requires login".
func stringList(params map[string]any, name string) (list []string, ok bool) {
	v, ok := params[name]
	if !ok || v == nil {
		return nil, ok && v != nil
	}
	switch l := v.(type) {
	case []string:
		return l, true
	case []any:
		out := make([]string, 0, len(l))
		for _, s := range l {
			out = append(out, lib.ToString(s))
		}
		return out, true
	case string:
		return []string{l}, true
	default:
		panic("middleware.RequireLogin: params[\"" + name + "\"] must be []string")
	}
}

// isRead reports whether method only reads.
func isRead(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// LoginToWrite rejects guests on every request that isn't GET, HEAD or
// OPTIONS. Install it after an auth middleware. With RequireLogin, set
// params["login_to_write"] instead.
func LoginToWrite() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isRead(c.Request.Method) {
			if id, _ := reqctx.From(c.Request.Context()); id.UserID == 0 {
				action.NewResponse(c).Abort(errors.New(cons.AuthorizationNotValid))
				return
			}
		}
		c.Next()
	}
}
