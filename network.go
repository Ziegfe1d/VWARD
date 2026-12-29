package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

func roots() *x509.CertPool {
	p, _ := x509.SystemCertPool()
	if p == nil {
		p = x509.NewCertPool()
	}
	for _, f := range []string{"/opt/etc/ssl/certs/ca-certificates.crt", "/opt/etc/ssl/cert.pem"} {
		if b, e := os.ReadFile(f); e == nil {
			p.AppendCertsFromPEM(b)
		}
	}
	return p
}
func httpClient(wan, proxy string, timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: timeout}
	if wan != "" {
		d.Control = func(_, addr string, c syscall.RawConn) error {
			var se error
			e := c.Control(func(fd uintptr) {
				se = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, wan)
			})
			if e != nil {
				return e
			}
			return se
		}
	}
	t := &http.Transport{DialContext: d.DialContext, TLSClientConfig: &tls.Config{RootCAs: roots(), MinVersion: tls.VersionTLS12}, DisableKeepAlives: true, TLSHandshakeTimeout: timeout}
	if proxy != "" {
		p, _ := url.Parse(proxy)
		t.Proxy = http.ProxyURL(p)
	}
	return &http.Client{Transport: t, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func downloadSubscription(ctx context.Context, link, wan string) ([]node, error) {
	u, e := url.Parse(link)
	if e != nil || u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("нужна HTTPS-подписка")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", link, nil)
	if e != nil {
		return nil, errors.New("неверная ссылка подписки")
	}
	req.Header.Set("User-Agent", "VWARD/"+version)
	client := httpClient(wan, "", 20*time.Second)
	client.CheckRedirect = func(r *http.Request, prev []*http.Request) error {
		if r.URL.Scheme != "https" || len(prev) >= 5 {
			return http.ErrUseLastResponse
		}
		return nil
	}
	r, e := client.Do(req)
	if e != nil {
		return nil, errors.New("подписка недоступна")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, errors.New("подписка недоступна")
	}
	const maxSubscriptionBytes = 2 << 20
	b, e := io.ReadAll(io.LimitReader(r.Body, maxSubscriptionBytes+1))
	if e != nil {
		return nil, errors.New("ошибка чтения подписки")
	}
	if len(b) > maxSubscriptionBytes {
		return nil, errors.New("подписка превышает допустимый размер")
	}
	return parseSubscription(b)
}
func probe(ctx context.Context, c *http.Client, link string, health bool) bool {
	if !strings.HasPrefix(link, "https://") {
		return false
	}
	method := "HEAD"
	if health {
		method = "GET"
	}
	r, e := http.NewRequestWithContext(ctx, method, link, nil)
	if e != nil {
		return false
	}
	resp, e := c.Do(r)
	if e != nil {
		return false
	}
	resp.Body.Close()
	if health {
		return resp.StatusCode >= 200 && resp.StatusCode < 300
	}
	return resp.StatusCode >= 200 && resp.StatusCode < 400 || resp.StatusCode == 401 || resp.StatusCode == 405
}
