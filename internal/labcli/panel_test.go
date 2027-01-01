package labcli

import (
 "bytes"
 "testing"
 "vward/internal/console"
 "vward/internal/labreport"
)

func TestIntegratedPanelCommand(t *testing.T) {
 r,err:=labreport.Diagnostic();if err!=nil{t.Fatal(err)}
 e,err:=labreport.Events();if err!=nil{t.Fatal(err)}
 want,err:=console.RenderSyntheticPreview(r,e);if err!=nil{t.Fatal(err)}
 var out,stderr bytes.Buffer
 if code:=Run([]string{"panel","preview"},&out,&stderr);code!=0||stderr.Len()!=0||!bytes.Equal(out.Bytes(),want){t.Fatal("CLI and renderer do not match")}
 for i:=0;i<10;i++{
  out.Reset();stderr.Reset()
  if code:=Run([]string{"panel","preview"},&out,&stderr);code!=0||stderr.Len()!=0||!bytes.Equal(out.Bytes(),want){t.Fatal("non-deterministic preview")}
 }
 for _,args:=range [][]string{{"panel"},{"panel","preview","extra"},{"panel","serve"},{"panel","apply"}}{
  out.Reset();stderr.Reset()
  if code:=Run(args,&out,&stderr);code!=2||out.Len()!=0||stderr.String()!=invalidUsage{t.Fatal("invalid panel grammar")}
 }
 stderr.Reset()
 if code:=Run([]string{"panel","preview"},nil,&stderr);code!=1||stderr.String()!=failureText{t.Fatal("nil writer must HOLD")}
}
