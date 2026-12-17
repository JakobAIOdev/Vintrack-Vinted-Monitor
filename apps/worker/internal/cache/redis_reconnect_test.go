package cache

import (
	"bufio"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// TestConcurrentReadOnlyErrorsCoalesceIntoOneReconnect simulates a failover:
// connections opened before the client swap belong to a read-only replica and
// reject writes, connections opened afterwards reach the writable primary.
func TestConcurrentReadOnlyErrorsCoalesceIntoOneReconnect(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var current atomic.Pointer[RedisCache]
	var accepted, readonlyConns atomic.Int64
	acceptDone := make(chan struct{})
	var handlers sync.WaitGroup
	var connsMu sync.Mutex
	var conns []net.Conn
	go func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			cache := current.Load()
			readonly := cache == nil || cache.reconnects.Load() == 0
			if readonly {
				readonlyConns.Add(1)
			}
			connsMu.Lock()
			conns = append(conns, conn)
			connsMu.Unlock()
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				defer conn.Close()
				reader := bufio.NewReader(conn)
				for {
					args, err := readDeadlineTestCommand(reader)
					if err != nil || len(args) == 0 {
						return
					}
					switch strings.ToLower(args[0]) {
					case "hello":
						_, _ = io.WriteString(conn, "-ERR unknown command 'hello'\r\n")
					case "ping":
						_, _ = io.WriteString(conn, "+PONG\r\n")
					case "set":
						if readonly {
							_, _ = io.WriteString(conn, "-READONLY You can't write against a read only replica.\r\n")
						} else {
							_, _ = io.WriteString(conn, "+OK\r\n")
						}
					default:
						_, _ = io.WriteString(conn, "+OK\r\n")
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-acceptDone
		connsMu.Lock()
		for _, conn := range conns {
			conn.Close()
		}
		connsMu.Unlock()
		handlers.Wait()
	})

	cache, err := NewRedisCache(listener.Addr().String(), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	current.Store(cache)
	t.Cleanup(func() { _ = cache.Close() })

	const callers = 32
	errs := make([]error, callers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			errs[index] = cache.SetMonitorHealth(index+1, []byte(`{"ok":true}`))
		}(i)
	}
	close(start)
	wg.Wait()

	for index, err := range errs {
		if err == nil || isReadOnlyErr(err) {
			continue
		}
		t.Fatalf("caller %d got unexpected error: %v", index, err)
	}
	if readonlyConns.Load() == 0 {
		t.Fatal("test did not exercise the read-only replica")
	}
	if swaps := cache.reconnects.Load(); swaps < 1 || swaps > 2 {
		t.Fatalf("client swaps=%d, want 1 or 2 (accepted connections=%d)", swaps, accepted.Load())
	}
	if cache.readonly.Load() {
		t.Fatal("cache still flagged read-only after a successful write on the new client")
	}
}
