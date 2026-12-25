# Building the full v1 archive within the existing cap

The release builder still writes stock tar + gzip. In auto mode the old GNU
gzip -9n bytes are kept when they already fit the configured updater cap.
If they do not, the *same tar bytes* are recompressed on the Linux amd64 build
host with libdeflate 1.23 at level 12, unchanged zero mtime and no filename.
An oversize dense result, unsupported tool or mismatched digest fails before
creating candidate metadata; no file is removed to meet the cap. The updater
and the 85 C8 payload files are unaffected. The tool is not in the package map.

To provision the encoder (without installing a package) and force a rehearsal:

    VWARD_V1_LIBDEFLATE=$(bash scripts/prepare-host-v1-gzip.sh /absolute/path/to/new/private-dir) || exit 1
    export VWARD_V1_LIBDEFLATE
    VWARD_V1_GZIP=libdeflate-12 bash scripts/build-update-candidate.sh /path/to/new/output

For unattended shell scripts, check the preparation command's exit status
before exporting its output. With no override, an exact existing system
Debian encoder can be used without network. Only the explicit provisioning
script can fetch a file; building/signing itself is offline. The host checks
the actual verified inode before use. On a host lacking the approved encoder
a small ordinary build works as before; dense builds refuse to proceed.

Source: <https://packages.debian.org/trixie/amd64/libdeflate0/download>,
libdeflate0 1.23-2 amd64. Debian binary package SHA256:
5fe37fb79d53f5c91da6ba3ac4c1a8453e1f2b1ff0e0ea45189c5338bbfdbf82.
Shared object SHA256:
1f21f19cb8406b030cdf01b598ff399e084618e53164b56c813d8c2cd6e88aca.
The operator can cache the approved file; changing the encoder requires a
reviewed pin update plus reproducibility and updater checks.
