#!/usr/bin/env bash
# Mixed-scenario helpers for real Polaris monitoring verification.
#
# The scenario keeps the real Polaris registration, discovery, A2A resolver,
# MCP pool, and v2 metrics path. Only the endpoint responses are deterministic:
# fast and slow successes, HTTP 403, HTTP 503, and an HTTP 200 MCP tool error.

resolve_scenario_binaries() {
    local candidate
    if [[ -n "${BIN_DIR}" ]]; then
        candidate="${BIN_DIR}"
    elif [[ -x "${MONITORING_SCRIPT_DIR}/bin/scenario-endpoints" &&
        -x "${MONITORING_SCRIPT_DIR}/bin/scenario-caller" ]]; then
        candidate="${MONITORING_SCRIPT_DIR}/bin"
    else
        candidate="${MONITORING_SCRIPT_DIR}/.build/bin"
        mkdir -p "${candidate}"
        candidate="$(cd "${candidate}" && pwd)"
        [[ -f "${MONITORING_REPO_ROOT}/go.mod" ]] ||
            die "go.mod not found; provide --bin-dir or use a packaged build"
        require_bin "${GO_BIN}"
        log_info "building mixed-scenario monitoring binaries"
        (
            cd "${MONITORING_REPO_ROOT}"
            CGO_ENABLED=0 "${GO_BIN}" build -mod=readonly -trimpath \
                -ldflags="-s -w" -o "${candidate}/scenario-endpoints" \
                ./integration/monitoring/cmd/scenario-endpoints
            CGO_ENABLED=0 "${GO_BIN}" build -mod=readonly -trimpath \
                -ldflags="-s -w" -o "${candidate}/scenario-caller" \
                ./integration/monitoring/cmd/scenario-caller
        ) > "${RUN_DIR}/build.log" 2>&1 ||
            die "failed to build mixed-scenario binaries; inspect ${RUN_DIR}/build.log"
    fi

    [[ -d "${candidate}" ]] || die "binary directory not found: ${candidate}"
    candidate="$(cd "${candidate}" && pwd)"
    SCENARIO_ENDPOINTS_BIN="${candidate}/scenario-endpoints"
    SCENARIO_CALLER_BIN="${candidate}/scenario-caller"
    [[ -x "${SCENARIO_ENDPOINTS_BIN}" ]] ||
        die "scenario endpoints binary not found: ${SCENARIO_ENDPOINTS_BIN}"
    [[ -x "${SCENARIO_CALLER_BIN}" ]] ||
        die "scenario caller binary not found: ${SCENARIO_CALLER_BIN}"
    log_info "binaries: ${candidate}"
}

start_scenario_providers() {
    local endpoints_log="${RUN_DIR}/scenario-endpoints.log"
    local endpoints_pid
    local debug_args=()
    if [[ "${DEBUG}" == "true" ]]; then
        debug_args=(-debug)
    fi

    start_process scenario-endpoints "${endpoints_log}" \
        "${SCENARIO_ENDPOINTS_BIN}" \
        -server "${POLARIS_SERVER}" \
        -polaris-port "${POLARIS_GRPC_PORT}" \
        -namespace "${NAMESPACE}" \
        -agent-service "${AGENT_SERVICE}" \
        -mcp-service "${MCP_SERVICE}" \
        -mcp-version "${MCP_CONTRACT_VERSION}" \
        -host "${HOST}" \
        -registration-port 1 \
        -timeout "${CALL_TIMEOUT}" \
        ${debug_args[@]+"${debug_args[@]}"}
    endpoints_pid="${PROCESS_PIDS[${#PROCESS_PIDS[@]} - 1]}"

    wait_for_log scenario-endpoints "${endpoints_pid}" "${endpoints_log}" \
        "scenario endpoints ready" ||
        die "scenario endpoints failed to start"
    wait_for_instance "${AGENT_SERVICE}" ai-agent-name "${endpoints_pid}"
    wait_for_instance "${MCP_SERVICE}" mcp-server-name "${endpoints_pid}"
    wait_for_mcp_contract
}

start_scenario_caller() {
    local caller_log="${RUN_DIR}/scenario-caller.log"
    local caller_pid
    start_process scenario-caller "${caller_log}" \
        "${SCENARIO_CALLER_BIN}" \
        -config "${CONFIG_FILE}" \
        -namespace "${NAMESPACE}" \
        -agent-service "${AGENT_SERVICE}" \
        -mcp-service "${MCP_SERVICE}" \
        -timeout "${CALL_TIMEOUT}"
    caller_pid="${PROCESS_PIDS[${#PROCESS_PIDS[@]} - 1]}"
    wait_for_log scenario-caller "${caller_pid}" "${caller_log}" "Calls completed" ||
        die "scenario caller failed before completing calls"
}

verify_series_counts() {
    local file="$1"
    local service="$2"
    local instance_type="$3"
    local method="$4"
    local tool="$5"
    local result="$6"
    local code="$7"
    local require_type="$8"
    local expected_total="$9"
    local expected_success="${10}"
    local expected_4xx="${11}"
    local expected_5xx="${12}"
    local duration_mode="${13}"
    local sum max min

    assert_metric_exact "${file}" upstream_rq_total "${service}" \
        "${instance_type}" "${method}" "${tool}" "${result}" "${code}" \
        "${require_type}" "${expected_total}" || return 1
    assert_metric_exact "${file}" upstream_rq_success "${service}" \
        "${instance_type}" "${method}" "${tool}" "${result}" "${code}" \
        "${require_type}" "${expected_success}" || return 1
    assert_metric_exact "${file}" upstream_rq_4xx "${service}" \
        "${instance_type}" "${method}" "${tool}" "${result}" "${code}" \
        "${require_type}" "${expected_4xx}" || return 1
    assert_metric_exact "${file}" upstream_rq_5xx "${service}" \
        "${instance_type}" "${method}" "${tool}" "${result}" "${code}" \
        "${require_type}" "${expected_5xx}" || return 1

    sum="$(metric_value "${file}" upstream_rq_timeout "${service}" \
        "${instance_type}" "${method}" "${tool}" "${result}" "${code}" \
        "${require_type}")" || return 1
    max="$(metric_value "${file}" upstream_rq_max_timeout "${service}" \
        "${instance_type}" "${method}" "${tool}" "${result}" "${code}" \
        "${require_type}")" || return 1
    min="$(metric_value "${file}" upstream_rq_min_timeout "${service}" \
        "${instance_type}" "${method}" "${tool}" "${result}" "${code}" \
        "${require_type}")" || return 1

    case "${duration_mode}" in
        single)
            awk -v sum="${sum}" -v max="${max}" -v min="${min}" '
                BEGIN {
                    exit !((min + 0) > 0 &&
                        (sum + 0) == (max + 0) &&
                        (max + 0) == (min + 0))
                }
            ' || {
                log_err "single-call duration mismatch for ${service}/${method}/${tool}: sum=${sum} max=${max} min=${min}"
                return 1
            }
            ;;
        multi)
            awk -v sum="${sum}" -v max="${max}" -v min="${min}" '
                BEGIN {
                    exit !((min + 0) > 0 &&
                        (max + 0) > (min + 0) &&
                        (sum + 0) > (max + 0) &&
                        (sum + 0) >= ((max + 0) + (min + 0)))
                }
            ' || {
                log_err "multi-call duration mismatch for ${service}/${method}/${tool}: sum=${sum} max=${max} min=${min}"
                return 1
            }
            ;;
        *)
            log_err "unknown duration mode: ${duration_mode}"
            return 1
            ;;
    esac
}

verify_mixed_agent_series() {
    local file="$1"
    local require_type="$2"
    verify_series_counts "${file}" "${AGENT_SERVICE}" agent SendMessage "" \
        success 0 "${require_type}" 2 2 0 0 multi || return 1
    verify_series_counts "${file}" "${AGENT_SERVICE}" agent SendMessage "" \
        fail 403 "${require_type}" 1 0 1 0 single || return 1
    verify_series_counts "${file}" "${AGENT_SERVICE}" agent SendMessage "" \
        fail 503 "${require_type}" 1 0 0 1 single || return 1
    verify_series_counts "${file}" "${AGENT_SERVICE}" agent SendStreamingMessage "" \
        success 0 "${require_type}" 1 1 0 0 single || return 1
}

verify_mixed_mcp_series() {
    local file="$1"
    local require_type="$2"
    verify_series_counts "${file}" "${MCP_SERVICE}" mcp tools/call search \
        success 0 "${require_type}" 2 2 0 0 multi || return 1
    verify_series_counts "${file}" "${MCP_SERVICE}" mcp tools/call search \
        fail 403 "${require_type}" 1 0 1 0 single || return 1
    verify_series_counts "${file}" "${MCP_SERVICE}" mcp tools/call search \
        fail 503 "${require_type}" 1 0 0 1 single || return 1
    verify_series_counts "${file}" "${MCP_SERVICE}" mcp tools/call lookup \
        fail -1 "${require_type}" 1 0 0 0 single || return 1
}

verify_mixed_pull_metrics() {
    local file="$1"
    local total_lines all_lines
    total_lines="$(grep -c '^upstream_rq_total{' "${file}" || true)"
    all_lines="$(grep -c '^upstream_rq_' "${file}" || true)"
    [[ "${total_lines}" == "8" ]] || {
        log_err "mixed pull metrics contain ${total_lines} call series, want 8"
        return 1
    }
    [[ "${all_lines}" == "56" ]] || {
        log_err "mixed pull metrics contain ${all_lines} call samples, want 56"
        return 1
    }
    verify_mixed_agent_series "${file}" true || return 1
    verify_mixed_mcp_series "${file}" true || return 1
}

verify_mixed_push_metrics() {
    local file="$1"
    local instance_type="$2"
    local total_lines all_lines
    total_lines="$(grep -c '^upstream_rq_total{' "${file}" || true)"
    all_lines="$(grep -c '^upstream_rq_' "${file}" || true)"
    [[ "${total_lines}" == "4" ]] || {
        log_err "mixed ${instance_type} push group contains ${total_lines} call series, want 4"
        return 1
    }
    [[ "${all_lines}" == "28" ]] || {
        log_err "mixed ${instance_type} push group contains ${all_lines} call samples, want 28"
        return 1
    }
    if [[ "${instance_type}" == "agent" ]]; then
        verify_mixed_agent_series "${file}" false || return 1
    else
        verify_mixed_mcp_series "${file}" false || return 1
    fi
}
