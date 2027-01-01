// Package console renders a synthetic read-only panel in process. It does not
// start a server, collect data, or implement real authentication.
package console

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"

	"vward/internal/configtransfer"
	"vward/internal/diagnostic"
)

//go:embed assets/index.html assets/panel.css assets/panel.js
var assets embed.FS

var ErrHold = errors.New("console HOLD")

type observation struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
}
type metric struct {
	State string `json:"state"`
	Count uint32 `json:"count"`
}
type reportView struct {
	Version struct {
		State string `json:"state"`
		Major uint16 `json:"major"`
		Minor uint16 `json:"minor"`
		Patch uint16 `json:"patch"`
	} `json:"version"`
	Mode string `json:"mode"`
	Model string `json:"model"`
	Arch string `json:"arch"`
	Memory struct {
		State string `json:"state"`
		Total uint32 `json:"total_kib"`
		Available uint32 `json:"available_kib"`
		Swap uint32 `json:"swap_total_kib"`
	} `json:"memory"`
	VPNBackend observation `json:"vpn_backend"`
	TunnelIPv4 observation `json:"tunnel_ipv4_conflict_free"`
	ADSBackend observation `json:"ads_backend"`
	ADSPending observation `json:"ads_pending"`
	DomainPending observation `json:"domain_pending"`
	IPPending observation `json:"ip_pending"`
	ADSProfiles metric `json:"ads_profiles"`
	ADSAssignments metric `json:"ads_assignments"`
	DomainGroupCount metric `json:"domain_group_count"`
	IPOwnedCount metric `json:"ip_owned_count"`
}
type eventView struct {
	State string `json:"state"`
	Counts *struct {
		VPNStarted uint16 `json:"vpn-started"`
		VPNStopped uint16 `json:"vpn-stopped"`
		HealthPass uint16 `json:"backend-health-pass"`
		HealthFail uint16 `json:"backend-health-fail"`
		ADSStarted uint16 `json:"ads-started"`
		ADSStopped uint16 `json:"ads-stopped"`
		Pending uint16 `json:"pending-detected"`
		Saved uint16 `json:"config-saved"`
		Conflict uint16 `json:"native-conflict"`
		Unknown uint16 `json:"unknown-event"`
	} `json:"counts"`
}
type row struct { Label, Value string }
type panelView struct {
	Overview, VPN, Routes, ADS, System, Events []row
	EventKnown bool
	OfflineCSS template.CSS
}

func stateLabel(state string) string {
	switch state {
	case "not_installed": return "Не установлено"
	case "disabled": return "Отключено"
	default: return "Неизвестно"
	}
}
func observationLabel(o observation, positive, negative string) string {
	switch o.State {
	case "positive": return positive
	case "negative": return negative
	case "unknown":
		switch o.Reason {
		case "unavailable": return "Недоступно"
		case "timeout": return "Нет ответа"
		case "stale": return "Неизвестно (данные устарели)"
		}
	}
	return stateLabel(o.State)
}
func countLabel(m metric) string {
	if m.State=="known" { return strconv.FormatUint(uint64(m.Count),10) }
	return stateLabel(m.State)
}
func memoryLabel(state string, n uint32) string {
	if state=="known" { return strconv.FormatUint(uint64(n),10)+" КиБ" }
	return stateLabel(state)
}
func modeLabel(mode string) string {
	switch mode {
	case "all": return "VPN и ADS"
	case "vpn": return "VPN"
	case "ads": return "ADS"
	default: return "Неизвестно"
	}
}
func modelLabel(model string) string {
	switch model {
	case "viva_kn1913": return "Viva KN-1913"
	case "other": return "Другая модель"
	default: return "Неизвестно"
	}
}
func archLabel(arch string) string {
	switch arch {
	case "mipsle": return "MIPS LE"
	case "mips": return "MIPS BE"
	case "arm64": return "ARM64"
	default: return "Неизвестно"
	}
}

// buildPanel accepts only bytes from the validated diagnostic fixtures. The
// fixed structs and label functions prevent arbitrary input becoming a view.
func buildPanel(report,events []byte) (panelView,error) {
	var r reportView
	var e eventView
	if json.Unmarshal(report,&r)!=nil || json.Unmarshal(events,&e)!=nil {
		return panelView{},ErrHold
	}
	version:="Неизвестно"
	if r.Version.State=="known" { version=fmt.Sprintf("%d.%d.%d",r.Version.Major,r.Version.Minor,r.Version.Patch) }
	p:=panelView{
		Overview: []row{{"Версия",version},{"Режим",modeLabel(r.Mode)},{"Модель",modelLabel(r.Model)},{"Архитектура",archLabel(r.Arch)}},
		VPN: []row{{"Backend VPN",observationLabel(r.VPNBackend,"Работает","Не работает")}},
		Routes: []row{
			{"Конфликты IPv4 (снимок настроек)",observationLabel(r.TunnelIPv4,"Не обнаружены","Обнаружены")},
			{"Доменные группы",countLabel(r.DomainGroupCount)},
			{"Собственные IP-маршруты",countLabel(r.IPOwnedCount)},
			{"Ожидание доменных изменений",observationLabel(r.DomainPending,"Есть","Нет")},
			{"Ожидание IP-изменений",observationLabel(r.IPPending,"Есть","Нет")},
		},
		ADS: []row{
			{"Backend ADS",observationLabel(r.ADSBackend,"Работает","Не работает")},
			{"Профили",countLabel(r.ADSProfiles)},
			{"Назначения",countLabel(r.ADSAssignments)},
			{"Ожидание изменений",observationLabel(r.ADSPending,"Есть","Нет")},
		},
		System: []row{{"Всего ОЗУ",memoryLabel(r.Memory.State,r.Memory.Total)},{"Доступно ОЗУ",memoryLabel(r.Memory.State,r.Memory.Available)},{"Всего swap",memoryLabel(r.Memory.State,r.Memory.Swap)}},
		EventKnown: e.State=="known" && e.Counts!=nil,
	}
	if p.EventKnown {
		c:=e.Counts
		for _,v:=range [...]struct{label string;count uint16}{
			{"Запуск VPN",c.VPNStarted},{"Остановка VPN",c.VPNStopped},{"Проверка backend: успех",c.HealthPass},{"Проверка backend: сбой",c.HealthFail},
			{"Запуск ADS",c.ADSStarted},{"Остановка ADS",c.ADSStopped},{"Ожидание изменений",c.Pending},{"Конфигурация сохранена",c.Saved},{"Конфликт настроек",c.Conflict},{"Неизвестное событие",c.Unknown},
		} { p.Events=append(p.Events,row{v.label,strconv.FormatUint(uint64(v.count),10)}) }
	}
	return p,nil
}

func renderPanel(view panelView) ([]byte,error) {
	tmpl,err:=template.ParseFS(assets,"assets/index.html")
	if err!=nil {return nil,ErrHold}
	var buf bytes.Buffer
	if err=tmpl.Execute(&buf,view);err!=nil || buf.Len()>32768 {return nil,ErrHold}
	return buf.Bytes(),nil
}

// RenderSyntheticPreview renders the existing read-only panel to an offline
// document. CSS is fixed compile-time embedded content; there are no scripts,
// external resources, requests, auth shortcuts, or filesystem operations.
func RenderSyntheticPreview(report diagnostic.Report,events diagnostic.EventSummary) ([]byte,error) {
	r,err:=report.JSON()
	if err!=nil {return nil,ErrHold}
	e,err:=events.JSON()
	if err!=nil {return nil,ErrHold}
	view,err:=buildPanel(r,e)
	if err!=nil {return nil,ErrHold}
	css,err:=assets.ReadFile("assets/panel.css")
	if err!=nil || len(css)==0 || len(css)>16384 {return nil,ErrHold}
	// Only trusted fixed embedded stylesheet is marked CSS, never report/input.
	view.OfflineCSS=template.CSS(css)
	page,err:=renderPanel(view)
	if err!=nil || len(page)==0 || len(page)>16384 {return nil,ErrHold}
	return page,nil
}

type syntheticHandler struct {
	allow func(context.Context)bool
	page,css,js,report,events,export []byte
	current configtransfer.Transfer
}

// NewSyntheticHandler takes already-built synthetic fixtures and a trusted
// injected access decision. It does not establish authentication: nil denies.
func NewSyntheticHandler(report diagnostic.Report,events diagnostic.EventSummary,current configtransfer.Transfer,allow func(context.Context)bool)(http.Handler,error) {
	c,err:=current.JSON()
	if err!=nil || len(c)>maxTransferBytes {return nil,ErrHold}
	r,err:=report.JSON()
	if err!=nil {return nil,ErrHold}
	e,err:=events.JSON()
	if err!=nil {return nil,ErrHold}
	view,err:=buildPanel(r,e)
	if err!=nil {return nil,ErrHold}
	page,err:=renderPanel(view)
	if err!=nil {return nil,ErrHold}
	css,err:=assets.ReadFile("assets/panel.css")
	if err!=nil || len(css)>16384 {return nil,ErrHold}
	js,err:=assets.ReadFile("assets/panel.js")
	if err!=nil || len(js)>4096 {return nil,ErrHold}
	return &syntheticHandler{allow:allow,page:page,css:css,js:js,report:r,events:e,current:current,export:c},nil
}

func fixedHeaders(w http.ResponseWriter) {
	h:=w.Header()
	h.Set("Cache-Control","no-store")
	h.Set("X-Content-Type-Options","nosniff")
	h.Set("X-Frame-Options","DENY")
	h.Set("Referrer-Policy","no-referrer")
	h.Set("Content-Security-Policy","default-src 'none'; script-src 'self'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
}
func hold(w http.ResponseWriter,status int) {
	w.Header().Set("Content-Type","text/plain; charset=utf-8")
	w.WriteHeader(status)
	_,_=w.Write([]byte("HOLD\n"))
}

func (h *syntheticHandler) ServeHTTP(w http.ResponseWriter,r *http.Request) {
	fixedHeaders(w)
	if r.Context().Err()!=nil {hold(w,http.StatusRequestTimeout);return}
	if h.allow==nil || !h.allow(r.Context()) {hold(w,http.StatusForbidden);return}
	method:=http.MethodGet
	if r.URL!=nil && r.URL.Path==previewPath {method=http.MethodPost}
	if r.Method!=method {
		w.Header().Set("Allow",method)
		hold(w,http.StatusMethodNotAllowed);return
	}
	if r.URL==nil || r.URL.RawQuery!="" || r.URL.ForceQuery || r.URL.RawPath!="" || r.URL.Opaque!="" || r.URL.Fragment!="" {
		hold(w,http.StatusBadRequest);return
	}
	if r.URL.Path==previewPath {
		h.serveTransferPreview(w,r)
		return
	}
	if r.ContentLength!=0 || (r.Body!=nil && r.Body!=http.NoBody) {
		hold(w,http.StatusBadRequest);return
	}
	var content []byte
	var ctype string
	switch r.URL.Path {
	case "/": content,ctype=h.page,"text/html; charset=utf-8"
	case "/assets/panel.css": content,ctype=h.css,"text/css; charset=utf-8"
	case "/assets/panel.js": content,ctype=h.js,"text/javascript; charset=utf-8"
	case "/api/v1/report": content,ctype=h.report,"application/json"
	case "/api/v1/events": content,ctype=h.events,"application/json"
	case exportPath: content,ctype=h.export,"application/json"
	default: hold(w,http.StatusNotFound);return
	}
	if r.Context().Err()!=nil {hold(w,http.StatusRequestTimeout);return}
	w.Header().Set("Content-Type",ctype)
	_,_=w.Write(content)
}
