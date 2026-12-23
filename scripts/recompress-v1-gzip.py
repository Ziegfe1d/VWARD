#!/usr/bin/env python3
"""Host-only RFC 1952 repacker. Never open a second tar tree or alter a tar byte."""
import ctypes as C
import gzip
import hashlib
import os
from pathlib import Path
import stat
import sys

# Official Debian trixie libdeflate0 1.23-2 amd64, not an arbitrary SONAME.
PIN = "1f21f19cb8406b030cdf01b598ff399e084618e53164b56c813d8c2cd6e88aca"
CI_LIB = Path("/usr/local/lib/vward-build/libdeflate-v1.so")
SYSTEM_LIB = Path("/usr/lib/x86_64-linux-gnu/libdeflate.so.0")
MAX_TAR_BYTES = 80 << 20   # host allocation limit, not a change to the updater's 64 MiB cap

def checked_compress(raw, shared):
    with shared.open("rb") as f:
        st = os.fstat(f.fileno())
        if not stat.S_ISREG(st.st_mode) or st.st_size != 87944 or hashlib.sha256(f.read()).hexdigest() != PIN:
            raise ValueError("pinned libdeflate 1.23-2 host encoder mismatch")
        # Load the same inode we verified, not a second lookup of its pathname.
        lib = C.CDLL(f"/proc/self/fd/{f.fileno()}")
        ptr, size = C.c_void_p, C.c_size_t
        alloc, bound, encode, free = (lib.libdeflate_alloc_compressor, lib.libdeflate_gzip_compress_bound,
                                      lib.libdeflate_gzip_compress, lib.libdeflate_free_compressor)
        alloc.argtypes, alloc.restype = [C.c_int], ptr
        bound.argtypes, bound.restype = [ptr, size], size
        encode.argtypes, encode.restype = [ptr, ptr, size, ptr, size], size
        free.argtypes, free.restype = [ptr], None
        ctx = alloc(12)
        if not ctx:
            raise ValueError("host compressor allocation failed")
        try:
            cap = bound(ctx, len(raw))
            if not (0 < cap <= MAX_TAR_BYTES + (2 << 20)):
                raise ValueError("host compression bound out of range")
            buf = C.create_string_buffer(cap)
            n = encode(ctx, raw, len(raw), buf, cap)
            if not (0 < n <= cap):
                raise ValueError("host gzip encode failed")
            return buf[:n]
        finally:
            free(ctx)

def main():
    if len(sys.argv) != 3:
        raise ValueError("usage: recompress-v1-gzip.py STOCK_GZIP_FILE NEW_GZIP_FILE")
    override = os.environ.get("VWARD_V1_LIBDEFLATE")
    shared = Path(override) if override is not None else (CI_LIB if CI_LIB.exists() else SYSTEM_LIB)
    if not shared.is_absolute():
        raise ValueError("host encoder path must be absolute")
    with gzip.open(sys.argv[1], "rb") as f:
        raw = f.read(MAX_TAR_BYTES + 1)
    if len(raw) > MAX_TAR_BYTES or not raw:
        raise ValueError("invalid or oversized tar for host recompression")
    encoded = checked_compress(raw, shared)
    if encoded[:8] != b"\x1f\x8b\x08\x00\x00\x00\x00\x00" or gzip.decompress(encoded) != raw:
        raise ValueError("gzip header or exact tar round-trip mismatch")
    with Path(sys.argv[2]).open("xb") as f:
        f.write(encoded)

if __name__ == "__main__":
    try:
        main()
    except (OSError, EOFError, ValueError, MemoryError) as e:
        sys.exit(f"FAIL: host gzip: {e}")
