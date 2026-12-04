package integration

import (
	"net"
	"net/http"
	"testing"
	"time"

	"logrelay/internal/relay"
)

func reserveAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	return address
}

func startRelay(t *testing.T, address string, cfg relay.Config, store *relay.Store) *http.Server {
	t.Helper()
	server := &http.Server{Addr: address, Handler: relay.NewServer(store, cfg).Handler()}
	go server.ListenAndServe()
	client := &http.Client{Timeout: time.Second}
	for range 100 {
		response, err := client.Get("http://" + address + "/healthz")
		if err == nil {
			response.Body.Close()
			return server
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("relay did not start")
	return nil
}
