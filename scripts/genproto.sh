#!/usr/bin/env bash
# Regenerate the Go protobuf stubs from the vendored proto/*.proto.
# Requires protoc + protoc-gen-go on PATH. Output is byte-stable for a given
# (protoc-gen-go, .proto) pair, so a regeneration with no .proto change must
# produce no diff — check that before committing.
#
# proto/flowir.proto is a copy of the file in the engine repository, byte for
# byte. It has no go_package option, so this script names the Go package.
set -euo pipefail
cd "$(dirname "$0")/.."
module=github.com/panoptiorg/panoptife-go
protoc -I proto \
  --go_out=. --go_opt=module="$module" \
  --go_opt=Mflowir.proto="$module/internal/flowirpb;flowirpb" \
  proto/cgf.proto proto/summary.proto proto/cgstore.proto proto/flowir.proto
echo "regenerated internal/{cgfpb,summarypb,cgstorepb,flowirpb}"
