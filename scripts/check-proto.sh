#!/usr/bin/env bash
# Checks that proto/ is an exact copy of proto/ in the engine repository
# (panopticode), which is the original. Without an engine checkout there is
# nothing to compare: the script says so and ends with 0.
#
#   panoptife-go/            <- this repository
#   panopticode/proto/       <- the original; CANON names another place
set -euo pipefail
cd "$(dirname "$0")/.."
CANON=${CANON:-../panopticode/proto}

if [ ! -d "$CANON" ]; then
  echo "check-proto: skipped, there is no $CANON"
  echo "check-proto: proto/ was copied from the engine at $(cat proto/PROTO_VERSION)"
  exit 0
fi

rc=0
for f in cgf.proto summary.proto cgstore.proto flowir.proto; do
  diff -u "$CANON/$f" "proto/$f" || rc=1
done

if [ $rc -eq 0 ]; then
  echo "check-proto: OK, proto/ is equal to $CANON"
else
  echo "check-proto: proto/ is different. To copy it again:"
  echo "  cp $CANON/*.proto proto/"
  echo "  scripts/genproto.sh"
  echo "  git -C $CANON rev-parse --short HEAD > proto/PROTO_VERSION"
fi
exit $rc
