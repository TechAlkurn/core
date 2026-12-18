package notification

import (
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TechAlkurn/core/cons"
	"github.com/TechAlkurn/core/db"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

const testDB = "core_notification_test"

// keyColumn is `id` in most apps and `message_id` in older ones.
func schema(keyColumn string) string {
	return `
CREATE TABLE user (id int unsigned PRIMARY KEY, email varchar(255));
CREATE TABLE user_setting (user_id int unsigned NOT NULL, ` + "`key`" + ` varchar(64) NOT NULL, value varchar(255), PRIMARY KEY (user_id, ` + "`key`" + `));
CREATE TABLE user_fcm_token (id int unsigned AUTO_INCREMENT PRIMARY KEY, user_id int unsigned NOT NULL, token varchar(255));
CREATE TABLE core_mail_template (id int unsigned AUTO_INCREMENT PRIMARY KEY, ` + "`key`" + ` varchar(100) NOT NULL);
CREATE TABLE core_notification_action (id int unsigned AUTO_INCREMENT PRIMARY KEY, name varchar(255), action varchar(255) NOT NULL, sender_format text, receiver_format text, message_format text, sender_url varchar(255), receiver_url varchar(255), is_admin tinyint, is_mail tinyint, is_setting tinyint, is_fcm tinyint, is_trigger tinyint, is_message tinyint, is_sms tinyint, is_receiver tinyint, status tinyint);
CREATE TABLE core_notification (` + keyColumn + ` int unsigned AUTO_INCREMENT PRIMARY KEY, action_id int unsigned, item_id int unsigned, module varchar(64) NOT NULL, sender_id int unsigned NOT NULL, text text, ip varchar(30), status enum('Read','UnRead') NOT NULL DEFAULT 'Read', created_at int unsigned NOT NULL);
CREATE TABLE core_notification_recipients (message_id int unsigned NOT NULL, recipient_id int unsigned NOT NULL, status enum('Read','UnRead') NOT NULL DEFAULT 'UnRead', PRIMARY KEY (message_id, recipient_id));
INSERT INTO user VALUES (1, 'one@example.test'), (2, 'admin@example.test'), (3, 'three@example.test'), (4, NULL);
INSERT INTO core_mail_template (` + "`key`" + `) VALUES ('order-placed'), ('order-placed-recipient');
INSERT INTO core_notification_action (name, action, receiver_format, message_format, is_mail, is_trigger, is_message, status) VALUES ('Order placed', 'order-placed', 'Order {title} placed', 'Order {title}', 1, 1, 1, 1), ('Off', 'switched-off', NULL, NULL, 1, 0, 0, 0);
INSERT INTO core_notification_action (name, action, is_mail, is_setting, status) VALUES ('Opt in', 'opt-in', 1, 1, 1);
INSERT INTO core_notification_action (name, action, is_mail, is_receiver, status) VALUES ('Others', 'others-only', 1, 2, 1)`
}

// openDB creates a database for one test and drops it afterwards. It needs a
// server: NOTIFICATION_TEST_DSN="root@unix(/path/mysql.sock)/" go test ./components/notification
func openDB(t *testing.T, keyColumn string) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("NOTIFICATION_TEST_DSN")
	if dsn == "" {
		t.Skip("NOTIFICATION_TEST_DSN is not set")
	}
	open := func(dsn string) *gorm.DB {
		conn, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if pool, err := conn.DB(); err == nil {
				pool.Close()
			}
		})
		return conn
	}
	server := open(dsn)
	// No IF NOT EXISTS: never touch a database this test did not create.
	if err := server.Exec("CREATE DATABASE " + testDB).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Exec("DROP DATABASE " + testDB) })
	conn := open(strings.TrimSuffix(dsn, "/") + "/" + testDB)
	for _, statement := range strings.Split(schema(keyColumn), ";\n") {
		if err := conn.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	db.SetConnection(conn)
	return conn
}

type sent struct {
	mu        sync.Mutex
	mails     []string // key + " " + to + " " + recipient_name
	messages  []map[string]any
	broadcast [][]uint32
}

func (r *sent) config() Config {
	return Config{
		User: func(id uint32) (Recipient, error) {
			var rec Recipient
			err := db.Connection().Table("user").Select("email").Where("id = ?", id).Take(&rec).Error
			rec.Name = map[uint32]string{1: "One", 2: "Admin", 3: "Three"}[id]
			return rec, err
		},
		Mail: func(key, to string, data map[string]any) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.mails = append(r.mails, key+" "+to+" "+data["recipient_name"].(string))
			return nil
		},
		Message: func(params map[string]any) (uint32, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.messages = append(r.messages, params)
			return 0, nil
		},
		Broadcast: func(users []uint32, _ map[string]any) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.broadcast = append(r.broadcast, users)
		},
		Push: func(uint32, string, string, map[string]any) {},
	}
}

func recipients(t *testing.T, conn *gorm.DB) map[uint32]string {
	t.Helper()
	var rows []recipientRow
	if err := conn.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	out := map[uint32]string{}
	for _, r := range rows {
		out[r.RecipientId] = r.Status
	}
	return out
}

func TestHandleSendsToEveryRecipient(t *testing.T) {
	for _, keyColumn := range []string{"id", "message_id"} {
		t.Run(keyColumn, func(t *testing.T) {
			conn := openDB(t, keyColumn)
			var got sent
			s := New(got.config())
			mailer := map[string]any{"title": "#7"}
			err := s.Handle(&Event{
				Id:         7,
				Action:     "order-placed",
				SenderId:   1,
				Recipients: []uint32{3, 3, 4},
				IsAdmin:    true,
				Config:     map[string]map[string]any{"model": {"module": "Order", "id": 7}, "mailer": mailer},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(mailer) != 1 {
				t.Errorf("the caller's mailer map was changed: %v", mailer)
			}

			var n notificationColumns
			if err := conn.Table("core_notification").Take(&n).Error; err != nil {
				t.Fatal(err)
			}
			if n.ItemId != 7 || n.Module != "Order" || n.SenderId != 1 || n.ActionId != 1 {
				t.Errorf("notification row = %+v", n)
			}

			want := map[uint32]string{
				1: cons.CORE_NOTIFICATION_RECIPIENTS_STATUS_READ, // the sender
				2: cons.CORE_NOTIFICATION_RECIPIENTS_STATUS_UNREAD,
				3: cons.CORE_NOTIFICATION_RECIPIENTS_STATUS_UNREAD,
				4: cons.CORE_NOTIFICATION_RECIPIENTS_STATUS_UNREAD,
			}
			if r := recipients(t, conn); !mapsEqual(r, want) {
				t.Errorf("recipients = %v, want %v", r, want)
			}

			// User 4 has no email. Every recipient gets their own name.
			slices.Sort(got.mails)
			wantMails := []string{
				"order-placed one@example.test One",
				"order-placed-recipient admin@example.test Admin",
				"order-placed-recipient three@example.test Three",
			}
			if !slices.Equal(got.mails, wantMails) {
				t.Errorf("mails = %q, want %q", got.mails, wantMails)
			}

			if len(got.messages) != 1 || got.messages[0]["text"] != "Order #7" {
				t.Errorf("messages = %v", got.messages)
			} else if slices.Contains(got.messages[0]["recipients"].([]uint32), 2) {
				t.Errorf("message went to the admin though the action has is_admin 0: %v", got.messages[0]["recipients"])
			}
			if len(got.broadcast) != 1 || len(got.broadcast[0]) != 4 {
				t.Errorf("broadcast = %v", got.broadcast)
			}
		})
	}
}

func TestHandleRefuses(t *testing.T) {
	conn := openDB(t, "id")
	var got sent
	s := New(got.config())

	if err := s.Handle(&Event{Action: "switched-off", SenderId: 1}); err == nil || err.Error() != cons.NotificationActionDisabled {
		t.Errorf("disabled action: err = %v", err)
	}
	if err := s.Handle(&Event{Action: "opt-in", SenderId: 1}); err == nil || err.Error() != cons.UserNotificationActionDisabled {
		t.Errorf("sender has not opted in: err = %v", err)
	}
	if err := s.Handle(&Event{Action: "brand-new", SenderId: 1}); err == nil || err.Error() != cons.NotificationKeyNotExist {
		t.Errorf("unknown key: err = %v", err)
	}
	var placeholder Action
	if err := conn.Where("action = ?", "brand-new").Take(&placeholder).Error; err != nil {
		t.Errorf("no placeholder action for an unknown key: %v", err)
	}
	if len(got.mails) != 0 {
		t.Errorf("mails sent: %q", got.mails)
	}
}

func TestHandleReceiverRules(t *testing.T) {
	conn := openDB(t, "id")
	conn.Exec("INSERT INTO user_setting VALUES (1, 'opt-in', 'Yes'), (3, 'stop_notification', 'Yes')")
	var got sent
	s := New(got.config())

	// opt-in: user 1 opted in, user 4 did not; user 3 stopped everything.
	if err := s.Handle(&Event{Action: "opt-in", SenderId: 1, Recipients: []uint32{3, 4}}); err != nil {
		t.Fatal(err)
	}
	if r := recipients(t, conn); len(r) != 1 || r[1] == "" {
		t.Errorf("opt-in recipients = %v, want only user 1", r)
	}

	conn.Exec("DELETE FROM core_notification_recipients")
	// others-only (is_receiver 2): never the sender.
	if err := s.Handle(&Event{Action: "others-only", SenderId: 1, Recipients: []uint32{4}}); err != nil {
		t.Fatal(err)
	}
	if r := recipients(t, conn); len(r) != 1 || r[4] == "" {
		t.Errorf("others-only recipients = %v, want only user 4", r)
	}
}

func TestHandleRecoversPanic(t *testing.T) {
	openDB(t, "id")
	cfg := (&sent{}).config()
	cfg.Mail = func(string, string, map[string]any) error { panic("mailer down") }
	if err := New(cfg).Handle(&Event{Action: "order-placed", SenderId: 1}); err == nil {
		t.Error("a panicking mailer did not return an error")
	}
}

func mapsEqual(a, b map[uint32]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
