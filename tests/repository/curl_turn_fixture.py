"""Exact curl turn owner from the device profile; keep mock topology isolated."""
from pathlib import Path

def curl_turn_fixture():
    path = Path(__file__).resolve().parents[2] / "components/runtime/lib/vward-device-profile.sh"
    text = path.read_text()
    return text[text.index("_vward_tls_proc()"):text.index("# vward_fetch CURL-ARGUMENTS:")] + "\n"
