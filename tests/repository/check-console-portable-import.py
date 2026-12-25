"""Exercise the actual VWARD CGI import handler and shell ownership boundary."""
import json
import os
from pathlib import Path
import subprocess
import tempfile

root = Path(__file__).resolve().parents[2]
cgi = (root / "web/cgi-bin/api.cgi").read_text()
handler = cgi[cgi.index('if [ "$ACTION" = portable-import ]; then'):cgi.index('if [ "$ACTION" = portable-list ] ||')]
shell = (root / "components/console/scripts/vward-console-config.sh").read_text()
planner = shell[shell.index("portable_list_plan_json()"):shell.index("# ---------- Operations ----------", shell.index("portable_list_plan_json()"))]
read_body = cgi[cgi.index("read_body()"):cgi.index("# form_value KEY")]
source = json.dumps({"format": "vward-portable-domain-list", "version": 1,
                     "list": {"name": "source", "include": ["new.example"], "exclude": ["skip.example"]}},
                    separators=(",", ":"))
with tempfile.TemporaryDirectory() as d:
    p = Path(d)
    helper = p / "helper"
    helper.write_text('''#!/bin/sh
ACTION=portable-import
JQ=jq
ADAPTIVE_GROUP=AdaptiveAuto
VWARD_POLICY_GROUP=mine
LISTS_CONF="$T/managed"
SERVICES_ETC="$T/services"
SERVICES_STATE="$SERVICES_ETC/enabled.tsv"
BACKUP_DIR="$T/backups"
CORE_BIN="$T/core"
CORE_PANEL_OFF="$T/off"
CORE_JOURNAL="$T/journal"
RUNCFG="$T/running"
die(){ printf 'error=%s\\n' "$1"; exit 1; }
load_profile(){ :; }
change_lock(){ echo c >> "$T/locks"; }
edit_lock(){ echo e >> "$T/locks"; }
list_dns_inactive(){ [ ! -f "$T/active" ] || die list_dns_active; }
snapshot(){ :; }
group_routes(){ cat "$T/routes"; }
''' + planner + '\n[ "$1" = portable-import ] || exit 1\nop_portable_import "$2" "$3"\n')
    helper.chmod(0o755)
    core = p / "core"
    core.write_text('''#!/bin/sh
[ "$1" = portable-import ] || exit 1
cat > "$T/forwarded"
if [ -n "$2" ]; then
 printf '{"ok":true,"result":"changed","add":{"include":["new.example"],"exclude":["skip.example"]}}\\n'
else
 printf '{"ok":true,"result":"preview","token":"%064d","add":{"include":["new.example"],"exclude":["skip.example"]}}\\n' 0
fi
''')
    core.chmod(0o755)
    (p / "services").mkdir()
    (p / "routes").write_text("")
    (p / "running").write_text("object-group fqdn local-list\n include old.example\n!\n")
    good = "managed.local-list=1\n"
    (p / "managed").write_text(good)
    prefix = '''ACTION=portable-import
JQ=jq
header_json(){ :; }
updater_mutation_busy(){ return 1; }
console_mutation_enter(){ :; }
console_mutation_leave(){ :; }
'''
    def request(confirm="", target="local-list", raw=None, method="POST"):
        body = raw if raw is not None else json.dumps(
            {"confirm": confirm, "source": source, "target": target}, separators=(",", ":"))
        env = dict(os.environ, REQUEST_METHOD=method, CONTENT_TYPE="application/json",
                   CONTENT_LENGTH=str(len(body.encode())), T=d, CONFIG_HELPER=str(helper))
        return json.loads(subprocess.run(["sh", "-c", prefix + read_body + handler],
                          input=body, env=env, text=True, capture_output=True, check=True).stdout)
    assert request(method="GET")["error"] == "method_not_allowed"
    assert request(raw='{"confirm":"","confirm":"","source":"x","target":"local-list"}')["error"] == "invalid_body"
    assert request(confirm="invalid")["error"] == "confirmation_required"
    r = request()
    assert r["result"] == "preview"
    plan = json.loads((p / "forwarded").read_text())
    assert plan["before"]["include"] == ["old.example"] and plan["add"]["exclude"] == ["skip.example"]
    assert request(confirm=r["token"])["result"] == "changed"
    for name in ("AdaptiveAuto", "mine", "unknown"):
        assert request(target=name)["error"] == "portable_list_not_manual"
    (p / "managed").write_text(good + good)
    assert request()["error"] == "portable_list_not_manual"
    (p / "managed").write_text(good)
    (p / "services" / "enabled.tsv").write_text("known\tlocal-list\twg\n")
    assert request()["error"] == "portable_list_not_manual"
    (p / "services" / "enabled.tsv").write_text("")
    (p / "routes").write_text("wg\tauto\n")
    assert request()["error"] == "portable_list_routed"
    (p / "routes").write_text("")
    (p / "active").touch()
    assert request()["error"] == "list_dns_active"
    calls = (p / "locks").read_text().splitlines()
    assert calls and calls == ["e", "c"] * (len(calls) // 2)
print("CONSOLE_PORTABLE_IMPORT=PASS")
