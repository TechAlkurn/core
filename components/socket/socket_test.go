package socket

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func TestSendToUsersReachesOnlyThoseUsers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewSocketHandler(func(token string) (uint32, error) {
		switch token {
		case "Bearer ann":
			return 10, nil
		case "Bearer bob":
			return 11, nil
		}
		return 0, errors.New("bad token")
	})
	go handler.Broadcast()
	engine := gin.New()
	engine.GET("/ws", handler.Handler)
	engine.GET("/legacy", NewSocketHandler().Handler) // no Authenticator
	server := httptest.NewServer(engine)
	defer server.Close()

	dial := func(path string, header http.Header) *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+path, header)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	read := func(conn *websocket.Conn) map[string]any {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var message map[string]any
		if err := json.Unmarshal(data, &message); err != nil {
			t.Fatal(err)
		}
		return message
	}
	login := func(conn *websocket.Conn, token string, want bool) {
		t.Helper()
		_ = conn.WriteJSON(map[string]any{"type": "auth", "token": token})
		if got := read(conn); got["type"] != "auth" || got["success"] != want {
			t.Fatalf("login(%q) = %v, want success=%v", token, got, want)
		}
	}

	ann, bob, anonymous := dial("/ws", nil), dial("/ws", nil), dial("/ws", nil)
	header := dial("/ws", http.Header{"Authorization": {"Bearer ann"}})
	legacy := dial("/legacy", http.Header{"Authorization": {"Bearer ann"}})
	login(ann, "Bearer ann", true)
	login(bob, "Bearer bob", true)
	login(anonymous, "Bearer nobody", false)
	login(header, "Bearer ann", true)
	_ = legacy.WriteJSON(map[string]any{"type": "auth", "token": "Bearer ann"})

	SendToUsers([]uint32{0}, map[string]any{"type": "nobody"})
	SendToUsers([]uint32{0, 10}, map[string]any{"type": "private"})
	Broadcast <- map[string]any{"type": "public"}
	for name, c := range map[string]struct {
		conn *websocket.Conn
		want []string
	}{
		"ann": {ann, []string{"private", "public"}}, "ann by header": {header, []string{"private", "public"}},
		"bob": {bob, []string{"public"}}, "anonymous": {anonymous, []string{"public"}}, "legacy": {legacy, []string{"public"}},
	} {
		for _, want := range c.want {
			if got := read(c.conn)["type"]; got != want {
				t.Errorf("%s got %v, want %v", name, got, want)
			}
		}
	}

	login(ann, "", false) // logout
	SendToUsers([]uint32{10}, map[string]any{"type": "after logout"})
	Broadcast <- map[string]any{"type": "public"}
	if got := read(ann)["type"]; got != "public" {
		t.Errorf("logged-out client got %v", got)
	}
}
