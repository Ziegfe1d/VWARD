#!/usr/bin/env python3
"""Check that the legacy rule catalog is not displayed as observed DNS blocks."""
from pathlib import Path
src=(Path(__file__).resolve().parents[2]/"web/assets/vward-console.js").read_text()
section=src.split("  ads() {",1)[1].split("  'd-adrecent'()",1)[0]
assert "'Домены в списке блокировки', fmtInt(c.blocked)" in section
assert "'Заблокировано', fmtInt(c.blocked)" not in section
assert "'Статистика по устройствам', 'Источник запроса не подтверждён'" in section
print("FILTER_STAT_LABELS=PASS")
