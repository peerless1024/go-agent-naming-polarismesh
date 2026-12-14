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
	"errors"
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
	"github.com/polarismesh/polaris-go/pkg/model"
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
	remote, pool, closeClients := discoverClients(t, ctx, consumer)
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

	closeClients()
	pullExpectations := map[labels]sampleExpectation{
		{namespace, agentService, endpoints.agent, "agent", "SendMessage", "", "success", "0"}:          {2, http.StatusOK},
		{namespace, agentService, endpoints.agent, "agent", "SendStreamingMessage", "", "success", "0"}: {1, http.StatusOK},
		{namespace, agentService, endpoints.agent, "agent", "SendMessage", "", "fail", "403"}:           {1, http.StatusForbidden},
		{namespace, mcpService, endpoints.mcp, "mcp", "tools/call", "search", "success", "0"}:           {1, http.StatusOK},
		{namespace, mcpService, endpoints.mcp, "mcp", "tools/call", "lookup", "success", "0"}:           {1, http.StatusOK},
		{namespace, mcpService, endpoints.mcp, "mcp", "tools/call", "search", "fail", "403"}:            {1, http.StatusForbidden},
		{namespace, mcpService, endpoints.mcp, "mcp", "tools/call", "search", "fail", "503"}:            {1, http.StatusServiceUnavailable},
		{namespace, mcpService, endpoints.mcp, "mcp", "tools/call", "lookup", "fail", "-1"}:             {1, http.StatusOK},
	}
	expected := expectedSamples(t, consumer.snapshot(), pullExpectations)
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

type sampleExpectation struct {
	count, httpStatus int
}

func (r *delayRecorder) snapshot() map[labels][]callRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	records := make(map[labels][]callRecord, len(r.records))
	for key, calls := range r.records {
		records[key] = append([]callRecord(nil), calls...)
	}
	return records
}

func expectedSamples(
	t *testing.T, records map[labels][]callRecord, expectations map[labels]sampleExpectation,
) map[sample]float64 {
	t.Helper()
	require.Len(t, records, len(expectations), "discovery, initialization and tools/list must not report calls")
	expected := make(map[sample]float64)
	for key, want := range expectations {
		require.Len(t, records[key], want.count, "%+v", key)
		var sumNS, maximumNS, minimumNS int64
		var status4xx, status5xx int
		for i, record := range records[key] {
			require.Equal(t, want.httpStatus, record.httpStatus, "%+v", key)
			require.GreaterOrEqual(t, record.delayNS, responseDelay.Nanoseconds(), "%+v", key)
			require.False(t, record.completedAt.IsZero(), "%+v", key)
			if i == 0 {
				maximumNS, minimumNS = record.delayNS, record.delayNS
			} else {
				maximumNS = max(maximumNS, record.delayNS)
				minimumNS = min(minimumNS, record.delayNS)
			}
			sumNS += record.delayNS
		}
		switch {
		case want.httpStatus >= 400 && want.httpStatus <= 499:
			status4xx = want.count
		case want.httpStatus >= 500 && want.httpStatus <= 599:
			status5xx = want.count
		}
		success := 0
		if key.result == "success" {
			success = want.count
		}
		expected[sample{"upstream_rq_total", key}] = float64(want.count)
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
	received := make(chan pushBatchRequest, 16)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			// SDK cleanup deletes the v1 grouping key; it is not a batch delivery.
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(body) > 0 {
				path := r.URL.Path
				// The monitoring relay accepts the published SDK's original v2 URL
				// and forwards both SDK versions to the durable gateway endpoint.
				if r.Header.Get("X-Polaris-Metrics-Version") == "2" {
					const oldPath = "/metrics/job/polaris-client/callee_instance_type/"
					if strings.HasPrefix(path, oldPath) {
						path = "/metrics/v2/job/polaris-client/callee_instance_type/" + strings.TrimPrefix(path, oldPath)
					}
				}
				select {
				case received <- pushBatchRequest{path: path, headers: r.Header.Clone(), body: body}:
				default:
					t.Error("Pushgateway test fixture ran out of capture space")
				}
			}
			w.Header().Set("X-Polaris-Metrics-Accepted-Batch-ID", r.Header.Get("X-Polaris-Metrics-Batch-ID"))
			w.WriteHeader(http.StatusAccepted)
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
	remote, pool, closeClients := discoverClients(t, ctx, consumer)
	// Start both MCP calls away from the completion-minute boundary.
	require.NoError(t, harness.Eventually(ctx, sdkInterval, 20*time.Millisecond, func() error {
		if remaining := time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)); remaining < time.Second {
			return fmt.Errorf("only %s left in the current completion minute", remaining)
		}
		return nil
	}))
	for _, status := range []string{"", "slow"} {
		result, err := callTool(ctx, pool, "search", status)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.False(t, result.IsError)
	}
	_, err := invokeAgent(ctx, remote, false, "hello")
	require.NoError(t, err)
	invokeMicroservice(t, ctx, consumer)
	closeClients()

	sdkContextID := sdk.GetValueContext().GetClientId()
	legacyPath := "/metrics/job/polaris-client/instance/" + sdkContextID
	mcpKey := labels{namespace, mcpService, endpoints.mcp, "mcp", "tools/call", "search", "success", "0"}
	agentKey := labels{namespace, agentService, endpoints.agent, "agent", "SendMessage", "", "success", "0"}
	microKey := labels{namespace, microservice, endpoints.micro, "microservice", "ping", "", "success", "0"}
	records := consumer.snapshot()
	require.Len(t, records, 3)
	require.Len(t, records[agentKey], 1)
	require.Len(t, records[microKey], 1)
	require.Equal(t, http.StatusNoContent, records[microKey][0].httpStatus)
	require.Len(t, records[mcpKey], 2)
	require.NotEqual(t, records[mcpKey][0].delayNS, records[mcpKey][1].delayNS)

	batches := map[string]pushBatchRequest{}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for len(batches) < 3 {
		select {
		case batch := <-received:
			batches[batch.path] = batch
		case <-timer.C:
			t.Fatalf("Pushgateway accepted %d nonempty batches, want MCP, Agent, and microservice", len(batches))
		}
	}
	require.Contains(t, batches, "/metrics/v2/job/polaris-client/callee_instance_type/mcp")
	require.Contains(t, batches, "/metrics/v2/job/polaris-client/callee_instance_type/agent")
	mcpBatch := batches["/metrics/v2/job/polaris-client/callee_instance_type/mcp"]
	agentBatch := batches["/metrics/v2/job/polaris-client/callee_instance_type/agent"]
	requireV2Batch(t, mcpBatch, sdkContextID, mcpKey, records[mcpKey])
	requireV2Batch(t, agentBatch, sdkContextID, agentKey, records[agentKey])
	require.Contains(t, batches, legacyPath)
	requireLegacyBatch(t, batches[legacyPath], microKey)
}

type pushBatchRequest struct {
	path    string
	headers http.Header
	body    []byte
}

func requireV2Batch(t *testing.T, batch pushBatchRequest, sdkContextID string, key labels, calls []callRecord) {
	t.Helper()
	require.NotEmpty(t, calls)
	completedMinute := calls[0].completedAt.UTC().Truncate(time.Minute)
	var sumNS, maxNS int64
	minNS := calls[0].delayNS
	for _, call := range calls {
		require.False(t, call.completedAt.IsZero())
		require.Equal(t, completedMinute, call.completedAt.UTC().Truncate(time.Minute))
		require.Equal(t, http.StatusOK, call.httpStatus)
		require.GreaterOrEqual(t, call.delayNS, responseDelay.Nanoseconds())
		sumNS += call.delayNS
		maxNS = max(maxNS, call.delayNS)
		minNS = min(minNS, call.delayNS)
	}
	require.Equal(t, "2", batch.headers.Get("X-Polaris-Metrics-Version"))
	require.Equal(t, sdkContextID, batch.headers.Get("X-Polaris-Metrics-SDK-Context-ID"))
	require.NotEmpty(t, batch.headers.Get("X-Polaris-Metrics-Batch-ID"))
	require.Equal(t, strconv.FormatInt(completedMinute.Unix(), 10), batch.headers.Get("X-Polaris-Metrics-Completed-Minute"))
	require.Equal(t, "text/plain; version=0.0.4; charset=utf-8", batch.headers.Get("Content-Type"))
	require.Contains(t, string(batch.body), "# TYPE upstream_rq_total gauge")
	require.NotContains(t, string(batch.body), "callee_instance_type=")
	require.NotContains(t, string(batch.body), "metric_name=")

	var parser expfmt.TextParser
	families, err := parser.TextToMetricFamilies(bytes.NewReader(batch.body))
	require.NoError(t, err)
	count := float64(len(calls))
	expected := map[string]float64{
		"upstream_rq_total": count, "upstream_rq_success": count, "upstream_rq_4xx": 0, "upstream_rq_5xx": 0,
		"upstream_rq_timeout": durationMillis(sumNS), "upstream_rq_max_timeout": durationMillis(maxNS),
		"upstream_rq_min_timeout": durationMillis(minNS),
	}
	require.Len(t, families, len(expected))
	for name, want := range expected {
		family, ok := families[name]
		require.True(t, ok, "%s missing from %s", name, batch.path)
		require.Equal(t, dto.MetricType_GAUGE, family.GetType(), name)
		require.Len(t, family.GetMetric(), 1, name)
		metric := family.GetMetric()[0]
		values := map[string]string{}
		for _, label := range metric.GetLabel() {
			values[label.GetName()] = label.GetValue()
		}
		require.Equal(t, key.service, values["callee_service"], name)
		require.Equal(t, key.method, values["callee_method"], name)
		require.Equal(t, key.instance, values["callee_instance"], name)
		require.Equal(t, key.namespace, values["callee_namespace"], name)
		require.Equal(t, key.result, values["callee_result"], name)
		require.Equal(t, key.code, values["callee_result_code"], name)
		require.Contains(t, values, "callee_tool", name)
		require.Equal(t, key.tool, values["callee_tool"], name)
		require.NotContains(t, values, "callee_instance_type", name)
		require.NotContains(t, values, "metric_name", name)
		require.NotNil(t, metric.GetGauge(), name)
		require.Equal(t, want, metric.GetGauge().GetValue(), name)
	}
}

func requireLegacyBatch(t *testing.T, batch pushBatchRequest, key labels) {
	t.Helper()
	require.Empty(t, batch.headers.Get("X-Polaris-Metrics-Version"))
	require.Empty(t, batch.headers.Get("X-Polaris-Metrics-SDK-Context-ID"))
	require.Empty(t, batch.headers.Get("X-Polaris-Metrics-Batch-ID"))
	require.Empty(t, batch.headers.Get("X-Polaris-Metrics-Completed-Minute"))
	format := expfmt.ResponseFormat(batch.headers)
	require.Equal(t, expfmt.FmtProtoDelim, format)
	decoder := expfmt.NewDecoder(bytes.NewReader(batch.body), format)
	found := false
	for {
		var family dto.MetricFamily
		err := decoder.Decode(&family)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		name := family.GetName()
		require.NotContains(t, []string{"upstream_rq_4xx", "upstream_rq_5xx", "upstream_rq_min_timeout"}, name)
		if !strings.HasPrefix(name, "upstream_rq_") {
			continue
		}
		require.Equal(t, dto.MetricType_GAUGE, family.GetType(), name)
		require.Len(t, family.GetMetric(), 1, name)
		metric := family.GetMetric()[0]
		values := map[string]string{}
		for _, label := range metric.GetLabel() {
			values[label.GetName()] = label.GetValue()
		}
		require.Equal(t, key.service, values["callee_service"], name)
		require.Equal(t, key.method, values["callee_method"], name)
		require.Equal(t, key.instance, values["callee_instance"], name)
		require.Equal(t, key.instanceType, values["callee_instance_type"], name)
		require.Contains(t, values, "callee_tool", name)
		require.Empty(t, values["callee_tool"], name)
		if name == "upstream_rq_total" {
			found = true
			require.Equal(t, float64(1), metric.GetGauge().GetValue())
		}
	}
	require.True(t, found, "legacy push must contain the microservice call total")
}

func invokeMicroservice(t *testing.T, ctx context.Context, consumer api.ConsumerAPI) {
	t.Helper()
	instances, err := consumer.GetInstances(&api.GetInstancesRequest{
		GetInstancesRequest: model.GetInstancesRequest{
			Namespace: namespace, Service: microservice, SkipRouteFilter: true,
		},
	})
	require.NoError(t, err)
	require.Len(t, instances.GetInstances(), 1)
	instance := instances.GetInstances()[0]
	address := fmt.Sprintf("http://%s:%d/ping", instance.GetHost(), instance.GetPort())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	require.NoError(t, err)
	client := &http.Client{Timeout: callTimeout}
	defer client.CloseIdleConnections()
	start := time.Now()
	resp, err := client.Do(req)
	delay := time.Since(start)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	retCode := int32(0)
	require.NoError(t, consumer.UpdateServiceCallResult(&api.ServiceCallResult{
		ServiceCallResult: model.ServiceCallResult{
			CalledInstance: instance, InstanceType: model.InstanceTypeMicroservice,
			Method: "ping", RetStatus: model.RetSuccess, RetCode: &retCode,
			HTTPStatus: resp.StatusCode, Timestamp: start, CompletedAt: start.Add(delay), Delay: &delay,
		},
	}))
}

func discoverClients(t *testing.T, ctx context.Context, consumer api.ConsumerAPI) (agent.Agent, *adaptermcp.Pool, func()) {
	t.Helper()
	resolver := adapternaming.NewResolver(adapternaming.ResolverOptions{
		Namespace: namespace, Service: agentService, Timeout: callTimeout, Lister: consumer,
		ProtocolBinding: protocol.ProtocolBindingHTTPJSON,
	})
	t.Cleanup(func() { require.NoError(t, resolver.Close()) })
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
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	instances, err := pool.Refresh(ctx)
	require.NoError(t, err)
	require.Len(t, instances.Added, 1)
	return remote, pool, func() {
		require.NoError(t, pool.Close())
		require.NoError(t, resolver.Close())
	}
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
