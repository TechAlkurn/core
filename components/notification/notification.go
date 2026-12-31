// Package notification sends the notification set up for an action key in
// core_notification_action: it saves a core_notification row with its
// recipients, then mails, messages, pushes (FCM) and broadcasts (socket) it,
// as the action's flags say. It is shared by every app that has the
// core_notification tables.
//
// The package does not know the app's users, mailer or chat, so the app
// supplies them once:
//
//	var Notifications = notification.New(notification.Config{
//		User: func(id uint32) (notification.Recipient, error) { ... },
//		Mail: func(key, to string, data map[string]any) error {
//			_, err := components.NewEmailManager(to, key, data, 0).Mail()
//			return err
//		},
//		Message: func(params map[string]any) (uint32, error) { ... },
//		Broadcast: func(users []uint32, data map[string]any) {
//			socket.SendToUsers(helpers.WithStaff(users), data)
//		},
//	})
//
//	go Notifications.Run(events) // or Notifications.Handle(&event)
package notification

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"runtime/debug"
	"sync"

	"github.com/TechAlkurn/core/components/fcm"
	"github.com/TechAlkurn/core/components/socket"
	"github.com/TechAlkurn/core/config"
	"github.com/TechAlkurn/core/cons"
	"github.com/TechAlkurn/core/db/activerecord"
	"github.com/TechAlkurn/core/lib"
	"gorm.io/gorm"
)

// Event asks for the notification of one action key.
type Event struct {
	// Id is the item the notification is about (core_notification.item_id
	// when Config["model"] has no item_id).
	Id     uint32
	Action string
	// Config["model"] describes the item (module, item_id, user_id, id,
	// message_id); Config["mailer"] holds the template placeholders.
	Config     map[string]map[string]any
	SenderId   uint32
	Recipients []uint32
	// IsAdmin adds Config.AdminId to the recipients.
	IsAdmin bool
}

// SetConfig merges config into e.Config.
func (e *Event) SetConfig(config map[string]map[string]any) {
	if e.Config == nil {
		e.Config = map[string]map[string]any{}
	}
	maps.Copy(e.Config, config)
}

// Recipient is what the mail step needs to know about a user.
type Recipient struct {
	Email string
	Name  string
	Lg    string
}

// Config holds what differs between apps. Every field is optional.
type Config struct {
	// User looks up a recipient for mail. Default: the email in the `user`
	// table, with no name or language.
	User func(id uint32) (Recipient, error)

	// Mail sends the template key to one address. Without it no mail is sent.
	Mail func(key, to string, data map[string]any) error

	// Message posts the action's message_format into the item's conversation
	// and returns the conversation's message_id. params has sender_id,
	// notification_id, recipients, text, is_system, and message_id or item,
	// plus module. Without it no message is posted.
	Message func(params map[string]any) (messageId uint32, err error)

	// Broadcast sends the live (socket) update. Default: socket.SendToUsers.
	Broadcast func(users []uint32, data map[string]any)

	// Push sends a push notification to one user. Default: FCM to every token
	// of the user in user_fcm_token.
	Push func(userId uint32, title, body string, data map[string]any)

	// SMS sends the action's SMS to one user (senderId is the event's sender).
	// Without it no SMS is sent.
	SMS func(userId, senderId uint32, action *Action, data map[string]any)

	// SetMessageId stores the conversation Message started on the item
	// (Event.Config["model"]). Default: UpdateMessageId.
	SetMessageId func(item map[string]any, messageId uint32)

	// ModelItemId takes core_notification.item_id from
	// Event.Config["model"]["item_id"] when it is set. Default: always Event.Id.
	ModelItemId bool

	// AdminId is the user an Event with IsAdmin also goes to. Default:
	// cons.ADMIN_ID.
	AdminId uint32
}

// Service sends notifications. It is safe for concurrent use.
type Service struct {
	cfg Config

	keyOnce   sync.Once
	legacyKey bool // core_notification's key column is message_id
}

// New creates a Service.
func New(cfg Config) *Service {
	if cfg.AdminId == 0 {
		cfg.AdminId = cons.ADMIN_ID
	}
	return &Service{cfg: cfg}
}

// Run handles every event from events until the channel is closed. A failing
// or panicking event is logged and skipped.
func (s *Service) Run(events <-chan Event) {
	for e := range events {
		if err := s.Handle(&e); err != nil {
			log.Printf("notification %q: %v", e.Action, err)
		}
	}
}

// Handle sends the notification for e. The error says why nothing was sent;
// failures of single deliveries (one mail, one push) are logged instead.
func (s *Service) Handle(e *Event) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
			log.Printf("notification %q: panic: %v\n%s", e.Action, r, debug.Stack())
		}
	}()
	return s.handle(e)
}

func (s *Service) handle(e *Event) error {
	key := e.Action
	if key == "" {
		return errors.New(cons.NotificationKeyNotExist)
	}
	action, err := s.findAction(key)
	if err != nil {
		return err
	}
	if action == nil {
		createAction(key)
		return errors.New(cons.NotificationKeyNotExist)
	}
	if action.Status != nil && *action.Status == cons.CORE_NOTIFICATION_ACTION_STATUS_NO {
		return errors.New(cons.NotificationActionDisabled)
	}
	if flag(action.Status) != cons.CORE_NOTIFICATION_ACTION_STATUS_YES || !s.settingAllows(action, e.SenderId) {
		return errors.New(cons.UserNotificationActionDisabled)
	}

	item := e.Config["model"]
	if item == nil {
		item = map[string]any{}
	}
	// A copy: the caller's map is not changed, and every recipient below gets
	// its own copy again.
	mailer := maps.Clone(e.Config["mailer"])
	if mailer == nil {
		mailer = map[string]any{}
	}

	var module string
	if v, ok := item["module"]; ok {
		module = lib.ToString(v)
	}
	itemId := e.Id
	if s.cfg.ModelItemId {
		if id := lib.ToUint32(item["item_id"]); id > 0 {
			itemId = id
		}
	}

	mailer["id"] = e.Id
	mailer["user_id"] = fmt.Sprintf("%d", e.SenderId)
	mailer["module"] = action.Action
	if module != "" {
		mailer["module"] = module
	}
	if v, ok := mailer["item_id"]; !ok || v == "" || v == nil {
		mailer["item_id"] = e.Id
	}
	if u := str(action.SenderUrl); u != "" {
		mailer["sender_url"] = lib.Translate(lib.SiteUrl(u, nil), mailer)
	}
	if u := str(action.ReceiverUrl); u != "" {
		mailer["receiver_url"] = lib.Translate(lib.SiteUrl(u, nil), mailer)
	}
	data, _ := json.Marshal(mailer)
	mailer["text"] = string(data)

	recipients := s.recipients(e, item)

	n, err := s.save(Notification{
		ActionId: action.Id,
		ItemId:   itemId,
		Module:   module,
		SenderId: e.SenderId,
		Text:     string(data),
	})
	if err != nil {
		return err
	}
	// config.Log.Printf("IsMessage: %v\n", flag(action.IsMessage))

	if flag(action.IsMessage) == cons.CORE_NOTIFICATION_ACTION_IS_MESSAGE_YES {
		s.message(n, action, recipients, mailer, item)
	}

	for _, id := range recipients {
		if id == 0 || !s.receiverAllows(action, id, e.SenderId) || stopped(id) {
			continue
		}
		status := cons.CORE_NOTIFICATION_RECIPIENTS_STATUS_UNREAD
		if id == e.SenderId {
			status = cons.CORE_NOTIFICATION_RECIPIENTS_STATUS_READ
		}
		row := recipientRow{MessageId: n.Id, RecipientId: id, Status: status}
		if err := activerecord.DB().Create(&row).Error; err != nil {
			log.Printf("notification %d: recipient %d not saved: %v", n.Id, id, err)
		}
		if flag(action.IsMail) == cons.CORE_NOTIFICATION_ACTION_IS_MAIL_YES {
			s.mail(action, id, e.SenderId, mailer)
		}
		if flag(action.IsSms) == cons.CORE_NOTIFICATION_ACTION_IS_SMS_YES && s.cfg.SMS != nil {
			s.cfg.SMS(id, e.SenderId, action, maps.Clone(mailer))
		}
	}

	if flag(action.IsTrigger) == cons.CORE_NOTIFICATION_ACTION_IS_TRIGGER_YES {
		live := map[string]any{
			"type":       e.Action,
			"item_id":    n.ItemId,
			"sender_id":  e.SenderId,
			"is_trigger": flag(action.IsTrigger),
			"info":       lib.Translate(str(action.ReceiverFormat), mailer),
			"recipients": recipients,
		}
		if v, ok := mailer["receiver_url"]; ok {
			live["receiver_url"] = v
		}
		s.broadcast(recipients, live)
	}

	if flag(action.IsFcm) == cons.CORE_NOTIFICATION_ACTION_IS_FCM_YES {
		body := lib.Translate(str(action.ReceiverFormat), mailer)
		for _, id := range recipients {
			if id != 0 && s.receiverAllows(action, id, e.SenderId) {
				s.push(id, action.Name, body, mailer)
			}
		}
	}
	return nil
}

// recipients is the sender, the item's user, the event's recipients and, for
// IsAdmin, the admin; each once.
func (s *Service) recipients(e *Event, item map[string]any) []uint32 {
	var out []uint32
	if e.SenderId > 0 {
		out = append(out, e.SenderId)
	}
	if v, ok := item["user_id"]; ok {
		out = append(out, lib.ToUint32(v))
	}
	out = append(out, e.Recipients...)
	if e.IsAdmin {
		out = append(out, s.cfg.AdminId)
	}
	return lib.ArrayUnique(out)
}

func (s *Service) findAction(key string) (*Action, error) {
	var action Action
	err := activerecord.DB().Where("`action` = ?", key).First(&action).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &action, nil
}

// createAction adds a placeholder action for an unknown key, so an admin can
// set it up. The placeholder sends nothing (is_mail 0, no formats).
func createAction(key string) {
	err := activerecord.DB().Table(Action{}.TableName()).Create(map[string]any{
		"action":        key,
		"name":          "New Notification of key: " + key,
		"sender_format": "New Notification of key: " + key,
		"is_mail":       0,
		"status":        cons.CORE_NOTIFICATION_ACTION_STATUS_YES,
	}).Error
	if err != nil {
		log.Printf("notification %q: placeholder action not saved: %v", key, err)
	}
}

// save writes the core_notification row and returns it with its id.
func (s *Service) save(n Notification) (*Notification, error) {
	s.keyOnce.Do(func() {
		m := activerecord.DB().Migrator()
		s.legacyKey = !m.HasColumn(notificationRow{}.TableName(), "id") &&
			m.HasColumn(notificationRow{}.TableName(), "message_id")
	})
	cols := notificationColumns{
		ActionId: n.ActionId, ItemId: n.ItemId, Module: n.Module, SenderId: n.SenderId, Text: n.Text,
	}
	if s.legacyKey {
		row := legacyNotificationRow{Cols: cols}
		if err := activerecord.DB().Create(&row).Error; err != nil {
			return nil, err
		}
		n.Id = row.Id
	} else {
		row := notificationRow{Cols: cols}
		if err := activerecord.DB().Create(&row).Error; err != nil {
			return nil, err
		}
		n.Id = row.Id
	}
	return &n, nil
}

// message posts the action's message_format into the item's conversation, and
// stores a new conversation's message_id on the item.
func (s *Service) message(n *Notification, action *Action, recipients []uint32, mailer, item map[string]any) {
	if s.cfg.Message == nil {
		return
	}
	text := config.GetString("default_user_message_text")
	if lib.IsEmpty(text) {
		text = "You are now connected/Here you can send or receive messages"
	}
	if f := str(action.MessageFormat); f != "" {
		text = lib.Translate(f, mailer)
	}
	members := append([]uint32(nil), recipients...)
	if flag(action.IsAdmin) > 0 {
		members = lib.ArrayUnique(append(members, s.cfg.AdminId))
	} else {
		members = lib.Uint32RemoveItemByValue(members, s.cfg.AdminId)
	}
	params := map[string]any{
		"sender_id":       n.SenderId,
		"notification_id": n.Id,
		"recipients":      members,
		"text":            text,
		"is_system":       1,
	}
	messageId := lib.ToUint32(item["message_id"])
	if messageId > 0 {
		params["message_id"] = messageId
	}
	if v, ok := item["module"]; ok {
		params["module"] = map[string]any{"item_id": item["id"], "module": lib.ToString(v)}
	}
	if messageId == 0 {
		params["item"] = map[string]any{"item_id": item["id"], "module": item["module"]}
	}
	id, err := s.cfg.Message(params)
	if err != nil {
		log.Printf("notification %d: message not saved: %v", n.Id, err)
		return
	}
	if id == 0 {
		return
	}
	if s.cfg.SetMessageId != nil {
		s.cfg.SetMessageId(item, id)
		return
	}
	UpdateMessageId(item, id)
}

// UpdateMessageId stores messageId on the row item describes: the table named
// by item["module"], keyed by item["id"] (or by user_id for User/UserProfile).
func UpdateMessageId(item map[string]any, messageId uint32) {
	module := lib.ToString(item["module"])
	if module == "" {
		return
	}
	itemId := item["id"]
	if lib.IsEmpty(itemId) {
		itemId = item["user_id"]
	}
	primary := map[string]any{"id": itemId}
	if module == "User" || module == "UserProfile" {
		module = "UserProfile"
		primary = map[string]any{"user_id": itemId}
	}
	// config.Log.Printf("module: %v\n", module)
	// config.Log.Printf("data: %v\n", map[string]any{"table": module, "fields": map[string]any{"message_id": messageId}, "primary_id": primary})

	_, err := activerecord.UpdateFormDB(map[string]any{
		"table":      module,
		"fields":     map[string]any{"message_id": messageId},
		"primary_id": primary,
	})
	if err != nil {
		log.Printf("notification: message_id of %s not updated: %v", module, err)
	}
}

func (s *Service) mail(action *Action, userId, senderId uint32, mailer map[string]any) {
	if s.cfg.Mail == nil {
		return
	}
	user, err := s.user(userId)
	if err != nil || user.Email == "" {
		return
	}
	key := action.Action
	if userId != senderId {
		key += "-recipient"
	}
	if !templateExists(key) {
		log.Printf("notification: email template %q is not present, unable to send email", key)
		return
	}
	data := maps.Clone(mailer)
	data["username"] = user.Name
	if _, ok := data["recipient_name"]; !ok {
		data["recipient_name"] = user.Name
	}
	if user.Lg != "" {
		data["lg"] = user.Lg
	}
	if err := s.cfg.Mail(key, user.Email, data); err != nil {
		log.Printf("notification: mail %q to user %d: %v", key, userId, err)
	}
}

func (s *Service) user(id uint32) (Recipient, error) {
	if s.cfg.User != nil {
		return s.cfg.User(id)
	}
	var r Recipient
	err := activerecord.DB().Table("user").Select("email").Where("id = ?", id).Take(&r).Error
	return r, err
}

func templateExists(key string) bool {
	var n int64
	activerecord.DB().Table("core_mail_template").Where("`key` = ?", key).Limit(1).Count(&n)
	return n > 0
}

func (s *Service) broadcast(users []uint32, data map[string]any) {
	if s.cfg.Broadcast != nil {
		s.cfg.Broadcast(users, data)
		return
	}
	socket.SendToUsers(users, data)
}

func (s *Service) push(userId uint32, title, body string, data map[string]any) {
	if s.cfg.Push != nil {
		s.cfg.Push(userId, title, body, data)
		return
	}
	var tokens []string
	activerecord.DB().Table("user_fcm_token").Where("user_id = ? AND token <> ''", userId).Pluck("token", &tokens)
	topic, _ := data["topic"].(string)
	for _, token := range tokens {
		cfg := &fcm.ConfigFcm{Title: title, Body: body, Token: token, Topic: topic}
		if err := fcm.NewFcmService(cfg).PushNotifications(); err != nil {
			log.Printf("notification: push to user %d: %v", userId, err)
		}
	}
}
