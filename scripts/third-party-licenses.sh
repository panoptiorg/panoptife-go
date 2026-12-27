#!/usr/bin/env bash
# Prints the licenses of the Go standard library and of all modules in the programs, for the archives of a release.
set -euo pipefail

cd "$(dirname "$0")/.."
line=$(printf -- '-%.0s' {1..80})
echo "These programs contain the Go standard library and the modules below."

print_license() { # <name> <folder>
    local file found=
    for file in "$2"/LICENSE* "$2"/COPYING* "$2"/NOTICE*; do
        if [ -f "$file" ]; then
            printf '\n%s\n%s\n%s\n\n' "$line" "$1" "$line"
            cat "$file"
            found=yes
        fi
    done
    if [ -z "$found" ]; then
        echo "$1 has no license file in $2" >&2
        exit 1
    fi
}

go=$(go env GOROOT)
# Homebrew keeps the license one folder higher
[ -f "$go/LICENSE" ] || go=$(dirname "$go")
print_license "Go $(go env GOVERSION)" "$go"
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/... |
    sort -u |
    while read -r module version folder; do
        print_license "$module $version" "$folder"
    done
