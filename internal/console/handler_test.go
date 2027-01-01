package console

import (
    "bytes"
    "context"
    "errors"
    "net/http"
    "net/http/httptest"
    "strings"
    "sync"
    "testing"

    "vward/internal/diagnostic"
)

type accessKey struct{}

func fixture(t testing.TB, mode diagnostic.Mode, complete bool) (diagnostic.Report, diagnostic.EventSummary) {
    t.Helper()
    s := diagnostic.Snapshot{AsOf: 10, Mode: mode}
    if mode == diagnostic.ModeAll {
        s.VPNBackend = diagnostic.Observation{Value: diagnostic.Unknown, Reason: diagnostic.Unavailable}
        s.ADSBackend = diagnostic.Observation{Value: diagnostic.Disabled, Reason: diagnostic.DisabledReason, At: 10}
        s.ADSProfiles = diagnostic.Metric{Known: true, At: 10, Count: 0}
        s.ADSPending = diagnostic.Observation{Value: diagnostic.Positive, Reason: diagnostic.Observed, At: 10}
    }
    r, err := diagnostic.Build(s)
    if err != nil { t.Fatal(err) }
    e, err := diagnostic.SummarizeEvents(diagnostic.EventSnapshot{Complete: complete, AsOf: 10, WindowSeconds: 10})
    if err != nil { t.Fatal(err) }
    return r,e
}

func allowed(ctx context.Context) bool {
    v, _ := ctx.Value(accessKey{}).(bool)
    return v
}

func handler(t testing.TB, mode diagnostic.Mode, complete bool, decision func(context.Context) bool) http.Handler {
    t.Helper()
    r,e := fixture(t,mode,complete)
    h,err := NewSyntheticHandler(r,e,transferFixture(t,fullTransferFixture),decision)
    if err != nil { t.Fatal(err) }
    return h
}

func request(h http.Handler, method,path string, allow bool) *httptest.ResponseRecorder {
    req := httptest.NewRequest(method,path,nil)
    if allow { req = req.WithContext(context.WithValue(req.Context(),accessKey{},true)) }
    w := httptest.NewRecorder()
    h.ServeHTTP(w,req)
    return w
}

func TestConsoleDefaultDeny(t *testing.T) {
    for _, decision := range []func(context.Context)bool{nil, func(context.Context)bool{return false}, allowed} {
        h := handler(t,diagnostic.ModeAll,true,decision)
        for _, path := range []string{"/","/assets/panel.css","/assets/panel.js","/api/v1/report","/api/v1/events"} {
            req := httptest.NewRequest(http.MethodGet,path,nil)
            req.Header.Set("Authorization","synthetic")
            req.Header.Set("Cookie","access=true")
            req.Header.Set("X-Authorized","true")
            w := httptest.NewRecorder()
            h.ServeHTTP(w,req)
            if w.Code != http.StatusForbidden || w.Body.String() != "HOLD\n" {
                t.Fatalf("untrusted request %s: %d %q",path,w.Code,w.Body)
            }
        }
    }
}

func TestConsoleAllowedRead(t *testing.T) {
    r,e := fixture(t,diagnostic.ModeAll,true)
    h,err := NewSyntheticHandler(r,e,transferFixture(t,fullTransferFixture),allowed)
    if err != nil { t.Fatal(err) }
    wantReport,err:=r.JSON(); if err!=nil {t.Fatal(err)}
    wantEvents,err:=e.JSON(); if err!=nil {t.Fatal(err)}
    for _, tc := range []struct{path string; want []byte; limit int}{
        {"/api/v1/report",wantReport,8192},
        {"/api/v1/events",wantEvents,4096},
    } {
        w:=request(h,http.MethodGet,tc.path,true)
        if w.Code!=200 || !bytes.Equal(w.Body.Bytes(),tc.want) || w.Body.Len()>tc.limit {t.Fatalf("bad response %s",tc.path)}
    }
    w:=request(h,http.MethodGet,"/",true)
    if w.Code!=200 || w.Body.Len()>32768 {t.Fatal("bad page size/status")}
    for _, marker := range []string{"LAB","Синтетические данные","Только чтение","Обзор","VPN","Маршруты","ADS/DNS","Система/Журнал","Фактический путь клиента не измерен","Изменения не применялись","Необработанные журналы не читаются","Недоступно","Отключено"} {
        if !strings.Contains(w.Body.String(),marker){t.Errorf("missing marker %s",marker)}
    }
    if !strings.Contains(w.Body.String(),"Профили</dt><dd>0</dd>") {t.Fatal("known zero not preserved")}
    if !strings.Contains(w.Body.String(),"Запуск VPN</dt><dd>0</dd>") {t.Fatal("complete empty not preserved")}
    if _,err=NewSyntheticHandler(diagnostic.Report{},e,transferFixture(t,fullTransferFixture),allowed);!errors.Is(err,ErrHold){t.Fatal("zero report must HOLD")}
    if _,err=NewSyntheticHandler(r,diagnostic.EventSummary{},transferFixture(t,fullTransferFixture),allowed);!errors.Is(err,ErrHold){t.Fatal("zero events must HOLD")}
}

func TestConsoleUnknownRouteAndMethod(t *testing.T) {
    h:=handler(t,diagnostic.ModeAll,true,allowed)
    for _,tc:=range []struct{method,path string; code int}{
        {"GET","/unknown",404},{"GET","/assets/anything",404},{"GET","//",404},
        {"GET","/api/v1/report/",404},{"GET","/api/v1/%72eport",400},
        {"GET","/api/v1/report?ignored=1",400},{"GET","/?",400},
        {"POST","/",405},{"HEAD","/assets/panel.css",405},{"PUT","/api/v1/events",405},
        {"GET","/api/v1/config/unknown",404},{"POST","/api/v1/config/apply",405},
    } {
        w:=request(h,tc.method,tc.path,true)
        if w.Code!=tc.code || w.Body.String()!="HOLD\n" || w.Header().Get("Location")!="" {t.Errorf("%s %s => %d %q",tc.method,tc.path,w.Code,w.Body)}
    }
    req:=httptest.NewRequest("GET","/",strings.NewReader("synthetic-body"))
    req=req.WithContext(context.WithValue(req.Context(),accessKey{},true))
    w:=httptest.NewRecorder();h.ServeHTTP(w,req)
    if w.Code!=400 || w.Body.String()!="HOLD\n" {t.Fatal("unexpected GET body accepted")}
}

func TestConsoleFixedHeaders(t *testing.T) {
    h:=handler(t,diagnostic.ModeAll,true,allowed)
    for _,tc:=range []struct{path,ctype string}{{"/","text/html; charset=utf-8"},{"/assets/panel.css","text/css; charset=utf-8"},{"/assets/panel.js","text/javascript; charset=utf-8"},{"/api/v1/report","application/json"},{"/api/v1/events","application/json"}}{
        w:=request(h,"GET",tc.path,true)
        if w.Code!=200 || w.Header().Get("Content-Type")!=tc.ctype {t.Fatalf("incorrect content type %s",tc.path)}
        for k,v:=range map[string]string{"Cache-Control":"no-store","X-Content-Type-Options":"nosniff","X-Frame-Options":"DENY","Referrer-Policy":"no-referrer","Content-Security-Policy":"default-src 'none'; script-src 'self'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'"} {
            if w.Header().Get(k)!=v {t.Errorf("%s missing fixed %s",tc.path,k)}
        }
        if w.Header().Get("Set-Cookie")!="" {t.Fatal("unexpected cookie")}
    }
}

func TestConsoleCancellation(t *testing.T) {
    h:=handler(t,diagnostic.ModeAll,true,allowed)
    ctx,cancel:=context.WithCancel(context.WithValue(context.Background(),accessKey{},true))
    cancel()
    req:=httptest.NewRequest("GET","/",nil).WithContext(ctx)
    w:=httptest.NewRecorder();h.ServeHTTP(w,req)
    if w.Code!=http.StatusRequestTimeout || w.Body.String()!="HOLD\n" {t.Fatal("cancelled request accepted")}
}

func TestConsoleUnknownState(t *testing.T) {
    h:=handler(t,diagnostic.ModeVPN,false,allowed)
    b:=request(h,"GET","/",true).Body.String()
    for _,label:=range []string{"Неизвестно","Не установлено","Сводка событий: неизвестно"}{
        if !strings.Contains(b,label){t.Errorf("missing %s",label)}
    }
    if strings.Contains(b,"Запуск VPN</dt><dd>0</dd>"){t.Fatal("incomplete count misrepresented")}
}

func TestConsoleConcurrentReads(t *testing.T) {
    h:=handler(t,diagnostic.ModeAll,true,allowed)
    paths:=[]string{"/","/api/v1/report","/api/v1/events","/assets/panel.css","/assets/panel.js"}
    want:=make([]string,len(paths))
    for i,p:=range paths {want[i]=request(h,"GET",p,true).Body.String()}
    var wg sync.WaitGroup
    for i:=0;i<32;i++ {
        wg.Add(1)
        go func(){
            defer wg.Done()
            for j,p:=range paths {
                w:=request(h,"GET",p,true)
                if w.Code!=200||w.Body.String()!=want[j]{t.Errorf("non-deterministic %s",p)}
            }
        }()
    }
    wg.Wait()
}
