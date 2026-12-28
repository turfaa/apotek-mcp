#!/bin/sh
# Replaces the copies of the backends' OpenAPI specs that the fake backends
# are checked against (internal/fakebackend/openapi) with the latest from
# their default branches. CI runs it before testing, so a backend change
# that breaks a tool, or a new endpoint no tool covers, fails the build
# (NFR-5, NFR-7). Commit the result when it changes.
set -eu
dir="$(dirname "$0")/../internal/fakebackend/openapi"
curl -fsSL https://raw.githubusercontent.com/turfaa/vmedis-proxy-api/main/docs/openapi.yaml -o "$dir/vmedis-proxy-api.yaml"
curl -fsSL https://raw.githubusercontent.com/turfaa/apotek-hris/master/docs/openapi.yaml -o "$dir/apotek-hris.yaml"
