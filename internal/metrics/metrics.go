/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package metrics

import (
	"time"

	"trpc.group/trpc-go/trpc-go/metrics"
)

const agentPolarisMetricsKey = "trpc_agent_polaris"

// ReportInvalidAgentInstance reports an invalid A2A instance.
func ReportInvalidAgentInstance(namespace, service, instanceID string) {
	reportAgentResolverMetric("invalid_instance", namespace, service, instanceID)
}

// ReportAgentDiscoveryFallback reports a discovery fallback.
func ReportAgentDiscoveryFallback(namespace, service string) {
	reportAgentResolverMetric("discovery_fallback", namespace, service, "")
}

// ReportMCPSessionCleanupFailure counts failed MCP session termination requests.
func ReportMCPSessionCleanupFailure(namespace, service string) {
	dimensions := []*metrics.Dimension{
		{Name: "namespace", Value: namespace},
		{Name: "service", Value: service},
	}
	indices := []*metrics.Metrics{
		metrics.NewMetrics("trpc.AgentPolarisMCP.session_cleanup_failure", 1, metrics.PolicySUM),
	}
	_ = metrics.ReportMultiDimensionMetricsX(agentPolarisMetricsKey, dimensions, indices)
}

// ReportAutoDiscoverySearch counts one dynamic Agent catalog search.
func ReportAutoDiscoverySearch(namespace, outcome string) {
	reportAutoDiscoveryMetric("search", namespace, outcome)
}

// ReportAutoDiscoveryStaticMatch counts a run whose static target took priority.
func ReportAutoDiscoveryStaticMatch(namespace string) {
	reportAutoDiscoveryMetric("static_match", namespace, "matched")
}

// ReportAutoDiscoveryInvocation counts one selected Agent invocation outcome.
func ReportAutoDiscoveryInvocation(namespace, outcome string) {
	reportAutoDiscoveryMetric("invocation", namespace, outcome)
}

// ReportAutoDiscoveryHit counts the first successful invocation for a search.
func ReportAutoDiscoveryHit(namespace string) {
	reportAutoDiscoveryMetric("hit", namespace, "success")
}

// ReportAutoDiscoveryFallback counts one attempted fallback and its reason.
func ReportAutoDiscoveryFallback(namespace, reason string) {
	reportAutoDiscoveryMetric("fallback", namespace, reason)
}

// ReportAutoDiscoveryHopLimit counts one rejected call at the hop limit.
func ReportAutoDiscoveryHopLimit(namespace string) {
	reportAutoDiscoveryMetric("hop_limit", namespace, "rejected")
}

func reportAutoDiscoveryMetric(name, namespace, outcome string) {
	dimensions := []*metrics.Dimension{
		{Name: "namespace", Value: namespace},
		{Name: "outcome", Value: outcome},
	}
	indices := []*metrics.Metrics{
		metrics.NewMetrics("trpc.AgentPolarisAutoDiscovery."+name, 1, metrics.PolicySUM),
	}
	_ = metrics.ReportMultiDimensionMetricsX(agentPolarisMetricsKey, dimensions, indices)
}

// ReportAutoDiscoveryDuration records milliseconds spent in one discovery stage.
func ReportAutoDiscoveryDuration(namespace, stage string, elapsed time.Duration) {
	dimensions := []*metrics.Dimension{
		{Name: "namespace", Value: namespace},
		{Name: "stage", Value: stage},
	}
	indices := []*metrics.Metrics{
		metrics.NewMetrics("trpc.AgentPolarisAutoDiscovery.duration_ms",
			float64(elapsed)/float64(time.Millisecond), metrics.PolicyHistogram),
	}
	_ = metrics.ReportMultiDimensionMetricsX(agentPolarisMetricsKey, dimensions, indices)
}

func reportAgentResolverMetric(name, namespace, service, instanceID string) {
	dimensions := []*metrics.Dimension{
		{Name: "namespace", Value: namespace},
		{Name: "service", Value: service},
		{Name: "instance", Value: instanceID},
	}
	indices := []*metrics.Metrics{
		metrics.NewMetrics("trpc.AgentPolarisResolver."+name, 1, metrics.PolicySUM),
	}
	_ = metrics.ReportMultiDimensionMetricsX(agentPolarisMetricsKey, dimensions, indices)
}
