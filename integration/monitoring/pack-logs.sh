#!/usr/bin/env bash
# Package all monitoring run directories for transfer from a cloud test host.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LOG_BASE="${SCRIPT_DIR}/.logs"
OUTPUT=""

usage() {
    cat <<'EOF'
Usage: ./pack-logs.sh [--log-dir DIR] [--output PATH]

Archives every recorded monitoring run. The default output is
monitoring-logs-<timestamp>.zip, or .tar.gz when zip is unavailable.
EOF
}

die() {
    printf '[ERROR] %s\n' "$*" >&2
    exit 1
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --log-dir)
            LOG_BASE="${2:-}"
            shift 2
            ;;
        --log-dir=*)
            LOG_BASE="${1#*=}"
            shift
            ;;
        --output)
            OUTPUT="${2:-}"
            shift 2
            ;;
        --output=*)
            OUTPUT="${1#*=}"
            shift
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            die "unknown option: $1"
            ;;
    esac
done

[[ -d "${LOG_BASE}" ]] || die "log directory not found: ${LOG_BASE}"
LOG_BASE="$(cd "${LOG_BASE}" && pwd)"

entries=()
for directory in "${LOG_BASE}"/*; do
    [[ -d "${directory}" ]] || continue
    entries+=("$(basename "${directory}")")
done
[[ ${#entries[@]} -gt 0 ]] || die "log directory is empty: ${LOG_BASE}"

if command -v zip >/dev/null 2>&1; then
    extension="zip"
else
    extension="tar.gz"
fi
[[ -n "${OUTPUT}" ]] ||
    OUTPUT="${SCRIPT_DIR}/monitoring-logs-$(date '+%Y%m%d_%H%M%S').${extension}"
[[ "${OUTPUT}" == *.zip || "${OUTPUT}" == *.tar.gz ]] ||
    die "output path must end with .zip or .tar.gz"
mkdir -p "$(dirname "${OUTPUT}")"
OUTPUT="$(cd "$(dirname "${OUTPUT}")" && pwd)/$(basename "${OUTPUT}")"
rm -f "${OUTPUT}"

if [[ "${extension}" == "zip" ]]; then
    (
        cd "${LOG_BASE}"
        COPYFILE_DISABLE=1 zip -rq "${OUTPUT}" "${entries[@]}"
    )
else
    tar -czf "${OUTPUT}" -C "${LOG_BASE}" "${entries[@]}"
fi

printf '[OK] log archive: %s (%s, %s runs)\n' \
    "${OUTPUT}" "$(du -h "${OUTPUT}" | awk '{print $1}')" "${#entries[@]}"
