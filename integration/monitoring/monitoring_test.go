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
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/plugin/common"
	"github.com/polarismesh/polaris-go/pkg/plugin/metrics"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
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
	namespace, service, instance, instanceType, method, result, code string
}

type sample struct {
	name string
	labels
}

// delayRecorder keeps the durations supplied to the SDK so that Pull can
// verify average and max exactly without assuming an HTTP round-trip time.
type delayRecorder struct {
	api.ConsumerAPI
	mu     sync.Mutex
	delays map[labels][]float64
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
	var delay float64
	if value := req.GetDelay(); value != nil {
		delay = float64(value.Milliseconds())
	}
	key := labels{
		instance.GetNamespace(), instance.GetService(), fmt.Sprintf("%s:%d", instance.GetHost(), instance.GetPort()),
		string(req.GetInstanceType()), req.GetMethod(), string(req.GetRetStatus()), code,
	}
	r.mu.Lock()
	r.delays[key] = append(r.delays[key], delay)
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
		delays:      make(map[labels][]float64),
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
		{namespace, agentService, ep.agent, "a2a", "SendMessage", "success", "0"}:          2,
		{namespace, agentService, ep.agent, "a2a", "SendStreamingMessage", "success", "0"}: 1,
		{namespace, agentService, ep.agent, "a2a", "SendMessage", "fail", "403"}:           1,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "success", "0"}:               2,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "fail", "403"}:                1,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "fail", "503"}:                1,
		{namespace, mcpService, ep.mcp, "mcp", "tools/call", "fail", "-1"}:                 1,
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	require.Len(t, recorder.delays, len(counts), "discovery, initialization and tools/list must not report calls")
	expected := make(map[sample]float64)
	for key, count := range counts {
		delays := recorder.delays[key]
		require.Len(t, delays, count, "%+v", key)
		var sum, maximum float64
		for _, delay := range delays {
			require.GreaterOrEqual(t, delay, float64(responseDelay.Milliseconds()), "%+v", key)
			sum += delay
			maximum = max(maximum, delay)
		}
		success := 0
		if key.result == "success" {
			success = count
		}
		expected[sample{"upstream_rq_total", key}] = float64(count)
		expected[sample{"upstream_rq_success", key}] = float64(success)
		expected[sample{"upstream_rq_timeout", key}] = sum / float64(count)
		expected[sample{"upstream_rq_max_timeout", key}] = maximum
	}
	return expected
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
			key := sample{name, labels{
				values["callee_namespace"], values["callee_service"], values["callee_instance"],
				values["callee_instance_type"], values["callee_method"], values["callee_result"], values["callee_result_code"],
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
	received := make(chan string, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			// SDK cleanup deletes the grouping key; it is not a successful push.
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPut:
			size, err := io.Copy(io.Discard, r.Body)
			if err != nil || size == 0 || !strings.HasPrefix(r.URL.Path, "/metrics/job/polaris-client/instance/") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			if err := http.NewResponseController(w).Flush(); err != nil {
				return
			}
			select {
			case received <- r.URL.EscapedPath():
			default:
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(gateway.Close)

	sdk := newSDK(t, endpoints.discovery, "push", gateway.URL)
	remote, pool := discoverClients(t, ctx, api.NewConsumerAPIByContext(sdk))
	_, err := invokeAgent(ctx, remote, false, "hello")
	require.NoError(t, err)
	result, err := callTool(ctx, pool, "search", "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, result.IsError)

	select {
	case path := <-received:
		require.Equal(t, "/metrics/job/polaris-client/instance/"+url.QueryEscape(sdk.GetValueContext().GetClientId()), path)
		t.Logf("Pushgateway receiver accepted PUT %s (HTTP 202)", path)
	case <-time.After(5 * time.Second):
		t.Fatal("Pushgateway receiver did not accept a non-empty SDK push")
	}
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
