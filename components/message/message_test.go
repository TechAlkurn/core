package message

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TechAlkurn/core/db"
	"github.com/TechAlkurn/core/db/activerecord"
	"github.com/TechAlkurn/core/reqctx"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestFormNumbers(t *testing.T) {
	for value, want := range map[any]uint32{
		float64(7): 7, "7": 7, float64(4000000000): 4000000000,
		float64(1 << 32): 0, float64(-1): 0, "x": 0, nil: 0, true: 0,
	} {
		if got := toID(value); got != want {
			t.Errorf("toID(%v) = %d, want %d", value, got, want)
		}
	}
	if got := toUint(float64(1790000000123)); got != 1790000000123 {
		t.Errorf("toUint lost digits: %d", got)
	}
}

const testDB = "core_message_test"

const schema = `
CREATE TABLE user (id int unsigned PRIMARY KEY, messages int);
CREATE TABLE user_message (message_id int unsigned NOT NULL, identifier varchar(60) NOT NULL, sender_id int unsigned NOT NULL, text text, status enum('Read','UnRead','Deleted','Span','Archived') NOT NULL, notification_id int unsigned, is_system tinyint unsigned, is_updated tinyint unsigned, created_at bigint unsigned NOT NULL, PRIMARY KEY (message_id, created_at));
CREATE TABLE user_message_thread (message_id int unsigned NOT NULL AUTO_INCREMENT PRIMARY KEY, identifier varchar(60) NOT NULL UNIQUE, created_at bigint unsigned NOT NULL, last_message_at bigint unsigned NOT NULL);
CREATE TABLE user_message_recipients (message_id int unsigned NOT NULL, created_at bigint unsigned NOT NULL, recipient_id int unsigned NOT NULL, status enum('Read','UnRead','Deleted') NOT NULL, time int, PRIMARY KEY (message_id, created_at, recipient_id));
CREATE TABLE user_message_attachments (attachment_id int unsigned NOT NULL, message_id int unsigned NOT NULL, created_at bigint unsigned NOT NULL, sender_id int unsigned NOT NULL, PRIMARY KEY (attachment_id, message_id, created_at));
CREATE TABLE user_message_module (message_id int unsigned NOT NULL, item_id int unsigned, module varchar(64), created_at bigint unsigned NOT NULL, updated_at bigint unsigned NOT NULL, PRIMARY KEY (message_id, created_at));
CREATE TABLE user_message_item (message_id int unsigned NOT NULL PRIMARY KEY, item_id int unsigned NOT NULL, module varchar(100) NOT NULL, created_at int unsigned NOT NULL, updated_at int unsigned NOT NULL);
CREATE TABLE user_message_info (message_id int unsigned NOT NULL PRIMARY KEY, sender_id int unsigned NOT NULL, subject varchar(200) NOT NULL, status varchar(40) NOT NULL DEFAULT 'Open', created_at int unsigned NOT NULL, updated_at int unsigned NOT NULL);
CREATE TABLE user_message_group (message_id int unsigned NOT NULL PRIMARY KEY, user_id int unsigned NOT NULL, title varchar(250) NOT NULL, image_id int unsigned, created_at int unsigned NOT NULL, updated_at int unsigned NOT NULL);
CREATE TABLE user_message_group_recipients (message_id int unsigned NOT NULL, recipient_id int unsigned NOT NULL, status tinyint NOT NULL, PRIMARY KEY (message_id, recipient_id));
INSERT INTO user VALUES (1, 0), (2, NULL), (3, 0), (4, 0)`

// openDB creates a database for one test and drops it afterwards. It needs a
// server: MESSAGE_TEST_DSN="root@unix(/path/mysql.sock)/" go test ./components/message
func openDB(t *testing.T) {
	t.Helper()
	dsn := os.Getenv("MESSAGE_TEST_DSN")
	if dsn == "" {
		t.Skip("MESSAGE_TEST_DSN is not set")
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
	for _, statement := range strings.Split(schema, ";\n") {
		if err := conn.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	db.SetConnection(conn)
}

func as(user uint32, fn func()) {
	defer reqctx.Bind(reqctx.Identity{UserID: user}, nil)()
	fn()
}

func post(t *testing.T, s *Service, user uint32, form string) *Message {
	t.Helper()
	item, err := try(s, user, form)
	if err != nil {
		t.Fatalf("user %d, %s: %v", user, form, err)
	}
	return item
}

func try(s *Service, user uint32, form string) (item *Message, err error) {
	as(user, func() { item, err = s.Send(&activerecord.Request{Form: []byte(form)}) })
	return item, err
}

func count(t *testing.T, query string, args ...any) (n int64) {
	t.Helper()
	if err := activerecord.DB().Raw(query, args...).Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestConversation(t *testing.T) {
	openDB(t)
	s := New(Config{})

	first := post(t, s, 1, `{"text":"hi","recipients":[2],"attachments":[5,5],"module":{},"item":{"item_id":9,"module":"Order"},"info":{"subject":"S"},"is_system":1,"notification_id":3}`)
	if first.SenderId != 1 || first.IsSystem != nil || first.NotificationId != nil {
		t.Errorf("client set server fields: %+v", first)
	}
	reply := post(t, s, 2, `{"text":"yo","message_id":`+itoa(first.MessageId)+`}`)
	if reply.MessageId != first.MessageId || reply.CreatedAt <= first.CreatedAt || reply.Identifier != first.Identifier {
		t.Errorf("reply is not in the conversation: %+v", reply)
	}
	for query, want := range map[string]int64{
		"SELECT messages FROM user WHERE id = 1":                                       1,
		"SELECT messages FROM user WHERE id = 2":                                       1,
		"SELECT COUNT(*) FROM user_message_recipients":                                 4,
		"SELECT COUNT(*) FROM user_message_recipients WHERE status = 'UnRead'":         2,
		"SELECT COUNT(*) FROM user_message_attachments":                                1,
		"SELECT COUNT(*) FROM user_message_module WHERE module IS NULL":                1,
		"SELECT COUNT(*) FROM user_message_item WHERE item_id = 9":                     1,
		"SELECT COUNT(*) FROM user_message_info WHERE subject='S' AND status = 'Open'": 1,
	} {
		if got := count(t, query); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}

	// item: null continues the one-to-one conversation; otherwise a new one starts.
	if next := post(t, s, 2, `{"text":"again","recipients":[1],"item":null}`); next.MessageId != first.MessageId {
		t.Error("item: null started a new conversation")
	}
	if other := post(t, s, 2, `{"text":"new","recipients":[1]}`); other.MessageId == first.MessageId {
		t.Error("a message without item joined an old conversation")
	}
}

func TestPermissions(t *testing.T) {
	openDB(t)
	s := New(Config{})
	first := post(t, s, 1, `{"text":"hi","recipients":[2]}`)
	id, at := itoa(first.MessageId), itoa(first.CreatedAt)

	for name, c := range map[string]struct {
		user uint32
		form string
	}{
		"anonymous":            {0, `{"text":"x","recipients":[2]}`},
		"send as someone else": {1, `{"text":"x","sender_id":2,"recipients":[2]}`},
		"outsider":             {3, `{"text":"x","message_id":` + id + `}`},
		"outsider adds self":   {3, `{"text":"x","recipients":[3],"message_id":` + id + `}`},
		"outsider, identifier": {3, `{"text":"x","identifier":"` + first.Identifier + `"}`},
		"edit another's":       {2, `{"text":"x","message_id":` + id + `,"created_at":` + at + `}`},
		"unknown conversation": {1, `{"text":"x","message_id":999}`},
	} {
		if _, err := try(s, c.user, c.form); err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	if n := count(t, "SELECT COUNT(*) FROM user_message"); n != 1 {
		t.Errorf("%d messages after rejected requests, want 1", n)
	}

	edited := post(t, s, 1, `{"text":"fixed","message_id":`+id+`,"created_at":`+at+`}`)
	if *edited.Text != "fixed" || edited.IsUpdated == nil || count(t, "SELECT COUNT(*) FROM user_message WHERE text = 'fixed' AND is_updated = 1") != 1 {
		t.Errorf("edit not saved: %+v", edited)
	}

	// The same edit named in the URL must not add a message.
	as(1, func() {
		item, err := s.Send(&activerecord.Request{Query: "message_id=" + id + "&created_at=" + at, Form: []byte(`{"text":"by url"}`)})
		if err != nil || item.CreatedAt != first.CreatedAt {
			t.Errorf("edit by URL: %+v, %v", item, err)
		}
	})
	if count(t, "SELECT COUNT(*) FROM user_message") != 1 || count(t, "SELECT COUNT(*) FROM user_message WHERE text = 'by url'") != 1 {
		t.Error("edit by URL did not update the message")
	}

	admin := New(Config{CanPost: func(sender uint32, members []uint32) bool {
		slices.Sort(members)
		return sender == 4 && slices.Equal(members, []uint32{1, 2})
	}})
	post(t, admin, 4, `{"text":"admin","message_id":`+id+`}`)
}

func TestGroupKeepsCreator(t *testing.T) {
	openDB(t)
	s := New(Config{NoUnreadCounter: true})
	first := post(t, s, 1, `{"text":"hi","recipients":[2,3],"group":{"title":"A","user_id":3,"image_id":0}}`)
	post(t, s, 2, `{"text":"x","message_id":`+itoa(first.MessageId)+`,"group":{"title":"B"}}`)
	if count(t, "SELECT COUNT(*) FROM user_message_group WHERE user_id = 1 AND title = 'B' AND image_id IS NULL") != 1 {
		t.Error("group not saved as expected")
	}
	if n := count(t, "SELECT COUNT(*) FROM user_message_group_recipients"); n != 3 {
		t.Errorf("%d group members, want 3", n)
	}
	if n := count(t, "SELECT COALESCE(SUM(messages), 0) FROM user"); n != 0 {
		t.Error("NoUnreadCounter was ignored")
	}
}

func TestSendSystem(t *testing.T) {
	openDB(t)
	type update struct {
		user    uint32
		members []uint32
	}
	updates := make(chan update, 1)
	s := New(Config{OnSaved: func(item *Message, members []uint32) {
		slices.Sort(members)
		updates <- update{reqctx.UserID(), members}
		panic("must not stop the process")
	}})
	var item *Message
	var err error
	as(4, func() {
		item, err = s.SendSystem(&activerecord.Request{Form: []byte(
			`{"text":"hi","sender_id":1,"recipients":[2],"message_id":999,"notification_id":1000001,"is_system":1}`)})
	})
	if err != nil {
		t.Fatal(err)
	}
	if item.IsSystem == nil || item.NotificationId == nil || *item.NotificationId != 1000001 {
		t.Errorf("server fields not saved: %+v", item)
	}
	select {
	case got := <-updates:
		if got.user != 4 || !slices.Equal(got.members, []uint32{1, 2}) {
			t.Errorf("OnSaved got %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OnSaved did not run")
	}
}

func TestConcurrentMessagesAndMissingBackfill(t *testing.T) {
	openDB(t)
	s := New(Config{})
	first := post(t, s, 1, `{"text":"hi","recipients":[2]}`)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := try(s, 1, `{"text":"x","message_id":`+itoa(first.MessageId)+`}`); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := count(t, "SELECT COUNT(*) FROM user_message"); n != 21 {
		t.Errorf("%d messages, want 21", n)
	}

	// The next thread id is already used by a conversation without a thread.
	activerecord.Exec("INSERT INTO user_message (message_id, identifier, sender_id, status, created_at) VALUES (?, 'old', 3, 'Read', 1)", first.MessageId+1)
	if _, err := try(s, 1, `{"text":"x","recipients":[2]}`); err == nil || !strings.Contains(err.Error(), "not backfilled") {
		t.Errorf("new conversation took over an old id: %v", err)
	}
}

func itoa[T uint32 | uint64](n T) string { return strconv.FormatUint(uint64(n), 10) }
