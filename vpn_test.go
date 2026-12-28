package main

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

const fi = "vless://11111111-1111-1111-1111-111111111111@fi.example.net:443?security=reality&type=tcp&flow=xtls-rprx-vision&sni=front.example.net&pbk=examplekey&sid=1234#%F0%9F%87%AB%F0%9F%87%AE%20Finland%201"
const de = "vless://22222222-2222-2222-2222-222222222222@de.example.net:443?type=ws&security=tls&path=%2Fws#DE%20Germany"

func TestSubscription(t *testing.T) {
	raw := fi + "\n" + de + "\n" + "vless://note@0.0.0.0:0#note\n"
	for _, body := range []string{raw, base64.StdEncoding.EncodeToString([]byte(raw))} {
		nodes, err := parseSubscription([]byte(body))
		if err != nil || len(nodes) != 2 || nodes[0].Country != "FI" || nodes[1].Country != "DE" {
			t.Fatalf("bad parse: count=%d error=%v", len(nodes), err)
		}
		if got := countryNodes(nodes, "FI"); len(got) != 1 || got[0].Host != "fi.example.net" {
			t.Fatal("wrong country")
		}
		cfg, err := xrayConfig(nodes[0], "opkgtun0", "eth3", 17801)
		if err != nil {
			t.Fatal(err)
		}
		var x map[string]any
		if err = json.Unmarshal(cfg, &x); err != nil {
			t.Fatal(err)
		}
		ins := x["inbounds"].([]any)
		tun := ins[0].(map[string]any)
		if tun["protocol"] != "tun" || tun["settings"].(map[string]any)["name"] != "opkgtun0" {
			t.Fatal("fixed TUN absent")
		}
		outs := x["outbounds"].([]any)
		if len(outs) != 1 || outs[0].(map[string]any)["protocol"] != "vless" {
			t.Fatal("unexpected direct fallback")
		}
		settings := outs[0].(map[string]any)["settings"].(map[string]any)
		if settings["address"] != nodes[0].Host || settings["port"] != float64(nodes[0].Port) || settings["id"] != nodes[0].ID || settings["encryption"] != "none" || settings["flow"] != "xtls-rprx-vision" || settings["vnext"] != nil || settings["users"] != nil {
			t.Fatal("VLESS outbound must use flat Xray settings")
		}
		sock := outs[0].(map[string]any)["streamSettings"].(map[string]any)["sockopt"].(map[string]any)
		if sock["interface"] != "eth3" {
			t.Fatal("VPN control path not bound")
		}
	}
}
func TestSameCountrySticky(t *testing.T) {
	if got := nextIndex(2, 0); got != 1 {
		t.Fatalf("next=%d", got)
	}
	if got := nextIndex(2, 1); got != 0 {
		t.Fatal("no wrap")
	}
}
