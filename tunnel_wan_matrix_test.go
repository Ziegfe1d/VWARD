package main

import (
 "encoding/json"
 "fmt"
 "net"
 "net/netip"
 "strings"
 "testing"
)

func TestCoexistNativeTunnelWAN(t *testing.T) {
 // Interface kinds are from the NC-1913 NDMS5.2 CLI guide; IPs/Linux IDs are synthetic.
 kinds:=[]string{"SSTPEthernet","SSTP","PPTP","L2TP","ZeroTier","Wireguard","Proxy","OpkgTap","OpkgTun","OpenVPN","OpenConnect","IPIP","XFRM","IKE","Gre","EoIP","TunnelSixInFour","Clat","MapT","DsLite","TunnelFourInSix"}
 for _,kind:=range kinds{
  raw:=freshNative+fmt.Sprintf("Interface, name = \"UserVPN\"\n  id: %s9\n  interface-name: UserVPN\n  type: %s\n  state: up\n  link: up\n  security-level: public\n  global: yes\n  address: 172.16.90.1\n  mask: 255.255.255.0\n",kind,kind)
  local:=append(fixtureLinks(),localInterface{"tunnel9",net.FlagUp,[]netip.Prefix{netip.MustParsePrefix("172.16.90.1/24")}})
  vpnRoute:="tunnel9 00000000 00000000 0001 0 0 %d 00000000 0 0 0\n"
  t.Run(kind+"-nondefault",func(t *testing.T){
   wan,_,_,e:=selectFreshNetwork(raw,routeHeader+wanRoute,local);if e!=nil||wan!="uplink.12"{t.Fatalf("own provider lost: %q %v",wan,e)}
  })
  t.Run(kind+"-backup",func(t *testing.T){
   wan,_,_,e:=selectFreshNetwork(raw,routeHeader+wanRoute+fmt.Sprintf(vpnRoute,20),local);if e!=nil||wan!="uplink.12"{t.Fatalf("backup should not alter provider: %q %v",wan,e)}
  })
  t.Run(kind+"-default",func(t *testing.T){
   if wan,_,_,e:=selectFreshNetwork(raw,routeHeader+wanRoute+fmt.Sprintf(vpnRoute,5),local);e==nil||wan!=""{t.Fatalf("adopted user VPN: %q %v",wan,e)}
  })
  t.Run(kind+"-tie",func(t *testing.T){
   if wan,_,_,e:=selectFreshNetwork(raw,routeHeader+wanRoute+fmt.Sprintf(vpnRoute,10),local);e==nil||wan!=""{t.Fatalf("adopted tie: %q %v",wan,e)}
  })
 }
}

func TestCoexistConfiguredWANNotRebound(t *testing.T){
 // Configured WAN is an explicit input to Xray and cannot be changed by
 // default-route discovery after setup. Does not assert marked client FIB.
 n:=node{Host:"endpoint.invalid",ID:"11111111-1111-1111-1111-111111111111",Port:443}
 b,e:=xrayConfig(n,"opkgtun0","uplink.12",17801);if e!=nil{t.Fatal(e)}
 var root map[string]any
 if e=json.Unmarshal(b,&root);e!=nil{t.Fatal(e)}
 x:=root["outbounds"].([]any)
 if len(x)!=1{t.Fatal("unexpected direct fallback")}
 p:=x[0].(map[string]any)["streamSettings"].(map[string]any)["sockopt"].(map[string]any)
 if p["interface"]!="uplink.12"||strings.Contains(string(b),"tunnel9"){t.Fatal("unexpected WAN rebind")}
}
