#!/usr/bin/env python3
"""Real installer function with a real controlling PTY, mutation-free."""
import fcntl,os,pathlib,pty,subprocess,tempfile,termios,select,errno,time
D=pathlib.Path(__file__).resolve().parents[1]
src=(D/'install.sh').read_text();menu=src[src.index('choose_components(){'):src.index('\ncd "',src.index('choose_components(){'))]
def test(inp,want,manual=False):
 with tempfile.TemporaryDirectory() as td:
  s=pathlib.Path(td)/'chooser';s.write_text('#!/bin/sh\n'+menu+'\nexec 3<>/dev/tty\nif choose_components;then exec 3>&-;echo RESULT=$selection;else exec 3>&-;echo RESULT=cancel;fi\n')
  master,slave=pty.openpty()
  def pty_child():os.setsid();fcntl.ioctl(0,termios.TIOCSCTTY,0)
  p=subprocess.Popen(['sh',str(s)],stdin=slave,stdout=slave,stderr=slave,preexec_fn=pty_child);os.close(slave)
  os.write(master,inp)
  buf=b'';deadline=time.monotonic()+12
  while time.monotonic()<deadline:
   r,_,_=select.select([master],[],[],0.1)
   if r:
    try:b=os.read(master,65536)
    except OSError as e:
     if e.errno==errno.EIO:break
     raise
    if not b:break
    buf+=b
   if p.poll() is not None and not r:break
  # PTY EOF/EIO can arrive just before waitpid sees the shell exit.
  try:rc=p.wait(timeout=max(0.1,deadline-time.monotonic()))
  except subprocess.TimeoutExpired:p.kill();p.wait();raise AssertionError(buf)
  os.close(master);assert rc==0,(rc,buf)
  out=buf.decode(errors='replace');assert f'RESULT={want}' in out,out
  if manual:assert 'Выберите компоненты для установки:' in out
  assert 'Выберите тип установки:' in out
  print(repr(inp),want,'PASS')
for inp,want,manual in [(b'1\n1\n','all',False),(b'2\n1\n1\n','all',True),(b'2\n2\n1\n','vpn',True),(b'2\n3\n1\n','ads',True),(b'2\n4\n1\n1\n','all',True),(b'2\n0\n','cancel',True),(b'0\n','cancel',False),(b'9\n\n2\n9\n3\n2\n2\n1\n','vpn',True),(b'1\n2\n0\n','cancel',False),(b'2\n3\n0\n','cancel',True),(b'\x04','cancel',False)]:
 test(inp,want,manual)
print('COMPONENT_MENU 11/11')
