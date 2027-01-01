package console

import (
    "strings"
    "testing"

    "vward/internal/diagnostic"
)

func TestEmbeddedAssetAllowlist(t *testing.T) {
    h:=handler(t,diagnostic.ModeAll,true,allowed)
    page:=request(h,"GET","/",true).Body.String()
    css:=request(h,"GET","/assets/panel.css",true).Body.String()
    js:=request(h,"GET","/assets/panel.js",true).Body.String()
    if !strings.Contains(page,"href=\"/assets/panel.css\"") || !strings.Contains(page,"src=\"/assets/panel.js\"") || len(css)==0 || len(js)==0 {t.Fatal("embedded assets missing")}
    for _,b:=range []string{page,css,js}{
        for _,bad:=range []string{"https://","http://","@import","<form","type=\"file\"","localStorage","sessionStorage","fetch(","XMLHttpRequest","setInterval","setTimeout","WebSocket","onclick=","/api/v1/config","vward server","ndmc","password","Authorization"}{
            if strings.Contains(b,bad){t.Errorf("unexpected asset token %q",bad)}
        }
    }
    for _,id:=range []string{"overview","vpn","routes","ads","system"} {
        if !strings.Contains(page,"href=\"#"+id+"\"") || !strings.Contains(page,"id=\""+id+"\""){t.Errorf("no real section %s",id)}
    }
}
