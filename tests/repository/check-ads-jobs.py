#!/usr/bin/env python3
"""The Ads job queue: the scheduler runs the worker when the queue folder holds jobs (it
looked at the old single file only, so jobs queued from the Panel waited for ever); status
lists the queue itself; a queued job can be cancelled; «Выполнить очередь» drains it; the API
and the Panel show the list with its controls."""

import json
import os
import shutil
import subprocess
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SCRIPTS = ROOT / "components/ads-privacy-guard/scripts"
JOB = SCRIPTS / "vward-ads-privacy-job.sh"
SCHED = (SCRIPTS / "vward-ads-privacy-scheduler.sh").read_text()
API = (ROOT / "web/cgi-bin/api.cgi").read_text()
JS = (ROOT / "web/assets/vward-console.js").read_text()


def fail(message: str) -> None:
    raise SystemExit(f"ADS_JOBS=FAIL: {message}")


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    (tmp / "root/tmp").mkdir(parents=True)
    ran = tmp / "ran"
    scanner = tmp / "scan.sh"; scanner.write_text(f"#!/bin/sh\necho scan >> {ran}\n"); scanner.chmod(0o755)
    rebuild = tmp / "rebuild.sh"; rebuild.write_text(f"#!/bin/sh\necho rebuild >> {ran}\n"); rebuild.chmod(0o755)
    env = os.environ | {"VWARD_ADS_LIB": str(ROOT / "components/ads-privacy-guard/lib/vward-ads-privacy-common.sh"),
                        "VWARD_ADS_ETC": str(tmp / "etc"), "VWARD_ADS_STATE": str(tmp / "state"), "VWARD_ADS_LOG_DIR": str(tmp / "log"),
                        "VWARD_ROOT_PREFIX": str(tmp / "root"), "TMPDIR": str(tmp),
                        "VWARD_ADS_BACKUP_ROOT": str(tmp / "backup"), "VWARD_COMPONENT_STATE": str(tmp / "components"),
                        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
                        "VWARD_ADS_SCANNER": str(scanner), "VWARD_ADS_RULES_REBUILD": str(rebuild)}

    bb = os.environ.get("VWARD_TEST_JOB_BUSYBOX")
    shell = [bb, "ash"] if bb else ["sh"]

    def job(*args):
        r = subprocess.run([*shell, str(JOB), *args], env=env, text=True, capture_output=True, timeout=60)
        return r.stdout + r.stderr

    def queued_id(out):
        rows = [line.split("=", 1)[1] for line in out.splitlines() if line.startswith("JOB_ID=")]
        if len(rows) != 1:
            fail(f"no unique job acknowledgement: {out}")
        return rows[0]

    # Real queue entry points: allocate the older PID first but enqueue it last.
    # Both jobs must share a second to expose the old PID-as-order bug.
    for _ in range(5):
        with subprocess.Popen(["sh", "-c", 'read -r go; exec "$@" enqueue scan', "fixture", *shell, str(JOB)],
                              env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                              text=True) as earlier_pid:
            first = queued_id(job("enqueue", "rules-rebuild"))
            once, err = earlier_pid.communicate("go\n", timeout=10)
            second = queued_id(once + err)
        rows = [line.split("=", 1)[1].split("|") for line in job("status").splitlines() if line.startswith("QUEUED_")]
        if len(rows) != 2 or first == second:
            fail(f"wrong same-second queue state: {rows}")
        if len({r[3] for r in rows}) == 1:
            if [r[0] for r in rows] != [first, second]:
                fail(f"same-second FIFO: accepted {first} then {second}; listed {rows}")
            if "JOB_DRAINED=2" not in job("drain") or ran.read_text() != "rebuild\nscan\n":
                fail("worker did not drain in acceptance order")
            ran.unlink()
            break
        job("cancel", first)
        job("cancel", second)
    else:
        fail("could not exercise same-second FIFO within five tries")

    ids = [queued_id(job("enqueue", t)) for t in ("scan", "rules-rebuild", "scan")]
    st = job("status")
    queued = [l for l in st.splitlines() if l.startswith("QUEUED_")]
    if "JOB_QUEUE=3" not in st or len(queued) != 3 or not queued[0].startswith(f"QUEUED_01={ids[0]}|scan|"):
        fail(f"status lists the queue: {st}")

    # The scheduler's check sees the folder (the old file is empty).
    a = SCHED.index("jobs_waiting()"); fn = SCHED[a:SCHED.index("\n}\n", a) + 3]
    r = subprocess.run(["sh", "-c", fn + 'jobs_waiting && echo yes || echo no'], env=env | {"ADS_STATE": str(tmp / "state")}, text=True, capture_output=True)
    if r.stdout.strip() != "yes":
        fail("the scheduler must see jobs in the queue folder")
    if 'if [ -x "$JOB" ] && jobs_waiting; then' not in SCHED:
        fail("the scheduler runs the worker on jobs_waiting")

    if "JOB=CANCELLED" not in job("cancel", ids[1]) or "JOB=NOT_QUEUED" not in job("cancel", ids[1]) or "invalid job id" not in job("cancel", "../x"):
        fail("cancel: a queued job goes, twice changes nothing, odd ids refused")
    out = job("drain")
    if "JOB_DRAINED=2" not in out or ran.read_text() != "scan\nscan\n":
        fail(f"drain runs the queue: {out} {ran.read_text() if ran.exists() else ''}")
    st = job("status")
    if "JOB_QUEUE=0" not in st or "LAST_state=DONE" not in st:
        fail(f"after drain: {st}")

    # Many producers are accepted without a lost acknowledgement or a lost row.
    with ThreadPoolExecutor(max_workers=12) as pool:
        many = list(pool.map(lambda _: queued_id(job("enqueue", "scan")), range(12)))
    if len(set(many)) != 12 or "JOB_QUEUE=12" not in job("status"):
        fail("concurrent producers lost or duplicated a queued job")
    state = tmp / "state/jobs"
    queued_dir = state / "queued"
    running_dir = state / "running"
    oldest = min(many)
    (queued_dir / (oldest + ".job")).rename(running_dir / (oldest + ".job"))
    # Simulate both a previous-version job and a crashed current worker.
    legacy = "20261101070000-314"
    (queued_dir / (legacy + ".job")).write_text(f"{legacy}|scan||1\n")
    if queued_id(job("worker")) != legacy or queued_id(job("worker")) != oldest:
        fail("a restart skipped an older legacy job or the oldest recovered job")
    for i in set(many) - {oldest}:
        if "JOB=CANCELLED" not in job("cancel", i):
            fail("an accepted id could not be canceled after restart")
    recent = queued_id(job("enqueue", "scan"))
    if recent <= max(many):
        fail("new processes reused an old ordinal")
    pending = {p.name: p.read_bytes() for p in queued_dir.glob("*.job")}
    order = state / "enqueue-order"
    original_order = order.read_text()
    order.write_text("1\n")
    if "JOB_ID=" in job("enqueue", "scan") or {p.name: p.read_bytes() for p in queued_dir.glob("*.job")} != pending:
        fail("a stale watermark reordered or overwrote pending work")
    order.write_text(original_order)
    if queued_id(job("worker")) != recent or "JOB_QUEUE=0" not in job("status"):
        fail("the refusal damaged the intact queued job")

    # «Разрешено»: the domains VWARD judged safe, searchable, like «Заблокировано».
    (tmp / "state/verdicts.tsv").write_text("ok.example|ALLOW|ALLOW|10|1|2026-09-29 10:00:00|x|clean\nads.example|BLOCK|BLOCK|90|1|2026-09-29 10:00:00|x|source\n"
                                            "cdn.ok.example|ALLOW|ALLOW|10|1|2026-09-29 11:00:00|x|clean\nodd.example|SUSPECT|ALLOW|50|1|2026-09-29 10:00:00|x|heur\n")
    VIEW = SCRIPTS / "vward-ads-privacy-view.sh"
    r = subprocess.run(["sh", str(VIEW), "list", "allowed", "ok"], env=env | {"VWARD_ADS_JQ": shutil.which("jq")}, text=True, capture_output=True)
    lst = json.loads(r.stdout)
    if lst.get("total") != 2 or [e["domain"] for e in lst["entries"]] != ["cdn.ok.example", "ok.example"]:
        fail(f"allowed list: {r.stdout} {r.stderr[-200:]}")

for need in ("job-run|job-cancel|agh", 'drain </dev/null >/dev/null 2>&1 & )', 'cancel "$JID"',
             'queue:[$jobsraw | to_entries[] | select(.key | startswith("QUEUED_"))'):
    if need not in API:
        fail(f"the API lacks {need}")
for need in ("panel('Очередь'", "data-act=\"ads-job-cancel\"", "btn('ads-job-run', 'refresh', 'Выполнить очередь сейчас'", "a === 'ads-job-run'",
             "a === 'ads-job-cancel'", "ctrlRow('Обработка заданий', sw('data-ads-pause'", "'d-allowed'() {", "['Разрешено', fmtInt(c.allow), '', 'd-allowed'",
             "panel('Проверка VWARD'", "['Состояние', now[1], now[0], now[2]", "kind: 'allowed', search: ADSV.allowedSearch"):
    if need not in JS:
        fail(f"the Panel lacks {need}")
print("ADS_JOBS=PASS")
