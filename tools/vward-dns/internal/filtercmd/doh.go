package filtercmd

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/miekg/dns"
)

const maxDNSWire = 65535
const dnsMediaType = "application/dns-message"

type dohUpstream struct {
	endpoint *url.URL
	client   *http.Client
}

func parseDoHEndpoint(raw, bootstrap string) (*url.URL, netip.Addr, error) {
	u, err := url.Parse(raw)
	ip, ipErr := netip.ParseAddr(bootstrap)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "/dns-query" ||
		u.EscapedPath() != "/dns-query" || !validName(hostname(u.Hostname())) ||
		(u.Port() != "" && u.Port() != "443") || ipErr != nil ||
		ip.Zone() != "" || !ip.Unmap().IsGlobalUnicast() || ip.Unmap().IsLoopback() {
		return nil, netip.Addr{}, errors.New("DoH needs an HTTPS /dns-query URL and a non-loopback bootstrap IP")
	}
	host := hostname(u.Hostname())
	u.Host = host

	return u, ip.Unmap(), nil
}

type DialContext func(context.Context, string, string) (net.Conn, error)

func newDoHClient(u *url.URL, ip netip.Addr, tlsConfig *tls.Config) *http.Client {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	return newDoHClientWithDial(u, ip, tlsConfig, dialer.DialContext)
}

func newDoHClientWithDial(u *url.URL, ip netip.Addr, tlsConfig *tls.Config, dial DialContext) *http.Client {
	tlsConfig = tlsConfig.Clone()
	tlsConfig.ServerName = u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
	}
	// No ProxyFromEnvironment, OS bootstrap or redirect. The selected resolver
	// alone sees DNS queries, while TLS verifies the configured hostname.
	t := &http.Transport{
		TLSClientConfig: tlsConfig,
		DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			host, gotPort, err := net.SplitHostPort(target)
			if err != nil || !strings.EqualFold(host, u.Hostname()) || gotPort != port {
				return nil, errors.New("unexpected DoH dial target")
			}
			return dial(ctx, network, net.JoinHostPort(ip.String(), port))
		},
		DisableCompression: true,
		MaxConnsPerHost:    4,
		IdleConnTimeout:    30 * time.Second,
		ForceAttemptHTTP2:  true,
	}
	return &http.Client{
		Transport:     t,
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (u *dohUpstream) Address() string { return "https://" + u.endpoint.Host }

func (u *dohUpstream) Close() error {
	u.client.CloseIdleConnections()
	return nil
}

func (u *dohUpstream) Exchange(query *dns.Msg) (*dns.Msg, error) {
	if len(query.Question) != 1 {
		return nil, errors.New("DoH requires exactly one question")
	}
	q := query.Copy()
	// RFC 8484 recommends ID zero; restore the caller's ID after validation.
	q.Id = 0
	if edns := q.IsEdns0(); edns != nil {
		edns.Option = nil
	}
	wire, err := q.Pack()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, u.endpoint.String(), bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", dnsMediaType)
	req.Header.Set("Content-Type", dnsMediaType)

	res, err := u.client.Do(req)
	if err != nil {
		return nil, errors.New("DoH request failed")
	}
	defer res.Body.Close()
	media, _, mediaErr := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || mediaErr != nil || media != dnsMediaType {
		return nil, errors.New("invalid DoH HTTP response")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxDNSWire+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxDNSWire {
		return nil, errors.New("oversize DoH response")
	}
	m := new(dns.Msg)
	if err = m.Unpack(body); err != nil {
		return nil, err
	}
	if !m.Response || m.Truncated || m.Opcode != q.Opcode || m.Id != q.Id || len(m.Question) != 1 ||
		!strings.EqualFold(m.Question[0].Name, q.Question[0].Name) ||
		m.Question[0].Qclass != q.Question[0].Qclass || m.Question[0].Qtype != q.Question[0].Qtype {
		return nil, errors.New("mismatched DoH response")
	}
	m.Id = query.Id
	return m, nil
}
