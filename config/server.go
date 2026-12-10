package config

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	readHeaderTimeout = 10 * time.Second // slowloris guard
	readTimeout       = 5 * time.Minute  // whole request incl. body (uploads)
	writeTimeout      = 6 * time.Minute  // default when no handler budget is given
	idleTimeout       = 5 * time.Minute  // keep-alive
	writeGrace        = 10 * time.Second // room for a timeout middleware to write its error
)

// HttpServer builds the REST server with timeouts set. d is the per-request
// handler budget (e.g. the timeout middleware's); WriteTimeout is d plus a
// grace period, so the middleware's own timeout response can still be written
// instead of the connection being cut. d <= 0 uses the writeTimeout default.
func HttpServer(port string, r *gin.Engine, d time.Duration) *http.Server {
	wt := writeTimeout
	if d > 0 {
		wt = d + writeGrace
	}
	return &http.Server{
		Addr:              ":" + port,
		Handler:           r,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      wt,
		IdleTimeout:       idleTimeout,
	}
}

type serverList struct {
	Ports []string
}

func (srv *serverList) Populate() {
	srv.Ports = []string{"8001", "8002", "8003", "8004", "8005"}
}

func (srv *serverList) Pop() string {
	port := srv.Ports[0]
	srv.Ports = srv.Ports[1:]
	return port
}

func (srv *serverList) makeServers(wg *sync.WaitGroup) {
	defer wg.Done()
	port := srv.Pop()
	r := http.NewServeMux()
	r.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "server %s!", port)
	})
	server := &http.Server{
		Addr:    ":" + port,
		Handler: r,
	}
	// Log the start of the server and the port it's running on.

	// Log.Infof("Hello from frontend %s server!", port)
	// Start the server. If it fails to start, log the error and return it.
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		Log.Fatalf("Failed to serve: %v", err)
	}
}

func InitServers() {
	var srv serverList
	srv.Populate()

	// Wait Group
	var wg sync.WaitGroup
	wg.Add(len(srv.Ports))
	defer wg.Wait()

	// Log.Info(" Init Servers! ")
	for range srv.Ports {
		go srv.makeServers(&wg)
	}
}
