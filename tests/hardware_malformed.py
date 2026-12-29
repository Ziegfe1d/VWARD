import os,pathlib,sys
D=pathlib.Path(sys.argv[1]).resolve();fixed=sys.argv[2]=='fixed'
source=(D/'tests/hardware_probe.py').read_text();ns={'__file__':str(D/'tests/hardware_probe.py')};exec(source.split('\ncases=')[0],ns);run=ns['run']
good='Package: opkg\nArchitecture: mipsel-3.4\nStatus: install ok installed\n'
bad=[
 {'status':'Package: libc\nPackage: unrelated\nArchitecture: mips-3.4\nStatus: install ok installed\n\n'+good},
 {'status':'Package: libc\nPackage: unrelated\nArchitecture: mipsel-3.4\nStatus: install ok installed\n\n'+good},
 {'status':'Package: opkg\nPackage: unrelated\nArchitecture: mips-3.4\nStatus: install ok installed\n\nPackage: libc\nArchitecture: mipsel-3.4\nStatus: install ok installed\n'},
]
for shell in ('sh','ash'):
 for i,args in enumerate(bad):
  r=run(**args,shell=shell)
  assert (r.returncode!=0 and r.stdout=='') if fixed else (r.returncode==0 and r.stdout=='mipsle-softfloat\n'),(args,r.stdout,r.stderr)
  print(shell,i,'GREEN refusal' if fixed else 'RED false success')
 r=run(shell=shell,status=good+'\nPackage: unrelated\nArchitecture: all\nStatus: install ok installed\n')
 assert r.returncode==0 and r.stdout=='mipsle-softfloat\n'
 print(shell,'valid unrelated record PASS')
