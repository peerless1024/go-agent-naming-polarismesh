/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package metrics

import "trpc.group/trpc-go/trpc-go/metrics"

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

// ReportAutoDiscoveryInvocation counts one selected Agent invocation outcome.
func ReportAutoDiscoveryInvocation(namespace, outcome string) {
	reportAutoDiscoveryMetric("invocation", namespace, outcome)
}

// ReportAutoDiscoveryHit counts one successful invocation of a searched candidate.
func ReportAutoDiscoveryHit(namespace string) {
	reportAutoDiscoveryMetric("hit", namespace, "success")
}

// ReportAutoDiscoveryFallback counts one fallback to a statically configured Agent.
func ReportAutoDiscoveryFallback(namespace string) {
	reportAutoDiscoveryMetric("fallback", namespace, "static")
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
