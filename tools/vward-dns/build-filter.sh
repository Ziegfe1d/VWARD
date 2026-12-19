#!/bin/sh
# Build the isolated, opt-in DNS filter; do not install or activate anything.
set -eu
OUT=${1:?usage: build-filter.sh OUTPUT_DIRECTORY}
mkdir -p "$OUT"
OUT=$(CDPATH='' cd "$OUT" && pwd)
cd "$(dirname "$0")"
export GOTOOLCHAIN=go1.25.1 CGO_ENABLED=0 GOOS=linux GOMIPS=softfloat
for arch in mipsle mips arm64 amd64; do
    dir="$OUT/vward-dns-filter-$arch"
    mkdir -p "$dir"
    GOARCH="$arch" go build -mod=readonly -trimpath -buildvcs=false -ldflags '-s -w -buildid=' -o "$dir/vward-dns-filter" ./cmd/vward-dns-filter
    cp filter-bind-trial.sh "$dir/"
    (cd "$dir" && sha256sum vward-dns-filter filter-bind-trial.sh > SHA256SUMS)
done
