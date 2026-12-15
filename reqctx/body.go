package reqctx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/TechAlkurn/core/action"
	"github.com/sirupsen/logrus"

	"github.com/gin-gonic/gin"
)

var Log = logrus.New()

// CheckBody vets a write request's JSON body before GrpcAction.Request reads
// it, and restores the body so Request still can. GrpcAction.Request drops
// binding errors and sends the gRPC call an empty form, so without this a
// malformed body only surfaced later as a vague "Invalid Request".
//
//   - Malformed JSON, or JSON that is not an object: responds 400 with the
//     parse error and returns false; the caller must return.
//
//   - Valid JSON without a {"form": {...}} object: logs a warning and
//     returns true (some actions legitimately send no form).
//
//   - Empty bodies, GET/DELETE and multipart requests: returns true.
//
//     if !rpc.CheckBody(c) {
//     return
//     }
func CheckBody(c *gin.Context) bool {
	err := bodyError(c)
	if err == nil {
		return true
	}
	var bad *badJSON
	if errors.As(err, &bad) {
		action.NewResponse(c).Abort(err)
		return false
	}
	Log.Warnf("request body did not bind: %s %s: %v", c.Request.Method, c.Request.URL.Path, err)
	return true
}

// badJSON marks a body that is not a JSON object, which must be rejected.
type badJSON struct{ err error }

func (e *badJSON) Error() string { return "invalid JSON body: " + e.err.Error() }
func (e *badJSON) Unwrap() error { return e.err }

// bodyError reports why the body would not bind as {"form": {...}}: a
// *badJSON for malformed JSON, another error for a missing form object, or
// nil when it would bind (or there is no JSON body to bind).
func bodyError(c *gin.Context) error {
	switch c.Request.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		return nil
	}
	if strings.HasPrefix(c.ContentType(), "multipart/") || c.Request.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(c.Request.Body)
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		// Position only: body text is never echoed, as it may hold
		// passwords or payment details.
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return &badJSON{fmt.Errorf("%w at byte %d", err, syntax.Offset)}
		}
		var typ *json.UnmarshalTypeError
		if errors.As(err, &typ) {
			return &badJSON{fmt.Errorf("expected a JSON object, got %s", typ.Value)}
		}
		return &badJSON{err}
	}
	if _, ok := body["form"].(map[string]any); !ok {
		return errors.New(`missing "form" object: send {"form": {...}}`)
	}
	return nil
}
