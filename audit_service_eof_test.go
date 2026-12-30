package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuditHealthServiceAbruptClose(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		c.Close()
	}))
	defer srv.Close()
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.ServerName = "127.0.0.1"
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr}
	r, e := cl.Head("https://www.youtube.com/")
	if r != nil {
		r.Body.Close()
	}
	if !errors.Is(e, io.EOF) {
		t.Fatalf("unexpected fixture error %T %v", e, e)
	}
	t.Logf("local fixture observed %T: %v", e, e)
	got := probeHealthService(context.Background(), cl, "youtube")
	if got != serviceTransportFailure {
		t.Fatalf("abrupt close classified %v, want transport failure", got)
	}
}
