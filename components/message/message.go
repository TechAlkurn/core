// Package message saves chat messages and their conversations. It is shared by
// every app that has the user_message tables; thread.sql holds the one table
// older apps may not have yet.
//
// The package does not know the app's users, so the app supplies its permission
// rules and its live update once:
//
//	var messages = message.New(message.Config{
//		Authorize: helpers.AuthorizeMessageActor,
//		CanPost:   canPost, // staff of a member, admins, ...
//		OnSaved: func(item *message.Message, members []uint32) {
//			socket.SendToUsers(members, map[string]any{"type": "message", "data": item})
//		},
//	})
//
//	item, err := messages.Send(in)       // in *gen.Request, from a user
//	item, err := messages.SendSystem(in) // written by the server itself
//
// The form fields are: text, message_id or identifier (an existing
// conversation), created_at (with message_id: edit that message), sender_id,
// staff_id, recipients, attachments, and the objects module, item, info, group.
// message_id and created_at may also come from the URL query.
package message

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"slices"

	"github.com/TechAlkurn/core/action"
	"github.com/TechAlkurn/core/config"
	"github.com/TechAlkurn/core/cons"
	"github.com/TechAlkurn/core/db/activerecord"
	"github.com/TechAlkurn/core/lib"
	"github.com/TechAlkurn/core/reqctx"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Config holds what differs between apps. Every field is optional; without the
// permission functions the strictest rule applies.
type Config struct {
	// Authorize returns the user a request may send as when it names senderId
	// (0 when it names nobody). Default: only the logged-in user.
	Authorize func(senderId uint32) (uint32, error)

	// CanPost reports whether a sender who is not in the conversation may still
	// post in it. Default: no.
	CanPost func(senderId uint32, members []uint32) bool

	// OnSaved runs in the background after a message is committed, for live
	// updates. members are the users in the conversation, sender included. It
	// keeps the request's user and language, and a panic in it is logged.
	OnSaved func(item *Message, members []uint32)

	// NoUnreadCounter is for apps whose user table has no messages column.
	NoUnreadCounter bool
}

// Service saves messages. It is safe for concurrent use.
type Service struct{ cfg Config }

// New creates a Service.
func New(cfg Config) *Service { return &Service{cfg: cfg} }

// Send saves a message from a user request. The sender must be allowed by
// Config.Authorize and belong to the conversation they post in.
func (s *Service) Send(in activerecord.Payload) (*Message, error) {
	return s.send(in, false)
}

// SendSystem saves a message the server writes on a user's behalf, without
// permission checks. Never pass it a payload that came from a client.
func (s *Service) SendSystem(in activerecord.Payload) (*Message, error) {
	return s.send(in, true)
}

func (s *Service) send(in activerecord.Payload, trusted bool) (*Message, error) {
	d := newDraft(s.cfg, in, trusted)
	if err := d.authorizeSender(); err != nil {
		return nil, err
	}
	var item *Message
	// READ COMMITTED because messages sent at the same time update the same thread
	// and user rows. Under REPEATABLE READ, MariaDB 11.6+ fails all but one with
	// error 1020, "Record has changed since last read".
	err := activerecord.DB().Transaction(func(tx *gorm.DB) (err error) {
		d.tx = tx
		if item, err = d.saveMessage(); err != nil {
			return err
		}
		for _, save := range []func() error{
			d.saveModule, d.saveRecipients, d.saveInfo, d.saveGroup, d.saveItem, d.saveAttachments,
		} {
			if err = save(); err != nil {
				return err
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	// After the commit, so nobody is told about a message that isn't saved.
	if s.cfg.OnSaved != nil {
		saved := *item
		reqctx.Go(func() { s.notify(&saved) })
	}
	return item, nil
}

// notify runs in its own goroutine, where an unrecovered panic would stop the
// whole server. The message is already saved; only the live update is lost.
func (s *Service) notify(item *Message) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("message %d: live update failed: %v\n%s", item.MessageId, r, debug.Stack())
		}
	}()
	members, err := members(activerecord.DB(), item.MessageId)
	if err != nil {
		log.Printf("message %d: live update failed: %v", item.MessageId, err)
		return
	}
	s.cfg.OnSaved(item, members)
}

// draft is one message being saved.
type draft struct {
	cfg        Config
	form       map[string]any
	senderId   uint32
	messageId  uint32
	createdAt  uint64
	recipients []uint32
	trusted    bool
	tx         *gorm.DB
}

func newDraft(cfg Config, in activerecord.Payload, trusted bool) *draft {
	form := lib.ToMapped(in.GetForm())
	if form == nil {
		form = map[string]any{}
	}
	d := &draft{cfg: cfg, form: form, trusted: trusted}
	// The conversation, and with created_at an existing message to edit, may be
	// named in the form or in the URL; the form wins.
	query := action.HttpRequest(in)
	d.messageId = toID(form["message_id"])
	if d.messageId == 0 {
		d.messageId = lib.ToUint32(query.Query("message_id"))
	}
	d.createdAt = toUint(form["created_at"])
	if d.createdAt == 0 {
		d.createdAt = lib.ToUint64(query.Query("created_at"))
	}
	d.senderId = toID(form["sender_id"])
	return d
}

func (d *draft) authorizeSender() error {
	login := reqctx.UserID()
	switch {
	case d.trusted:
		if d.senderId == 0 {
			d.senderId = login
		}
	case d.cfg.Authorize != nil:
		senderId, err := d.cfg.Authorize(d.senderId)
		if err != nil {
			return err
		}
		d.senderId = senderId
	case d.senderId != 0 && d.senderId != login:
		return errors.New(cons.NoPermission)
	default:
		d.senderId = login
	}
	if d.senderId == 0 {
		return errors.New(cons.NoPermission)
	}
	return nil
}

// saveMessage edits the message named by created_at, or appends a new one to
// the conversation (creating the conversation when there is none yet).
func (d *draft) saveMessage() (*Message, error) {
	config.Log.Printf("messageId: %v\n", d.messageId)
	config.Log.Printf("createdAt: %v\n", d.createdAt)

	if d.messageId > 0 && d.createdAt > 0 {
		return d.updateMessage()
	}
	conversation, err := d.findConversation()
	if err != nil {
		return nil, err
	}
	recipients := append(toIDs(d.form["recipients"]), d.senderId, toID(d.form["staff_id"]))
	if conversation != nil {
		members, err := members(d.tx, conversation.MessageId)
		if err != nil {
			return nil, err
		}
		if err := d.authorizeMember(members); err != nil {
			return nil, err
		}
		recipients = append(recipients, members...)
	}
	recipients = slices.DeleteFunc(recipients, func(id uint32) bool { return id == 0 })
	slices.Sort(recipients)
	d.recipients = slices.Compact(recipients)

	// An explicit `item: null` asks to continue an existing one-to-one
	// conversation between the two users.
	if item, ok := d.form["item"]; conversation == nil && ok && item == nil && len(d.recipients) == 2 {
		if conversation, err = d.findDirect(); err != nil {
			return nil, err
		}
	}

	identifier, err := d.saveThread(conversation)
	if err != nil {
		return nil, err
	}
	item := &Message{
		MessageId:  d.messageId,
		Identifier: identifier,
		SenderId:   d.senderId,
		Status:     cons.USER_MESSAGE_STATUS_READ,
		CreatedAt:  d.createdAt,
	}
	if text, ok := d.form["text"].(string); ok {
		text = lib.FilterContent(text)
		item.Text = &text
	}
	if d.trusted { // only the server may set these
		if id := toID(d.form["notification_id"]); id != 0 {
			item.NotificationId = &id
		}
		if system := uint8(toUint(d.form["is_system"])); system != 0 {
			item.IsSystem = &system
		}
	}
	return item, d.tx.Create(item).Error
}

// updateMessage edits the sender's own message (message_id, created_at).
func (d *draft) updateMessage() (*Message, error) {
	item, err := d.firstMessage("message_id = ? AND created_at = ?", d.messageId, d.createdAt)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, errors.New(cons.NoMessage)
	}
	if item.SenderId != d.senderId {
		return nil, errors.New(cons.NoPermission)
	}
	if text, _ := d.form["text"].(string); text != "" {
		text = lib.FilterContent(text)
		if err := d.tx.Exec(cons.QUERY_MESSAGE_UPDATE, text, 1, d.messageId, d.createdAt).Error; err != nil {
			return nil, err
		}
		updated := uint8(1)
		item.Text, item.IsUpdated = &text, &updated
	}
	return item, nil
}

// findConversation looks up the conversation the request names by message_id
// or identifier. It returns nil when the request starts a new one.
func (d *draft) findConversation() (*Message, error) {
	if d.messageId > 0 {
		item, err := d.firstMessage("message_id = ?", d.messageId)
		if err != nil || item != nil {
			return item, err
		}
		if !d.trusted {
			return nil, errors.New(cons.NoMessage)
		}
		return nil, nil // the notification's old conversation is gone: start a new one
	}
	if identifier, _ := d.form["identifier"].(string); identifier != "" {
		return d.firstMessage("identifier = ?", identifier)
	}
	return nil, nil
}

// findDirect returns the latest conversation held by exactly the two
// recipients, nil when there is none.
func (d *draft) findDirect() (*Message, error) {
	var messageId uint32
	err := d.tx.Raw(`
		SELECT a.message_id
		FROM user_message_recipients a
		WHERE a.recipient_id = ?
		  AND EXISTS (
			SELECT 1 FROM user_message_recipients b
			WHERE b.message_id = a.message_id AND b.recipient_id = ?
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_message_recipients c
			WHERE c.message_id = a.message_id AND c.recipient_id NOT IN ?
		  )
		ORDER BY a.created_at DESC
		LIMIT 1`, d.recipients[0], d.recipients[1], d.recipients).Scan(&messageId).Error
	if err != nil || messageId == 0 {
		return nil, err
	}
	return d.firstMessage("message_id = ?", messageId)
}

// firstMessage returns the oldest matching message, nil when none does.
func (d *draft) firstMessage(query string, args ...any) (*Message, error) {
	var item Message
	err := d.tx.Where(query, args...).Order("created_at").Take(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

// authorizeMember checks the sender may post in an existing conversation. The
// members must come from the database, never from the request.
func (d *draft) authorizeMember(members []uint32) error {
	if d.trusted || slices.Contains(members, d.senderId) {
		return nil
	}
	if d.cfg.CanPost != nil && d.cfg.CanPost(d.senderId, members) {
		return nil
	}
	return errors.New(cons.NoPermission)
}

// saveThread creates the thread row of a new conversation, or moves
// last_message_at forward for an existing one. It sets messageId and createdAt
// and returns the conversation's identifier.
func (d *draft) saveThread(conversation *Message) (string, error) {
	now := uint64(lib.Microtime())
	if conversation != nil {
		d.messageId = conversation.MessageId
		// Upsert, so a conversation missed by the backfill gets its row here.
		// The row stays locked until commit, and created_at always moves forward:
		// it is part of the message's key, so two can't share a millisecond.
		err := d.tx.Exec("INSERT INTO `user_message_thread` (`message_id`, `identifier`, `created_at`, `last_message_at`) VALUES (?, ?, ?, ?)"+
			" ON DUPLICATE KEY UPDATE `last_message_at` = GREATEST(`last_message_at` + 1, VALUES(`last_message_at`))",
			conversation.MessageId, conversation.Identifier, conversation.CreatedAt, now).Error
		if err != nil {
			return "", err
		}
		var row thread
		if err := d.tx.Where("message_id = ?", d.messageId).Take(&row).Error; err != nil {
			return "", fmt.Errorf("user_message_thread row of conversation %d: %w", d.messageId, err)
		}
		d.createdAt = row.LastMessageAt
		return conversation.Identifier, nil
	}

	identifier, _ := d.form["identifier"].(string)
	if identifier == "" {
		identifier = lib.GenerateRandomKey(8)
	}
	row := &thread{Identifier: identifier, CreatedAt: now, LastMessageAt: now}
	if err := d.tx.Create(row).Error; err != nil {
		return "", err
	}
	// If user_message_thread was not backfilled its ids restart at 1, and this
	// message would land in someone else's conversation.
	existing, err := d.firstMessage("message_id = ?", row.MessageId)
	if err != nil {
		return "", err
	}
	if existing != nil {
		return "", fmt.Errorf("user_message_thread is not backfilled: new id %d already belongs to a conversation", row.MessageId)
	}
	d.messageId, d.createdAt = row.MessageId, now
	return identifier, nil
}

func (d *draft) saveRecipients() error {
	if len(d.recipients) == 0 {
		return nil // edit: nobody new to notify
	}
	rows := make([]recipient, 0, len(d.recipients))
	for _, id := range d.recipients {
		status := cons.USER_MESSAGE_STATUS_UNREAD
		if id == d.senderId {
			status = cons.USER_MESSAGE_STATUS_READ
		}
		rows = append(rows, recipient{MessageId: d.messageId, CreatedAt: d.createdAt, RecipientId: id, Status: status})
	}
	if err := d.tx.Create(&rows).Error; err != nil {
		return err
	}
	if d.cfg.NoUnreadCounter {
		return nil
	}
	return d.tx.Exec("UPDATE `user` SET `messages` = COALESCE(`messages`, 0) + 1 WHERE `id` IN ? AND `id` <> ?",
		d.recipients, d.senderId).Error
}

func (d *draft) saveAttachments() error {
	for _, id := range lib.ArrayUnique(toIDs(d.form["attachments"])) {
		// An edit may send attachments the message already has.
		err := d.tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&attachment{
			AttachmentId: id, MessageId: d.messageId, CreatedAt: d.createdAt, SenderId: d.senderId,
		}).Error
		if err != nil {
			return err
		}
	}
	return nil
}

// saveModule stores what this one message is about.
func (d *draft) saveModule() error {
	fields, ok := d.form["module"].(map[string]any)
	if !ok {
		return nil
	}
	values := pick(fields, "item_id", "module")
	return upsert(d.tx, &module{MessageId: d.messageId, CreatedAt: d.createdAt}, values,
		"message_id = ? AND created_at = ?", d.messageId, d.createdAt)
}

// saveItem stores the record the whole conversation is about.
func (d *draft) saveItem() error {
	fields, ok := d.form["item"].(map[string]any)
	if !ok {
		return nil
	}
	values := pick(fields, "item_id", "module")
	for key, zero := range map[string]any{"item_id": 0, "module": ""} {
		if value, ok := values[key]; ok && value == nil {
			values[key] = zero // NOT NULL columns
		}
	}
	return upsert(d.tx, &item{MessageId: d.messageId}, values, "message_id = ?", d.messageId)
}

func (d *draft) saveInfo() error {
	fields, ok := d.form["info"].(map[string]any)
	if !ok {
		return nil
	}
	values := pick(fields, "subject", "status")
	for key, value := range values {
		if value == nil || (key == "status" && value == "") {
			delete(values, key)
		}
	}
	values["sender_id"] = d.senderId
	return upsert(d.tx, &info{MessageId: d.messageId, Status: statusOpen}, values, "message_id = ?", d.messageId)
}

func (d *draft) saveGroup() error {
	fields, ok := d.form["group"].(map[string]any)
	if !ok {
		return nil
	}
	values := pick(fields, "title")
	if values["title"] == nil {
		delete(values, "title")
	}
	if id := toID(fields["image_id"]); id != 0 {
		values["image_id"] = id
	}
	// UserId is the creator: set once, never changed.
	row := &group{MessageId: d.messageId, UserId: d.senderId}
	if err := upsert(d.tx, row, values, "message_id = ?", d.messageId); err != nil {
		return err
	}
	for _, id := range d.recipients {
		err := d.tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&groupRecipient{
			MessageId: d.messageId, RecipientId: id, Status: 1, // active
		}).Error
		if err != nil {
			return err
		}
	}
	return nil
}

// members returns everyone in a conversation: past recipients plus the members
// of its group.
func members(db *gorm.DB, messageId uint32) (ids []uint32, err error) {
	err = db.Raw("SELECT recipient_id FROM user_message_recipients WHERE message_id = ?"+
		" UNION SELECT recipient_id FROM user_message_group_recipients WHERE message_id = ?",
		messageId, messageId).Scan(&ids).Error
	return ids, err
}

// upsert creates row when nothing matches the condition, then writes values.
func upsert[T any](tx *gorm.DB, row *T, values map[string]any, query string, args ...any) error {
	var count int64
	if err := tx.Model(new(T)).Where(query, args...).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		if err := tx.Create(row).Error; err != nil {
			return err
		}
	}
	if len(values) == 0 {
		return nil
	}
	return tx.Model(new(T)).Where(query, args...).Updates(values).Error
}
