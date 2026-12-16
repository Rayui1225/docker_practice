#!/usr/bin/env bash
set -euo pipefail
if [[ $# -ne 1 || -z $1 ]]; then
    echo 'Set CGROUP_PARENT to the provisioned project subtree.' >&2
    exit 2
fi
cd -- "$(dirname -- "$0")/.."
mkdir -p artifacts
log="artifacts/smoke-$(date -u +%Y%m%dT%H%M%S%NZ).log"
{
    printf 'M0+M1+M2+M3 smoke start: %s\n' "$(date -u --iso-8601=seconds)"
    make build check
    python3 scripts/rootfs.py --verify
    make integration CGROUP_PARENT="$1"
    printf 'M0+M1+M2+M3 smoke passed: %s\n' "$(date -u --iso-8601=seconds)"
} 2>&1 | tee "$log"
