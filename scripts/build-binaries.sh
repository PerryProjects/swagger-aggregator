#!/bin/sh
# Builds the API and the web server into the directory $1. The one place for the Go build flags: the Dockerfile runs
# it, and CI runs it once for all image variants and platforms (see .github/workflows/ci.yml, job "build").
#   KUBERNETES=false  the API without Kubernetes support (-tags nokubernetes), see the Dockerfile
#   GOOS, GOARCH      the target platform (default: this machine)
set -eu
out=${1:?usage: build-binaries.sh <output directory>}
tags=""
if [ "${KUBERNETES:-true}" = "false" ]; then tags="-tags nokubernetes"; fi
export CGO_ENABLED=0
# shellcheck disable=SC2086 # $tags is empty or two words on purpose
go build $tags -trimpath -ldflags="-s -w" -o "$out/swagger-aggregator" ./cmd/swagger-aggregator
go build -trimpath -ldflags="-s -w" -o "$out/swagger-aggregator-web" ./cmd/swagger-aggregator-web
