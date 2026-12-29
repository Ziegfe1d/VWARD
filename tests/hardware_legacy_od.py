from pathlib import Path
source=Path(__file__).with_name('hardware_probe.py')
ns={'__file__':str(source)}
exec(source.read_text().split('\ncases=')[0],ns)
run=ns['run']
for shell in ('sh','ash'):
 for opts,want in [({},'mipsle-softfloat'),({'configured':'mipsel-3.4 mipsel-3.4_kn'},'mipsle-softfloat'),({'arch':'mips-3.4','kind':'mips'},'mips-softfloat'),({'arch':'aarch64-3.10','kind':'arm64','kernel':'aarch64'},'arm64'),({'fp':1},None),({'kind':'mips'},None),({'raw':b'not elf'},None),({'hex_failure':True},None)]:
  r=run(shell=shell,legacy_od=True,**opts)
  assert (r.returncode==0 and r.stdout==want+'\n') if want else (r.returncode!=0 and not r.stdout),(shell,opts,r.stdout,r.stderr)
  print(shell,opts,'PASS')
