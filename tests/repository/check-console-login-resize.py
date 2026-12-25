#!/usr/bin/env python3
"""Resize while locked must not touch the dashboard; only the background is blurred."""
from pathlib import Path
import subprocess

root=Path(__file__).resolve().parents[2]
js=(root/'web/assets/vward-console.js').read_text()
css=(root/'web/assets/vward-console.css').read_text()
resize=next(l for l in js.splitlines() if l.startswith("window.addEventListener('resize',"))
start=js.index('function fitTitle(el)'); end=js.index('function render(',start)
code = js[start:end]+"""
let panelLocked=true, resize, opened=0, dis=0;
const window={addEventListener(key,fn){resize=fn}};
function ddClose(){dis++}
const el={style:{fontSize:'80px'},clientWidth:100,scrollWidth:50};
function $(id){if(id!=='pageTitle')throw Error('wrong control'); opened++;if(panelLocked) throw Error('dashboard touched on login');return {firstElementChild:el,firstChild:{}};}
function getComputedStyle(o){if(!o.style)throw Error('not an element');return {fontSize:'18px'};}
"""+resize+"""
resize();
if(opened!==0)throw Error('locked resize touched dashboard');
panelLocked=false;
resize();
if(opened!==1 || el.style.fontSize!=='')throw Error('active resize did not fit title');
fitTitle({});
"""
subprocess.run(['node','-e',code],check=True)
assert '.login-page::before' in css and 'filter:blur(' in css[css.index('.login-page::before'):css.index('.login-card{')]
print('CONSOLE_LOGIN_RESIZE_AND_BACKGROUND=PASS')
