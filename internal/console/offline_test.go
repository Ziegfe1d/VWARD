package console

import (
 "bytes"
 "strings"
 "testing"

 "vward/internal/diagnostic"
 "vward/internal/labreport"
)

func TestIntegratedOfflinePanelParity(t *testing.T) {
 r,err:=labreport.Diagnostic(); if err!=nil{t.Fatal(err)}
 e,err:=labreport.Events(); if err!=nil{t.Fatal(err)}
 b,err:=RenderSyntheticPreview(r,e); if err!=nil{t.Fatal(err)}
 if len(b)==0||len(b)>16*1024{t.Fatal("preview not bounded")}
 h,err:=NewSyntheticHandler(r,e,transferFixture(t,fullTransferFixture),allowed); if err!=nil{t.Fatal(err)}
 page:=request(h,"GET","/",true).Body.String()
 for _,marker:=range []string{"<main>","LAB","Синтетические данные","Только чтение","Неизвестно (данные устарели)","Недоступно","Не установлено","Доменные группы</dt><dd>0</dd>","Сводка событий: неизвестно","Фактический путь клиента не измерен"}{
  if !strings.Contains(page,marker)||!bytes.Contains(b,[]byte(marker)){t.Fatalf("missing shared view marker: %s",marker)}
 }
 main:=strings.SplitN(page,"<main>",2)[1]
 if !bytes.Contains(b,[]byte("<main>"+main)){t.Fatal("offline and recorder body differ")}
 for _,bad:=range []string{"<script","<button","<form","src=","href=\"/","http://","https://","198.18.","OpkgTun0","Работает</dd>"}{
  if bytes.Contains(b,[]byte(bad)){t.Fatalf("offline preview exposed %s",bad)}
 }
 if !bytes.Contains(b,[]byte("<style>")){t.Fatal("missing embedded style")}
 again,err:=RenderSyntheticPreview(r,e); if err!=nil||!bytes.Equal(b,again){t.Fatal("non-deterministic offline template")}
 if _,err=RenderSyntheticPreview(diagnostic.Report{},e);err!=ErrHold{t.Fatal("zero report must HOLD")}
 if _,err=RenderSyntheticPreview(r,diagnostic.EventSummary{});err!=ErrHold{t.Fatal("zero events must HOLD")}
}
