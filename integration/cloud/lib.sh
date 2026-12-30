#!/usr/bin/env bash
# Shared helpers for go-agent-naming-polarismesh cloud deployment packages.
set -euo pipefail

CLOUD_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${CLOUD_DIR}/../.." && pwd)"

cloud_die() {
    printf 'ERROR: %s\n' "$*" >&2
    exit 1
}

cloud_package_target() {
    local manifest="${ROOT_DIR}/PACKAGE-INFO.txt"
    [[ -f "${manifest}" ]] || return 0
    awk -F= '$1 == "target" {print $2}' "${manifest}"
}

cloud_host_target() {
    local host_os host_arch
    host_os="$(uname -s | tr '[:upper:]' '[:lower:]')"
    host_arch="$(uname -m)"
    case "${host_arch}" in
        x86_64|amd64) host_arch="amd64" ;;
        arm64|aarch64) host_arch="arm64" ;;
    esac
    printf '%s/%s' "${host_os}" "${host_arch}"
}

cloud_count_monitoring_metrics() {
    local mode="$1"
    local directory="$2"
    local series=0
    local samples=0
    if [[ "${mode}" == "pull" && -f "${directory}/pull.metrics" ]]; then
        series="$(
            { grep '^upstream_rq_total{' "${directory}/pull.metrics" || true; } |
                wc -l | tr -d '[:space:]'
        )"
        samples="$(grep -c '^upstream_rq_' "${directory}/pull.metrics" 2>/dev/null || true)"
    elif [[ "${mode}" == "push" && -d "${directory}/push-receipts" ]]; then
        local -a receipts=()
        local receipt
        while IFS= read -r receipt; do
            [[ -n "${receipt}" ]] && receipts+=("${receipt}")
        done < <(
            find "${directory}/push-receipts" -type f -name '*.json' -print |
                LC_ALL=C sort
        )
        if ((${#receipts[@]} > 0)); then
            local text_file
            text_file="$(mktemp "${TMPDIR:-/tmp}/go-agent-naming-push-receipts.XXXXXX")"
            for receipt in "${receipts[@]}"; do
                jq -r '.prometheus_text // empty' "${receipt}" >> "${text_file}" || true
            done
            series="$(
                { grep '^upstream_rq_total{' "${text_file}" || true; } |
                    LC_ALL=C sort -u | wc -l | tr -d '[:space:]'
            )"
            samples="$(grep -c '^upstream_rq_' "${text_file}" 2>/dev/null || true)"
            rm -f "${text_file}"
        fi
    fi
    [[ "${series}" =~ ^[0-9]+$ ]] || series=0
    [[ "${samples}" =~ ^[0-9]+$ ]] || samples=0
    printf '%s\t%s\n' "${series}" "${samples}"
}
