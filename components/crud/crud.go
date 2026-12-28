// Package crud serves the usual save/delete/view/list endpoints for one table,
// with per-row permission rules, from a single gRPC service method.
//
// The host wraps Serve once with its generated message types and its own form
// and transforms (Adapter), then each endpoint only declares a Resource:
//
//	var act = register.NewGrpcAction[*gen.Request, *gen.Response]()
//
//	func Crud[T any](in *gen.Request, r crud.Resource[T]) (*gen.Response, error) {
//		return crud.Serve(act, in, r, crud.Adapter[T]{
//			Transform: helpers.Transform[T],
//			Entity:    helpers.TransformEntity[T],
//		})
//	}
//
//	func (srv *userService) UserSkill(c context.Context, in *gen.Request) (*gen.Response, error) {
//		return Crud(in, crud.Resource[model.UserSkill]{
//			Deleted:  "Skill deleted.",
//			CanWrite: func(item *model.UserSkill, userID uint32) bool { return item.UserId == userID },
//		})
//	}
package crud

import (
	"errors"
	"slices"

	"github.com/TechAlkurn/core/cons"
	"github.com/TechAlkurn/core/db/activerecord"
	"github.com/TechAlkurn/core/lib"
	"github.com/TechAlkurn/core/reqctx"

	"gorm.io/gorm"
)

// Action reads the current request and builds the response. It is satisfied by
// *register.GrpcAction[Req, Res].
type Action[Req activerecord.Payload, Res any] interface {
	IsPost(in Req) bool
	IsDelete(in Req) bool
	IsBackend(in Req) bool
	IsPrimary(params ...string) bool
	Query(key string) string
	Response(data any, err ...error) (Res, error)
}

// Resource describes how Serve handles table T. CanWrite, CanRead and Scope
// apply to frontend callers; the backend (admin) server is not restricted,
// except for the list when ScopeBackend is set. CanDelete applies to both.
type Resource[T any] struct {
	// Deleted is the message returned after a delete.
	Deleted string
	// CanWrite reports whether userID may update or delete item. Always set it
	// for tables frontend users can reach: nil means anyone may.
	CanWrite func(item *T, userID uint32) bool
	// CanRead reports whether userID may view item; nil means anyone may.
	CanRead func(item *T, userID uint32) bool
	// Scope returns the filter pinned on the list, overriding the query. When
	// nil the list is public and may be narrowed with ?username=.
	Scope func(userID uint32) map[string]any
	// ScopeBackend applies Scope to the backend list too.
	ScopeBackend bool
	// ReadOnly tables have no save: a POST is answered like a GET.
	ReadOnly bool
	// Shared tables (cities, tags, config, ...) belong to no user: saves do not
	// set user_id and the list ignores ?username=.
	Shared bool
	// Args locates the row for view, update checks and delete, as in
	// activerecord.Args; the default is id = ?primary_id=. For a string key use
	// []any{map[string]string{"name": "primary_id"}}.
	Args []any
	// CanDelete is an extra check run on each row before a delete, for backend
	// callers too.
	CanDelete func(item *T) error
	// Save replaces the generic save, e.g. with the table's own form, and
	// returns the response data. CanWrite is still checked first on updates.
	Save func() (any, error)
	// List replaces the generic list and returns the response data. Scope and
	// ?username= are not applied to it.
	List func() (any, error)
}

// Adapter plugs the host app into Serve. Every field is optional.
type Adapter[T any] struct {
	// Transform maps a row for the list and the save response; nil returns the
	// row unchanged.
	Transform func(item *T) any
	// Entity maps a row for the view; nil falls back to Transform.
	Entity func(item *T) any
	// Save runs the host's generic form. It must call prepare on the form
	// before saving: prepare sets the row's owner. nil saves with
	// activerecord.BaseForm in a transaction.
	Save func(prepare func(*activerecord.BaseForm[T])) (*T, error)
	// UserID resolves ?username= on public lists. nil ignores the parameter.
	UserID func(username string) (uint32, error)
}

func (a Adapter[T]) transform(item *T) any {
	if a.Transform != nil {
		return a.Transform(item)
	}
	return item
}

func (a Adapter[T]) entity(item *T) any {
	if a.Entity != nil {
		return a.Entity(item)
	}
	return a.transform(item)
}

// OwnRows is the Scope for tables a user only sees their own rows of.
func OwnRows(userID uint32) map[string]any {
	return map[string]any{"user_id": userID}
}

// Serve answers in for table T: save (POST/PUT/PATCH), delete, view
// (?primary_id=) or list, enforcing r's rules.
func Serve[Req activerecord.Payload, Res, T any](act Action[Req, Res], in Req, r Resource[T], a Adapter[T]) (Res, error) {
	h := handler[Req, Res, T]{act: act, in: in, r: r, a: a}
	switch {
	case act.IsPost(in) && !r.ReadOnly:
		return h.respond(h.save())
	case act.IsDelete(in):
		return h.respond(h.delete())
	case act.IsPrimary():
		return h.respond(h.view())
	default:
		return h.respond(h.list())
	}
}

type handler[Req activerecord.Payload, Res, T any] struct {
	act Action[Req, Res]
	in  Req
	r   Resource[T]
	a   Adapter[T]
}

func (h handler[Req, Res, T]) respond(data any, err error) (Res, error) {
	if err != nil {
		var zero Res
		return zero, err
	}
	return h.act.Response(data)
}

func (h handler[Req, Res, T]) view() (any, error) {
	item, err := activerecord.Get[T](h.in, h.r.Args...)
	if err != nil {
		return nil, err
	}
	if err := h.allow(item, h.r.CanRead); err != nil {
		return nil, err
	}
	return h.a.entity(item), nil
}

func (h handler[Req, Res, T]) delete() (any, error) {
	args := slices.Clone(h.r.Args)
	// activerecord.Del runs func(*T) error params on each row before deleting.
	if h.r.CanWrite != nil {
		args = append(args, func(item *T) error { return h.allow(item, h.r.CanWrite) })
	}
	if h.r.CanDelete != nil {
		args = append(args, h.r.CanDelete)
	}
	if _, err := activerecord.Del[T](h.in, args...); err != nil {
		return nil, err
	}
	return map[string]any{"message": h.r.Deleted}, nil
}

func (h handler[Req, Res, T]) save() (any, error) {
	// Same rule as BaseForm: a missing, zero or non-numeric primary_id creates.
	isUpdate := lib.ToUint32(h.act.Query("primary_id")) > 0
	if isUpdate && h.r.CanWrite != nil && !h.act.IsBackend(h.in) {
		item, err := activerecord.Get[T](h.in, h.r.Args...)
		if err != nil {
			return nil, err
		}
		if err := h.allow(item, h.r.CanWrite); err != nil {
			return nil, err
		}
	}
	if h.r.Save != nil {
		return h.r.Save()
	}
	prepare := func(frm *activerecord.BaseForm[T]) {
		if h.r.Shared || h.act.IsBackend(h.in) {
			return
		}
		// Never trust a user_id from the client: a new row belongs to the
		// caller, and an update keeps the row's owner.
		frm.UserId = reqctx.UserID()
		if isUpdate {
			delete(frm.Form, "user_id")
		} else {
			frm.Set("user_id", frm.UserId)
		}
	}
	save := h.a.Save
	if save == nil {
		save = h.saveForm
	}
	item, err := save(prepare)
	if err != nil {
		return nil, err
	}
	return h.a.transform(item), nil
}

func (h handler[Req, Res, T]) saveForm(prepare func(*activerecord.BaseForm[T])) (*T, error) {
	return activerecord.InTx(func(tx *gorm.DB) (*T, error) {
		frm := activerecord.NewBaseForm[T](h.in, tx)
		prepare(frm)
		return frm.SaveItem()
	})
}

func (h handler[Req, Res, T]) list() (any, error) {
	if h.r.List != nil {
		return h.r.List()
	}
	params := map[string]any{}
	if h.r.Scope != nil {
		if h.r.ScopeBackend || !h.act.IsBackend(h.in) {
			params = h.r.Scope(reqctx.UserID())
		}
	} else if username := h.act.Query("username"); username != "" && !h.r.Shared && h.a.UserID != nil {
		userID, err := h.a.UserID(username)
		if err != nil {
			return nil, err
		}
		params["user_id"] = userID
	}
	return activerecord.Search(h.in, h.a.transform, params), nil
}

// allow returns NoPermission unless allowed accepts the caller. A nil allowed,
// or a backend caller, always passes.
func (h handler[Req, Res, T]) allow(item *T, allowed func(*T, uint32) bool) error {
	if allowed == nil || h.act.IsBackend(h.in) || allowed(item, reqctx.UserID()) {
		return nil
	}
	return errors.New(cons.NoPermission)
}
