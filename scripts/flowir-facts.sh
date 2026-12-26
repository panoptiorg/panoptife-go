#!/usr/bin/env bash
# Print, per fact kind of the Flow IR manifest, how often it occurs in the
# Flow IR files of a directory. A kind that occurs 0 times is marked.
#
#   scripts/flowir-facts.sh <flow-ir-dir>
#
# Uses the pc-fe on PATH, or the one named by PCFE.
set -euo pipefail
dir=${1:?usage: flowir-facts.sh <flow-ir-dir>}
pcfe=${PCFE:-pc-fe}
"$pcfe" flowir-dump --facts "$dir" | awk '{ printf "%-20s %8d%s\n", $1, $2, ($2 == 0 ? "   <- none" : "") }'
