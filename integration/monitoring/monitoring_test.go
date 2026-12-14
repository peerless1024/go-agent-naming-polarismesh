/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package monitoring_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/plugin/common"
	"github.com/polarismesh/polaris-go/pkg/plugin/metrics"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
	adapternaming "trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

type labels struct {
	namespace, service, instance, instanceType, method, tool, result, code string
}

type sample struct {
	name string
	labels
}

type callRecord struct {
	delayNS     int64
	httpStatus  int
	completedAt time.Time
}

// delayRecorder keeps the durations supplied to the SDK so that Pull can
// verify total, max, and min exactly without assuming an HTTP round-trip time.
type delayRecorder struct {
	api.ConsumerAPI
	mu      sync.Mutex
	records map[labels][]callRecord
}

func (r *delayRecorder) UpdateServiceCallResult(req *api.ServiceCallResult) error {
	if err := r.ConsumerAPI.UpdateServiceCallResult(req); err != nil {
		return err
	}
	instance := req.GetCalledInstance()
	var code string
	if value := req.GetRetCode(); value != nil {
		code = strconv.Itoa(int(*value))
	}
	var delayNS int64
	if value := req.GetDelay(); value != nil {
		delayNS = value.Nanoseconds()
	}
	key := labels{
		instance.GetNamespace(), instance.GetService(), fmt.Sprintf("%s:%d", instance.GetHost(), instance.GetPort()),
		string(req.GetInstanceType()), req.GetMethod(), req.GetToolName(), string(req.GetRetStatus()), code,
	}
	r.mu.Lock()
	r.records[key] = append(r.records[key], callRecord{
		delayNS:     delayNS,
		httpStatus:  req.GetHTTPStatus(),
		completedAt: req.GetCompletedAt(),
	})
	r.mu.Unlock()
	return nil
}

func TestPullCallMetrics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	endpoints := startEndpoints(t)
	sdk := newSDK(t, endpoints.discovery, "pull", "")
	consumer := &delayRecorder{
		ConsumerAPI: api.NewConsumerAPIByContext(sdk),
		records:     make(map[labels][]callRecord),
	}
	remote, pool := discoverClients(t, ctx, consumer)
	for i := 0; i < 2; i++ {
		reply, err := invokeAgent(ctx, remote, false, "hello")
		require.NoError(t, err)
		require.Equal(t, "monitoring reply", reply)
	}
	reply, err := invokeAgent(ctx, remote, true, "hello")
	require.NoError(t, err)
	require.Equal(t, "monitoring reply", reply)
	_, err = invokeAgent(ctx, remote, false, "forbidden")
	require.ErrorContains(t, err, "403")

	for _, tool := range []string{"search", "lookup"} {
		result, err := callTool(ctx, pool, tool, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.False(t, result.IsError)
	}
	for _, status := range []string{"forbidden", "unavailable"} {
		_, err := callTool(ctx, pool, "search", status)
		require.Error(t, err)
	}
	result, err := callTool(ctx, pool, "lookup", "tool-error")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.IsError)

	expected := expectedSamples(t, endpoints, consumer)
	reporter, err := sdk.GetPlugins().GetPlugin(common.TypeStatReporter, polarisprom.PluginName)
	require.NoError(t, err)
	stats := reporter.(statreporter.StatReporter)
	httpClient := &http.Client{Timeout: time.Second}
	t.Cleanup(httpClient.CloseIdleConnections)
	require.NoError(t, harness.Eventually(ctx, 5*time.Second, 25*time.Millisecond, func() error {
		info := stats.Info()
		if info.Port == 0 {
			return fmt.Errorf("Polaris /metrics listener has not started")
		}
		address := fmt.Sprintf("http://%s:%d/metrics", loopback, info.Port)
		got, err := scrape(ctx, httpClient, address)
		if err != nil {
			return err
		}
		return compareSamples(got, expected)
	}))
}

func expectedSamples(t *testing.T, ep endpoints, recorder *delayRecorder) map[sample]float64 {
	t.Helper()
	counts := map[labels]int{
		{namespace, agentService, ep.agent, "agent", "SendMessage", "", "success", "0"}:          2,
		{namespace, agentService, ep.agent, "agent", "SendStreamingMessage", "", "success", "0"}: 1,
		{namespace, agentService, ep.agent, "agent", "SendMessage", "", "fail", "403"}:           1,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "search", "success", "0"}:           1,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "lookup", "success", "0"}:           1,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "search", "fail", "403"}:            1,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "search", "fail", "503"}:            1,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "lookup", "fail", "-1"}:             1,
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	require.Len(t, recorder.records, len(counts), "discovery, initialization and tools/list must not report calls")
	expected := make(map[sample]float64)
	for key, count := range counts {
		records := recorder.records[key]
		require.Len(t, records, count, "%+v", key)
		var sumNS, maximumNS, minimumNS int64
		var status4xx, status5xx int
		for i, record := range records {
			require.GreaterOrEqual(t, record.delayNS, responseDelay.Nanoseconds(), "%+v", key)
			require.False(t, record.completedAt.IsZero(), "%+v", key)
			if i == 0 {
				maximumNS, minimumNS = record.delayNS, record.delayNS
			} else {
				maximumNS = max(maximumNS, record.delayNS)
				minimumNS = min(minimumNS, record.delayNS)
			}
			sumNS += record.delayNS
			switch {
			case record.httpStatus >= 400 && record.httpStatus <= 499:
				status4xx++
			case record.httpStatus >= 500 && record.httpStatus <= 599:
				status5xx++
			}
		}
		success := 0
		if key.result == "success" {
			success = count
		}
		expected[sample{"upstream_rq_total", key}] = float64(count)
		expected[sample{"upstream_rq_success", key}] = float64(success)
		expected[sample{"upstream_rq_4xx", key}] = float64(status4xx)
		expected[sample{"upstream_rq_5xx", key}] = float64(status5xx)
		expected[sample{"upstream_rq_timeout", key}] = durationMillis(sumNS)
		expected[sample{"upstream_rq_max_timeout", key}] = durationMillis(maximumNS)
		expected[sample{"upstream_rq_min_timeout", key}] = durationMillis(minimumNS)
	}
	return expected
}

func durationMillis(ns int64) float64 {
	return float64(ns) / float64(time.Millisecond)
}

func scrape(ctx context.Context, client *http.Client, address string) (map[sample]float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET /metrics: %s", resp.Status)
	}
	var parser expfmt.TextParser
	families, err := parser.TextToMetricFamilies(resp.Body)
	if err != nil {
		return nil, err
	}
	samples := make(map[sample]float64)
	for name, family := range families {
		if !strings.HasPrefix(name, "upstream_rq_") {
			continue
		}
		for _, metric := range family.GetMetric() {
			values := make(map[string]string)
			for _, label := range metric.GetLabel() {
				values[label.GetName()] = label.GetValue()
			}
			tool, ok := values["callee_tool"]
			if !ok {
				return nil, fmt.Errorf("%s sample is missing callee_tool label", name)
			}
			key := sample{name, labels{
				values["callee_namespace"], values["callee_service"], values["callee_instance"],
				values["callee_instance_type"], values["callee_method"], tool, values["callee_result"], values["callee_result_code"],
			}}
			if _, exists := samples[key]; exists || metric.GetGauge() == nil {
				return nil, fmt.Errorf("expected one gauge for %+v", key)
			}
			samples[key] = metric.GetGauge().GetValue()
		}
	}
	return samples, nil
}

func compareSamples(got, want map[sample]float64) error {
	for key, expected := range want {
		if value, ok := got[key]; !ok || value != expected {
			return fmt.Errorf("sample %+v: got %g (present=%t), want %g", key, value, ok, expected)
		}
	}
	if len(got) != len(want) {
		return fmt.Errorf("/metrics has %d call samples, want %d: %+v", len(got), len(want), got)
	}
	return nil
}

func TestPushCallMetrics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	endpoints := startEndpoints(t)
	received := make(chan pushBatchRequest, 4)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			// SDK cleanup deletes the v1 grouping key; it is not a batch delivery.
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil || len(body) == 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			if err := http.NewResponseController(w).Flush(); err != nil {
				return
			}
			if !strings.HasPrefix(r.URL.Path, "/metrics/job/polaris-client/callee_instance_type/") {
				return
			}
			select {
			case received <- pushBatchRequest{path: r.URL.Path, headers: r.Header.Clone(), body: body}:
			default:
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(gateway.Close)

	sdk := newSDK(t, endpoints.discovery, "push", gateway.URL)
	consumer := &delayRecorder{
		ConsumerAPI: api.NewConsumerAPIByContext(sdk),
		records:     make(map[labels][]callRecord),
	}
	remote, pool := discoverClients(t, ctx, consumer)
	_, err := invokeAgent(ctx, remote, false, "hello")
	require.NoError(t, err)
	result, err := callTool(ctx, pool, "search", "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, result.IsError)

	batches := map[string]pushBatchRequest{}
	for len(batches) < 2 {
		select {
		case batch := <-received:
			batches[batch.path] = batch
		case <-time.After(5 * time.Second):
			t.Fatalf("v2 receiver accepted %d batches, want MCP and Agent", len(batches))
		}
	}
	require.Contains(t, batches, "/metrics/job/polaris-client/callee_instance_type/mcp")
	require.Contains(t, batches, "/metrics/job/polaris-client/callee_instance_type/agent")
	mcpBatch := batches["/metrics/job/polaris-client/callee_instance_type/mcp"]
	agentBatch := batches["/metrics/job/polaris-client/callee_instance_type/agent"]
	requireV2Batch(t, mcpBatch, sdk.GetValueContext().GetClientId(), mcpService, "search",
		recordedCompletedMinute(t, consumer, labels{
			namespace, mcpService, endpoints.mcp, "mcp", "tools/call", "search", "success", "0",
		}))
	requireV2Batch(t, agentBatch, sdk.GetValueContext().GetClientId(), agentService, "",
		recordedCompletedMinute(t, consumer, labels{
			namespace, agentService, endpoints.agent, "agent", "SendMessage", "", "success", "0",
		}))
	t.Logf("Pushgateway receiver accepted v2 MCP and Agent batches")
}

type pushBatchRequest struct {
	path    string
	headers http.Header
	body    []byte
}

func recordedCompletedMinute(t *testing.T, recorder *delayRecorder, key labels) string {
	t.Helper()
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	records := recorder.records[key]
	require.Len(t, records, 1, "%+v", key)
	require.False(t, records[0].completedAt.IsZero(), "%+v", key)
	return strconv.FormatInt(records[0].completedAt.UTC().Truncate(time.Minute).Unix(), 10)
}

func requireV2Batch(t *testing.T, batch pushBatchRequest, sdkContextID, service, tool, completedMinute string) {
	t.Helper()
	require.Equal(t, "2", batch.headers.Get("X-Polaris-Metrics-Version"))
	require.Equal(t, sdkContextID, batch.headers.Get("X-Polaris-Metrics-SDK-Context-ID"))
	require.NotEmpty(t, batch.headers.Get("X-Polaris-Metrics-Batch-ID"))
	require.Equal(t, completedMinute, batch.headers.Get("X-Polaris-Metrics-Completed-Minute"))
	require.Equal(t, "text/plain; version=0.0.4; charset=utf-8", batch.headers.Get("Content-Type"))
	require.Contains(t, string(batch.body), "# TYPE upstream_rq_total gauge")
	require.NotContains(t, string(batch.body), "callee_instance_type=")
	require.NotContains(t, string(batch.body), "metric_name=")

	var parser expfmt.TextParser
	families, err := parser.TextToMetricFamilies(bytes.NewReader(batch.body))
	require.NoError(t, err)
	for _, name := range []string{
		"upstream_rq_total", "upstream_rq_success", "upstream_rq_4xx", "upstream_rq_5xx",
		"upstream_rq_timeout", "upstream_rq_max_timeout", "upstream_rq_min_timeout",
	} {
		family, ok := families[name]
		require.True(t, ok, "%s missing from %s", name, batch.path)
		require.Equal(t, dto.MetricType_GAUGE, family.GetType(), name)
		require.Len(t, family.GetMetric(), 1, name)
		metric := family.GetMetric()[0]
		values := map[string]string{}
		for _, label := range metric.GetLabel() {
			values[label.GetName()] = label.GetValue()
		}
		require.Equal(t, service, values["callee_service"], name)
		require.Equal(t, tool, values["callee_tool"], name)
		require.NotContains(t, values, "callee_instance_type", name)
		require.NotContains(t, values, "metric_name", name)
		require.NotNil(t, metric.GetGauge(), name)
	}
	require.Equal(t, float64(1), families["upstream_rq_total"].GetMetric()[0].GetGauge().GetValue())
	require.Equal(t, float64(1), families["upstream_rq_success"].GetMetric()[0].GetGauge().GetValue())
	require.Equal(t, float64(0), families["upstream_rq_4xx"].GetMetric()[0].GetGauge().GetValue())
	require.Equal(t, float64(0), families["upstream_rq_5xx"].GetMetric()[0].GetGauge().GetValue())
}

func discoverClients(t *testing.T, ctx context.Context, consumer api.ConsumerAPI) (agent.Agent, *adaptermcp.Pool) {
	t.Helper()
	resolver := adapternaming.NewResolver(adapternaming.ResolverOptions{
		Namespace: namespace, Service: agentService, Timeout: callTimeout, Lister: consumer,
		ProtocolBinding: protocol.ProtocolBindingHTTPJSON,
	})
	t.Cleanup(func() { _ = resolver.Close() })
	remote, err := resolver.NewRemoteAgent(ctx, "monitoring-caller", harness.ClientFactory(callTimeout, false))
	require.NoError(t, err)

	cfg := adaptermcp.DefaultConfig()
	cfg.Namespace, cfg.Service = namespace, mcpService
	cfg.Timeout = callTimeout
	cfg.ProtocolVersion = trpcmcp.ProtocolVersion_2025_03_26
	pool, err := adaptermcp.NewPool(adaptermcp.PoolConfig{
		Config: cfg, Consumer: consumer, Reporter: consumer, ClientFactory: connectAndListTools,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	instances, err := pool.Refresh(ctx)
	require.NoError(t, err)
	require.Len(t, instances.Added, 1)
	return remote, pool
}

func invokeAgent(ctx context.Context, remote agent.Agent, streaming bool, message string) (string, error) {
	invocation := harness.Invocation(message)
	invocation.RunOptions.Stream = &streaming
	events, err := remote.Run(ctx, invocation)
	if err != nil {
		return "", err
	}
	reply, _, err := harness.Collect(ctx, events)
	return reply, err
}

func callTool(ctx context.Context, pool *adaptermcp.Pool, tool, status string) (*trpcmcp.CallToolResult, error) {
	return pool.CallTool(ctx, &trpcmcp.CallToolRequest{
		Params: trpcmcp.CallToolParams{Name: tool, Arguments: map[string]any{"status": status}},
	})
}
