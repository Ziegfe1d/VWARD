#!/usr/bin/env python3
"""The Panel's API under hostile input, on the router emulator.

Every action api.cgi knows is called with GET and POST, every parameter it reads set to
the same bad value: shell code («;», «$( )», backticks), a way out of a folder, quotes and
markup, a newline, a very long value, an empty one. Then:

  * no shell code ran (no marker file appears anywhere in the router);
  * no file outside VWARD is shown (no /etc/passwd lines in an answer);
  * every answer is JSON (or the file asked for) and comes within 60 s;
  * the shell said nothing (no syntax error, «not found», bad number) on stderr;
  * the router is the same afterwards: ndmc got no change it should not have.
Needs root (chroot, mount).
  check-api-fuzz-emulated.py [--report FILE]
"""
import argparse
import importlib.util
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.parse
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]


def load(name, file):
    spec = importlib.util.spec_from_file_location(name, REPO / file)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


crawl = load("crawl", "tests/perf/check-panel-crawl-emulated.py")
chaos = crawl.chaos

API = (REPO / "web/cgi-bin/api.cgi").read_text()
ACTIONS = re.search(r"^    (status\|ping\|[a-z|-]+)\) ;;", API, re.M).group(1).split("|")
PARAMS = sorted(set(re.findall(r"\b(?:val|form_value|form_decode|qget) ([a-z_]+)", API)) |
                {"op", "name", "path", "root", "kind", "q", "f", "k", "lines", "tunnel", "iface", "list", "id"})
PAYLOADS = {
    "semicolon": ";touch /tmp/PWNED-a;",
    "subshell": "$(touch /tmp/PWNED-b)",
    "backtick": "`touch /tmp/PWNED-c`",
    "pipe": "x|touch /tmp/PWNED-d",
    "traversal": "../../../../etc/passwd",
    "abs": "/etc/passwd",
    "quotes": "'\"<img src=x onerror=1>{}[]\\",
    "newline": "a\nip name-server 6.6.6.6",
    "long": "a" * 2000,
    "dash": "-rf",
    "glob": "*",
    "empty": "",
    "number": "99999999999999999999",
}
SHELL_ERRORS = re.compile(r"syntax error|unexpected|not found|bad number|integer expression|arithmetic|"
                          r"Segmentation|Illegal|parameter not set|bad substitution|unterminated", re.I)


# The CGI transport on Linux cannot exec an individual environment string of
# 128 KiB (MAX_ARG_STRLEN). Keep each GET query below 64 KiB, not by shortening
# the hostile value but by exercising all parameters in deterministic batches.
# POST still sends the entire original form on stdin, including oversize bodies.
GET_QUERY_LIMIT = 64 * 1024


def fuzz_requests(action, payload, params=PARAMS):
    fields = {p: payload for p in params if p != "action"}
    prefix = f"action={action}"
    current = {}
    def query(group):
        return prefix + "&" + urllib.parse.urlencode(dict(group, action=action))
    for key, value in fields.items():
        candidate = dict(current, **{key: value})
        if len(query(candidate).encode()) > GET_QUERY_LIMIT:
            if not current:
                raise ValueError(f"one fuzz parameter exceeds CGI transport limit: {key}")
            yield "GET", query(current), b""
            current = {key: value}
        else:
            current = candidate
        if len(query(current).encode()) > GET_QUERY_LIMIT:
            raise ValueError(f"one fuzz parameter exceeds CGI transport limit: {key}")
    yield "GET", query(current), b""
    yield "POST", prefix, urllib.parse.urlencode(dict(fields, action=action)).encode()


def verify_fuzz_transport():
    for action in ACTIONS:
        for payload in PAYLOADS.values():
            reqs = list(fuzz_requests(action, payload))
            posts = [body for method, _, body in reqs if method == "POST"]
            expected = {p: payload for p in PARAMS if p != "action"}
            assert len(posts) == 1
            post = urllib.parse.parse_qs(posts[0].decode(), keep_blank_values=True)
            assert post == {k: [v] for k, v in dict(expected, action=action).items()}
            got = {}
            for method, query, body in reqs:
                if method != "GET":
                    continue
                assert not body and len(query.encode()) <= GET_QUERY_LIMIT
                parsed = urllib.parse.parse_qs(query, keep_blank_values=True)
                assert parsed.pop("action") == [action, action]
                assert not set(got).intersection(parsed)
                got.update(parsed)
            assert got == {k: [v] for k, v in expected.items()}
    # Exercise execve itself with the formerly failing oversized case divided
    # into complete GET batches (no emulator or privileged operations needed).
    for method, query, _ in fuzz_requests("ping", PAYLOADS["long"]):
        if method == "GET":
            subprocess.run(["env", "-i", "QUERY_STRING=" + query, "/bin/true"], check=True)
    print("API_FUZZ_TRANSPORT=PASS every parameter covered, full POST preserved")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--report")
    ap.add_argument("--transport-only", action="store_true")
    args = ap.parse_args()
    verify_fuzz_transport()
    if args.transport_only:
        return 0
    if os.geteuid() != 0:
        print("API_FUZZ=SKIP (needs root)")
        return 0
    tmp = Path(tempfile.mkdtemp(prefix="vward-fuzz-"))
    root = None
    problems, n = [], 0
    try:
        root = chaos.build(tmp)
        changes = root / "emu/ndmc-changes.log"
        for action in ACTIONS:
            for pname, payload in PAYLOADS.items():
                for attempt, (method, query, body) in enumerate(fuzz_requests(action, payload), 1):
                    t0 = time.time()
                    status, headers, out, err = crawl.cgi(root, method, query, body, "")
                    n += 1
                    took = time.time() - t0
                    what = f"{method} {action} [{pname}/{attempt}]"
                    text = out.decode(errors="replace")
                    errt = err.decode(errors="replace")
                    if status >= 500:
                        problems.append(f"{what}: HTTP {status} {text[:100]!r}")
                    if took > 30:
                        problems.append(f"{what}: {took:.0f} s")
                    if "root:x:0:0" in text:
                        problems.append(f"{what}: /etc/passwd shown")
                    ctype = headers.get("Content-Type", "")
                    if "json" in ctype:
                        try:
                            json.loads(text)
                        except ValueError:
                            problems.append(f"{what}: not JSON: {text[:120]!r}")
                    elif status < 500 and "download" not in action and action not in ("files", "log", "log-archive"):
                        problems.append(f"{what}: Content-Type {ctype!r}: {text[:80]!r}")
                    if SHELL_ERRORS.search(errt):
                        problems.append(f"{what}: shell said: {errt.strip()[-240:]}")
                    pw = subprocess.run(["find", str(root), "-xdev", "-name", "PWNED-*"], capture_output=True, text=True).stdout
                    if pw.strip():
                        problems.append(f"{what}: SHELL CODE RAN: {pw.strip()}")
                        for f in pw.split():
                            Path(f).unlink(missing_ok=True)
                    if changes.exists() and "6.6.6.6" in changes.read_text():
                        problems.append(f"{what}: a newline reached ndmc: {changes.read_text()[-200:]}")
                        changes.write_text("")
        rc = (root / "emu/running-config").read_text()
        if "6.6.6.6" in rc:
            problems.append("running-config got a name-server from input")
        seen = set()
        problems = [x for x in problems if not (x in seen or seen.add(x))]
        if args.report:
            Path(args.report).write_text("\n".join(problems) + "\n")
        for x in problems[:200]:
            print("FAIL", x)
        print(f"API_FUZZ={'PASS' if not problems else 'FAIL'} actions={len(ACTIONS)} params={len(PARAMS)} "
              f"requests={n} problems={len(problems)}")
        return 1 if problems else 0
    finally:
        if root is not None:
            for m in ("opt", "proc"):
                subprocess.run(["umount", "-l", str(root / m)], stderr=subprocess.DEVNULL)
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
