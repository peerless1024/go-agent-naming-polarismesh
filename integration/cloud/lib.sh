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
