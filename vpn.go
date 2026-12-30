package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

type node struct {
	Name, Country, Host, ID string
	Port                    int
	Q                       url.Values
}

func country(name string) string {
	r := []rune(name)
	for i := 0; i+1 < len(r); i++ {
		if r[i] >= 0x1f1e6 && r[i] <= 0x1f1ff && r[i+1] >= 0x1f1e6 && r[i+1] <= 0x1f1ff {
			return string([]rune{'A' + r[i] - 0x1f1e6, 'A' + r[i+1] - 0x1f1e6})
		}
	}
	fields := strings.FieldsFunc(name, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
	if len(fields) == 0 {
		return ""
	}
	f := strings.ToUpper(fields[0])
	switch f {
	case "FI", "DE", "NL", "SE", "US", "GB", "UK", "FR", "PL", "EE", "LV", "LT", "NO", "DK", "AT", "CH", "JP", "TR", "CA", "SG", "HK", "KZ", "RU", "CZ", "IT", "ES", "PT", "IE", "BE", "UA", "AU", "BR", "IN", "KR", "RO", "BG", "HU", "SK", "GR", "IL", "AE":
		if f == "UK" {
			return "GB"
		}
		return f
	}
	// Exact first-word country names and explicit multiword prefixes. The
	// subscription label, not a city, network address or guess, is the source.
	if len(fields) >= 2 {
		second := strings.ToUpper(fields[1])
		switch f + " " + second {
		case "UNITED STATES", "СОЕДИНЕННЫЕ ШТАТЫ", "СОЕДИНЁННЫЕ ШТАТЫ":
			return "US"
		case "UNITED KINGDOM", "СОЕДИНЕННОЕ КОРОЛЕВСТВО", "СОЕДИНЁННОЕ КОРОЛЕВСТВО":
			return "GB"
		case "RUSSIAN FEDERATION", "РОССИЙСКАЯ ФЕДЕРАЦИЯ":
			return "RU"
		case "HONG KONG":
			return "HK"
		case "SOUTH KOREA", "ЮЖНАЯ КОРЕЯ":
			return "KR"
		}
		if len(fields) >= 3 && f == "UNITED" && second == "ARAB" && strings.EqualFold(fields[2], "Emirates") {
			return "AE"
		}
	}
	return countryNameCodes[f]
}

// Only explicit names for the existing recognized country codes; no new
// dependencies or router-specific data. Keep unknown labels unknown.
var countryNameCodes = map[string]string{
	"FINLAND": "FI", "ФИНЛЯНДИЯ": "FI", "GERMANY": "DE", "ГЕРМАНИЯ": "DE",
	"NETHERLANDS": "NL", "НИДЕРЛАНДЫ": "NL", "SWEDEN": "SE", "ШВЕЦИЯ": "SE",
	"FRANCE": "FR", "ФРАНЦИЯ": "FR", "NORWAY": "NO", "НОРВЕГИЯ": "NO",
	"POLAND": "PL", "ПОЛЬША": "PL", "ESTONIA": "EE", "ЭСТОНИЯ": "EE",
	"LATVIA": "LV", "ЛАТВИЯ": "LV", "LITHUANIA": "LT", "ЛИТВА": "LT",
	"США": "US", "ВЕЛИКОБРИТАНИЯ": "GB", "АНГЛИЯ": "GB", "BRITAIN": "GB", "ENGLAND": "GB",
	"RUSSIA": "RU", "РОССИЯ": "RU", "DENMARK": "DK", "ДАНИЯ": "DK",
	"AUSTRIA": "AT", "АВСТРИЯ": "AT", "SWITZERLAND": "CH", "ШВЕЙЦАРИЯ": "CH",
	"JAPAN": "JP", "ЯПОНИЯ": "JP", "TURKEY": "TR", "TÜRKİYE": "TR", "ТУРЦИЯ": "TR",
	"CANADA": "CA", "КАНАДА": "CA", "SINGAPORE": "SG", "СИНГАПУР": "SG", "ГОНКОНГ": "HK",
	"KAZAKHSTAN": "KZ", "КАЗАХСТАН": "KZ", "CZECHIA": "CZ", "ЧЕХИЯ": "CZ",
	"ITALY": "IT", "ИТАЛИЯ": "IT", "SPAIN": "ES", "ИСПАНИЯ": "ES",
	"PORTUGAL": "PT", "ПОРТУГАЛИЯ": "PT", "IRELAND": "IE", "ИРЛАНДИЯ": "IE",
	"BELGIUM": "BE", "БЕЛЬГИЯ": "BE", "UKRAINE": "UA", "УКРАИНА": "UA",
	"AUSTRALIA": "AU", "АВСТРАЛИЯ": "AU", "BRAZIL": "BR", "БРАЗИЛИЯ": "BR",
	"INDIA": "IN", "ИНДИЯ": "IN", "ROMANIA": "RO", "РУМЫНИЯ": "RO",
	"BULGARIA": "BG", "БОЛГАРИЯ": "BG", "HUNGARY": "HU", "ВЕНГРИЯ": "HU",
	"SLOVAKIA": "SK", "СЛОВАКИЯ": "SK", "GREECE": "GR", "ГРЕЦИЯ": "GR",
	"ISRAEL": "IL", "ИЗРАИЛЬ": "IL", "UAE": "AE", "ОАЭ": "AE",
}

func parseSubscription(body []byte) ([]node, error) {
	text := strings.TrimSpace(string(body))
	if !strings.Contains(text, "vless://") {
		s := strings.Join(strings.Fields(text), "")
		for _, e := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if b, err := e.DecodeString(s); err == nil {
				text = string(b)
				break
			}
		}
	}
	var out []node
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "vless://") {
			continue
		}
		u, e := url.Parse(line)
		if e != nil || u.User == nil {
			continue
		}
		p, e := strconv.Atoi(u.Port())
		if e != nil || p < 1 || p > 65535 || u.Hostname() == "" || u.Hostname() == "0.0.0.0" || u.User.Username() == "" {
			continue
		}
		n := node{Name: u.Fragment, Country: country(u.Fragment), Host: u.Hostname(), ID: u.User.Username(), Port: p, Q: u.Query()}
		// Validate the same configuration tree, but serialize only the selected server.
		if _, e = xrayConfigObject(n, "opkgtun0", "eth3", 17801); e == nil {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("подписка не содержит поддерживаемых VLESS-серверов")
	}
	return out, nil
}
func countryNodes(ns []node, c string) []node {
	var out []node
	for _, n := range ns {
		if n.Country != "" && n.Country == strings.ToUpper(c) {
			out = append(out, n)
		}
	}
	return out
}
func nextIndex(n, i int) int {
	if n <= 0 {
		return -1
	}
	return (i + 1 + n) % n
}

// Matches the address classification used by pinned Xray v26.12.22.
// See infra/conf/xray.go requiresTransportSecurity and
// common/geodata/consts.go GetPrivateDomainMatcher. This is purely syntactic:
// no DNS, guessed address classification, or router/provider request.
func xrayPlaintextAllowed(host string) bool {
	if len(host) >= 2 && host[0] == '[' && host[len(host)-1] == ']' {
		host = host[1 : len(host)-1]
	}
	host = strings.TrimSpace(host)
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, suffix := range []string{"lan", "localdomain", "example", "invalid", "localhost", "test", "local", "home.arpa", "internal"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	// Same dotless ASCII hostname acceptance as Xray's private-domain regex.
	if len(host) == 0 || len(host) > 63 || host[0] < 'a' || host[0] > 'z' || host[len(host)-1] == '-' {
		return false
	}
	for i := 1; i < len(host); i++ {
		c := host[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func xrayConfig(n node, tun, wan string, port int) ([]byte, error) {
	cfg, err := xrayConfigObject(n, tun, wan, port)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// The tree consists only of JSON-safe primitive values and maps, including
// extra decoded by encoding/json. Validation is shared by import and launch.
func xrayConfigObject(n node, tun, wan string, port int) (map[string]any, error) {
	q := n.Q
	typ := q.Get("type")
	if typ == "" || typ == "raw" {
		typ = "tcp"
	}
	sec := q.Get("security")
	if sec == "" {
		sec = "none"
	}
	if n.ID == "" || n.Host == "" || n.Port < 1 || tun == "" || wan == "" {
		return nil, errors.New("неполный профиль")
	}
	// Xray v26.12.22 accepts custom IDs up to 30 bytes or UUIDs of
	// 32..36 bytes; the gap and overlong values cannot build an outbound.
	if len(n.ID) == 31 || len(n.ID) > 36 {
		return nil, errors.New("недопустимая длина VLESS ID")
	}
	if enc := q.Get("encryption"); sec == "none" && (enc == "" || enc == "none") && !xrayPlaintextAllowed(n.Host) {
		return nil, errors.New("VLESS без шифрования допустим только для локального адреса")
	}
	settings := map[string]any{"address": n.Host, "port": n.Port, "id": n.ID, "encryption": "none"}
	if x := q.Get("encryption"); x != "" {
		settings["encryption"] = x
	}
	if x := q.Get("flow"); x != "" {
		if x != "xtls-rprx-vision" && x != "xtls-rprx-vision-udp443" {
			return nil, errors.New("неподдерживаемый VLESS flow")
		}
		settings["flow"] = x
	}
	stream := map[string]any{"network": typ, "security": sec, "sockopt": map[string]any{"interface": wan}}
	switch sec {
	case "none":
	case "tls":
		sni := q.Get("sni")
		if sni == "" {
			sni = n.Host
		}
		tls := map[string]any{"serverName": sni}
		if x := q.Get("fp"); x != "" {
			tls["fingerprint"] = x
		}
		if x := q.Get("alpn"); x != "" {
			tls["alpn"] = strings.Split(x, ",")
		}
		stream["tlsSettings"] = tls
	case "reality":
		// Exact upstream StreamConfig.Build admits REALITY only on
		// RAW (tcp alias), XHTTP and gRPC.
		if typ != "tcp" && typ != "xhttp" && typ != "grpc" {
			return nil, errors.New("неподдерживаемый транспорт REALITY")
		}
		if q.Get("pbk") == "" || q.Get("sni") == "" {
			return nil, errors.New("неполный REALITY профиль")
		}
		fp := q.Get("fp")
		if fp == "" {
			fp = "chrome"
		}
		stream["realitySettings"] = map[string]any{"serverName": q.Get("sni"), "fingerprint": fp, "publicKey": q.Get("pbk"), "shortId": q.Get("sid"), "spiderX": q.Get("spx")}
	default:
		return nil, errors.New("неподдерживаемая безопасность VLESS")
	}
	path := q.Get("path")
	if path == "" {
		path = "/"
	}
	switch typ {
	case "tcp":
		if q.Get("headerType") == "http" {
			stream["tcpSettings"] = map[string]any{"header": map[string]any{"type": "http"}}
		}
	case "ws", "httpupgrade":
		k := "wsSettings"
		if typ == "httpupgrade" {
			k = "httpupgradeSettings"
		}
		stream[k] = map[string]any{"path": path, "host": q.Get("host")}
	case "grpc":
		v := map[string]any{"serviceName": q.Get("serviceName")}
		if q.Get("mode") == "multi" {
			v["multiMode"] = true
		}
		if x := q.Get("authority"); x != "" {
			v["authority"] = x
		}
		stream["grpcSettings"] = v
	case "xhttp":
		mode := q.Get("mode")
		if mode == "" {
			mode = "auto"
		}
		v := map[string]any{"path": path, "host": q.Get("host"), "mode": mode}
		if extra := q.Get("extra"); extra != "" {
			var x map[string]any
			if json.Unmarshal([]byte(extra), &x) != nil {
				return nil, errors.New("некорректный xhttp extra")
			}
			v["extra"] = x
		}
		stream["xhttpSettings"] = v
	default:
		return nil, fmt.Errorf("неподдерживаемый тип VLESS %s", typ)
	}
	in := []any{map[string]any{"tag": "tun", "port": 0, "protocol": "tun", "settings": map[string]any{"name": tun, "mtu": 1400}}, map[string]any{"tag": "probe", "listen": "127.0.0.1", "port": port, "protocol": "http", "settings": map[string]any{}}}
	out := map[string]any{"tag": "vpn", "protocol": "vless", "settings": settings, "streamSettings": stream}
	return map[string]any{"log": map[string]any{"loglevel": "warning"}, "inbounds": in, "outbounds": []any{out}}, nil
}
