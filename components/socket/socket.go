package socket

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TechAlkurn/core/config"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/gorilla/websocket"
)

const (
	// writeWait is the time allowed to write a single message to a client.
	writeWait = 10 * time.Second
	// pongWait is how long we wait for any frame (usually a pong) from the client
	// before treating the connection as dead.
	pongWait = 60 * time.Second
	// pingPeriod must be shorter than pongWait. It also keeps proxied
	// connections (nginx proxy_read_timeout defaults to 60s) from looking idle.
	pingPeriod = 30 * time.Second
	// maxMessageSize caps inbound frames; clients only listen on this socket.
	maxMessageSize = 64 * 1024
)

// client wraps a connection with a write lock, since gorilla/websocket allows
// only one concurrent writer per connection.
type client struct {
	conn *websocket.Conn
	mu   sync.Mutex
	// userID is the logged-in user, 0 until the client authenticates.
	userID atomic.Uint32
}

func (cl *client) write(data []byte) error {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	_ = cl.conn.SetWriteDeadline(time.Now().Add(writeWait))
	return cl.conn.WriteMessage(websocket.TextMessage, data)
}

var (
	clientsMu sync.RWMutex
	clients   = make(map[*websocket.Conn]*client)
	// Broadcast reaches every connected client, logged in or not. Use
	// SendToUsers for anything that is not public.
	Broadcast = make(chan map[string]any)
	direct    = make(chan directMessage)
)

// directMessage is a message for the connections of specific users only.
type directMessage struct {
	Users []uint32        `json:"users"`
	Data  json.RawMessage `json:"data"`
}

// SendToUsers delivers message to the authenticated connections of the given
// users, on every instance of the app. Like a send on Broadcast, it needs the
// SocketHandler.Broadcast loop to be running.
func SendToUsers(users []uint32, message map[string]any) {
	users = slices.DeleteFunc(slices.Clone(users), func(id uint32) bool { return id == 0 })
	if len(users) == 0 {
		return
	}
	data, err := json.Marshal(message)
	if err != nil {
		log.Println("WebSocket message marshal error:", err)
		return
	}
	direct <- directMessage{Users: users, Data: data}
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

type SocketHandler interface {
	Handler(c *gin.Context)
	Broadcast()
}

// Authenticator returns the user a token belongs to.
type Authenticator func(token string) (uint32, error)

type socketHandler struct {
	auth Authenticator
}

// NewSocketHandler creates the handler. With an Authenticator, a client can log
// in and then receives what is sent to it with SendToUsers. It logs in with an
// Authorization header on the upgrade request, or (browsers can't set one) by
// sending a frame at any time:
//
//	{"type": "auth", "token": "Bearer ..."}
//
// answered by {"type": "auth", "success": true|false}. An empty or invalid
// token logs the connection out. Clients that never log in still receive
// Broadcast messages.
func NewSocketHandler(auth ...Authenticator) SocketHandler {
	handler := &socketHandler{}
	if len(auth) > 0 {
		handler.auth = auth[0]
	}
	return handler
}

// login sets the client's user from token; a bad token leaves it anonymous.
func (base *socketHandler) login(cl *client, token string) bool {
	var userID uint32
	if token != "" {
		if id, err := base.auth(token); err == nil {
			userID = id
		}
	}
	cl.userID.Store(userID)
	return userID != 0
}

// handleFrame processes an auth frame; any other frame is ignored.
func (base *socketHandler) handleFrame(cl *client, data []byte) {
	if base.auth == nil {
		return
	}
	var frame struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}
	if json.Unmarshal(data, &frame) != nil || frame.Type != "auth" {
		return
	}
	reply, _ := json.Marshal(map[string]any{"type": "auth", "success": base.login(cl, frame.Token)})
	if err := cl.write(reply); err != nil {
		log.Println("WebSocket write error:", err)
	}
}

func addClient(conn *websocket.Conn) *client {
	cl := &client{conn: conn}
	clientsMu.Lock()
	clients[conn] = cl
	clientsMu.Unlock()
	return cl
}

func removeClient(conn *websocket.Conn) {
	clientsMu.Lock()
	delete(clients, conn)
	clientsMu.Unlock()
	_ = conn.Close()
}

func snapshotClients() []*client {
	clientsMu.RLock()
	defer clientsMu.RUnlock()
	list := make([]*client, 0, len(clients))
	for _, cl := range clients {
		list = append(list, cl)
	}
	return list
}

func (base *socketHandler) Handler(c *gin.Context) {
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Println("Error upgrading to WebSocket:", err)
		return
	}

	cl := addClient(conn)
	done := make(chan struct{})
	defer func() {
		close(done)
		removeClient(conn)
	}()

	// Any frame from the client, including the pong reply to our ping, pushes
	// the read deadline forward, so active connections are never cut.
	conn.SetReadLimit(maxMessageSize)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	go pingLoop(conn, done)

	if token := c.GetHeader("Authorization"); token != "" && base.auth != nil {
		base.login(cl, token)
	}
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			logReadError(err)
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
		base.handleFrame(cl, data)
	}
}

// pingLoop sends a ping every pingPeriod until done is closed or a ping fails.
// WriteControl is safe to call concurrently with WriteMessage.
func pingLoop(conn *websocket.Conn, done <-chan struct{}) {
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				// Closing unblocks ReadMessage in Handler, which cleans up.
				_ = conn.Close()
				return
			}
		}
	}
}

// logReadError stays quiet for normal client departures and only logs
// abnormal ones.
func logReadError(err error) {
	if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived) {
		return
	}
	if errors.Is(err, net.ErrClosed) {
		return // closed by us (ping failure or broadcast write failure)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		log.Println("WebSocket client stopped responding to pings:", err)
		return
	}
	if websocket.IsUnexpectedCloseError(err) {
		log.Printf("WebSocket closed unexpectedly: %v", err)
		return
	}
	log.Println("WebSocket Read Error:", err)
}

// Broadcast consumes the Broadcast channel and sends each message to every
// connected client across all instances of the app. It also delivers
// SendToUsers messages to the users they are for.
//
// When Redis is configured (config.InitRedis called and REDIS_ADDR set), each
// message is published to a Redis channel and every instance, this one
// included, delivers it to its own clients. That way a message sent by the
// instance handling a webhook reaches clients connected to any other instance
// behind the load balancer. Without Redis, or if a publish fails, the message
// goes only to this instance's clients.
func (base *socketHandler) Broadcast() {
	rdb := redisClient()
	if rdb != nil {
		startSubscriber(rdb)
	}
	for {
		select {
		case message := <-Broadcast:
			data, err := json.Marshal(message)
			if err != nil {
				log.Println("WebSocket broadcast marshal error:", err)
				continue
			}
			if !publish(rdb, redisChannel(), data) {
				deliverLocal(data)
			}
		case message := <-direct:
			data, err := json.Marshal(message)
			if err != nil {
				log.Println("WebSocket message marshal error:", err)
				continue
			}
			if !publish(rdb, redisDirectChannel(), data) {
				deliverToUsers(message)
			}
		}
	}
}

// publish hands data to every instance through Redis. It returns false when
// the caller must deliver to this instance's clients itself.
func publish(rdb *redis.Client, channel string, data []byte) bool {
	if rdb == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), writeWait)
	defer cancel()
	if err := rdb.Publish(ctx, channel, data).Err(); err != nil {
		log.Println("WebSocket redis publish failed, delivering to local clients only:", err)
		return false
	}
	return true // delivered locally by the subscriber
}

// redisClient returns the shared Redis client, or nil when Redis isn't set up.
// config.Redis is created even with an empty REDIS_ADDR (go-redis then dials
// localhost:6379), so the env var decides whether Redis is meant to be used.
func redisClient() *redis.Client {
	if config.Redis == nil || os.Getenv("REDIS_ADDR") == "" {
		return nil
	}
	return config.Redis
}

// redisChannel is the pub/sub channel for broadcasts. It is namespaced per app
// so apps sharing one Redis server don't receive each other's messages.
// SOCKET_REDIS_CHANNEL overrides it; otherwise it is derived from DB_NAME,
// falling back to SITE_NAME.
func redisChannel() string {
	if ch := os.Getenv("SOCKET_REDIS_CHANNEL"); ch != "" {
		return ch
	}
	name := os.Getenv("DB_NAME")
	if name == "" {
		name = os.Getenv("SITE_NAME")
	}
	return "core:socket:broadcast:" + name
}

// redisDirectChannel carries SendToUsers messages. It is separate so an
// instance still running an older version, which sends everything on the main
// channel to everyone, never sees them.
func redisDirectChannel() string {
	return redisChannel() + ":direct"
}

var subscribeOnce sync.Once

// startSubscriber delivers messages from the Redis channel to this instance's
// clients. It runs once per process, even if Broadcast is started twice, so
// clients never get duplicates. go-redis reconnects the subscription on its
// own; messages published while it is disconnected are not replayed.
func startSubscriber(rdb *redis.Client) {
	subscribeOnce.Do(func() {
		channel, directChannel := redisChannel(), redisDirectChannel()
		ctx, cancel := context.WithTimeout(context.Background(), writeWait)
		if err := rdb.Ping(ctx).Err(); err != nil {
			log.Printf("WebSocket redis unreachable at startup (%v); will keep retrying on %q", err, channel)
		}
		cancel()

		pubsub := rdb.Subscribe(context.Background(), channel, directChannel)
		go func() {
			for msg := range pubsub.Channel() {
				if msg.Channel != directChannel {
					deliverLocal([]byte(msg.Payload))
					continue
				}
				var message directMessage
				if err := json.Unmarshal([]byte(msg.Payload), &message); err != nil {
					log.Println("WebSocket redis message error:", err)
					continue
				}
				deliverToUsers(message)
			}
		}()
	})
}

// deliverLocal sends data to the clients connected to this instance.
func deliverLocal(data []byte) {
	deliver(snapshotClients(), data)
}

// deliverToUsers sends a message to its users' connections to this instance.
func deliverToUsers(message directMessage) {
	list := slices.DeleteFunc(snapshotClients(), func(cl *client) bool {
		id := cl.userID.Load()
		return id == 0 || !slices.Contains(message.Users, id)
	})
	deliver(list, message.Data)
}

// deliver writes outside the map lock so one slow client can't block new
// connections from registering.
func deliver(list []*client, data []byte) {
	for _, cl := range list {
		if err := cl.write(data); err != nil {
			log.Println("WebSocket write error:", err)
			removeClient(cl.conn)
		}
	}
}
