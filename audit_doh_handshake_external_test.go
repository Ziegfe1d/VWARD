package main

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

func TestAuditDoHSilentTLSHandshake(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	var opened, closed, clientHello atomic.Int64
	var wg sync.WaitGroup
	var sockets sync.Map
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			opened.Add(1)
			sockets.Store(c, true)
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close()
				defer sockets.Delete(c)
				defer closed.Add(1)
				b := make([]byte, 1)
				n, _ := c.Read(b)
				if n != 0 {
					clientHello.Add(1)
					io.Copy(io.Discard, c)
				}
			}()
		}
	}()
	defer func() {
		l.Close()
		<-done
		sockets.Range(func(k, v any) bool { k.(net.Conn).Close(); return true })
		wg.Wait()
	}()
	u, e := upstream.AddressToUpstream("https://"+l.Addr().String()+"/dns-query", &upstream.Options{Timeout: 100 * time.Millisecond, InsecureSkipVerify: true, Logger: slog.New(slog.DiscardHandler)})
	if e != nil {
		t.Fatal(e)
	}
	defer u.Close()
	var reqWG sync.WaitGroup
	var failed atomic.Int64
	for i := 0; i < 10; i++ {
		i := i
		reqWG.Add(1)
		go func() {
			defer reqWG.Done()
			q := new(dns.Msg).SetQuestion(fmt.Sprintf("silent-%d.invalid.", i), dns.TypeA)
			if r, e := u.Exchange(q); e != nil && r == nil {
				failed.Add(1)
			}
		}()
	}
	reqWG.Wait()
	// Stop accepting new sockets and join the accept loop before comparing
	// counters. This closes only the listener, not any accepted TLS connection.
	// Otherwise late Accept can race the equality observation and assertion.
	_ = l.Close()
	<-done
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && closed.Load() != opened.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	fmt.Printf("SILENT_TLS requested=10 expected_failed=%d accepted=%d hello=%d closed=%d retained=%d\n", failed.Load(), opened.Load(), clientHello.Load(), closed.Load(), opened.Load()-closed.Load())
	if failed.Load() != 10 || opened.Load() == 0 || clientHello.Load() == 0 || closed.Load() != opened.Load() {
		t.Fatal("hung TLS connections remain or missing test control")
	}
}
