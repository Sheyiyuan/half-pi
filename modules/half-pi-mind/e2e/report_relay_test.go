//go:build !windows

package e2e

import (
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type reportRelay struct {
	listener   net.Listener
	mu         sync.Mutex
	upstream   string
	generation uint64
	active     map[net.Conn]net.Conn
	workers    sync.WaitGroup
}

func newReportRelay(t *testing.T, upstream string) *reportRelay {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	relay := &reportRelay{listener: listener, upstream: upstream, active: make(map[net.Conn]net.Conn)}
	relay.workers.Add(1)
	go relay.accept()
	t.Cleanup(func() {
		_ = listener.Close()
		relay.forwardTo("")
		relay.workers.Wait()
	})
	return relay
}

func (relay *reportRelay) wsURL() string {
	return "ws://" + relay.listener.Addr().String() + "/ws"
}

func (relay *reportRelay) forwardTo(upstream string) {
	relay.mu.Lock()
	defer relay.mu.Unlock()
	relay.upstream = upstream
	relay.generation++
	for client, server := range relay.active {
		_ = client.Close()
		_ = server.Close()
	}
}

func (relay *reportRelay) accept() {
	defer relay.workers.Done()
	for {
		client, err := relay.listener.Accept()
		if err != nil {
			return
		}
		relay.workers.Add(1)
		go relay.forward(client)
	}
}

func (relay *reportRelay) forward(client net.Conn) {
	defer relay.workers.Done()
	defer client.Close()
	relay.mu.Lock()
	upstream, generation := relay.upstream, relay.generation
	relay.mu.Unlock()
	if upstream == "" {
		return
	}
	server, err := net.DialTimeout("tcp", upstream, time.Second)
	if err != nil {
		return
	}
	defer server.Close()
	relay.mu.Lock()
	if generation != relay.generation {
		relay.mu.Unlock()
		return
	}
	relay.active[client] = server
	relay.mu.Unlock()
	defer func() {
		relay.mu.Lock()
		delete(relay.active, client)
		relay.mu.Unlock()
	}()
	upstreamClosed := make(chan struct{})
	go func() {
		_, _ = io.Copy(server, client)
		_ = server.Close()
		close(upstreamClosed)
	}()
	_, _ = io.Copy(client, server)
	_ = client.Close()
	<-upstreamClosed
}
