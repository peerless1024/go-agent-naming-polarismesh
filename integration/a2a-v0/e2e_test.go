//go:build integration

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package a2av0_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/polarismesh/polaris-go/pkg/plugin/common"
	statreporter "github.com/polarismesh/polaris-go/pkg/plugin/metrics"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
	"github.com/prometheus/common/expfmt"
	"github.com/stretchr/testify/require"
	a2aclientv0 "trpc.group/trpc-go/trpc-a2a-go/client"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	a2aagentv0 "trpc.group/trpc-go/trpc-agent-go/agent/a2aagent"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
	adapternaming "trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
)

const (
	v0ProtocolVersion = "0.2.5"
	v0PullInterval    = 2 * time.Second
)

type v0RPCRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Message struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"message"`
	} `json:"params"`
}

func (r v0RPCRequest) text() string {
	for _, part := range r.Params.Message.Parts {
		if part.Text != "" {
			return part.Text
		}
	}
	return ""
}

type v0CallKey struct {
	namespace, service, instance, instanceType, method, result, code string
}

type v0CallRecord struct {
	delayNS     int64
	httpStatus  int
	completedAt time.Time
}

type v0Recorder struct {
	api.ConsumerAPI
	mu      sync.Mutex
	records map[v0CallKey][]v0CallRecord
}

func (r *v0Recorder) UpdateServiceCallResult(req *api.ServiceCallResult) error {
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
	key := v0CallKey{
		namespace: instance.GetNamespace(), service: instance.GetService(),
		instance:     fmt.Sprintf("%s:%d", instance.GetHost(), instance.GetPort()),
		instanceType: string(req.GetInstanceType()), method: req.GetMethod(),
		result: string(req.GetRetStatus()), code: code,
	}
	r.mu.Lock()
	r.records[key] = append(r.records[key], v0CallRecord{
		delayNS: delayNS, httpStatus: req.GetHTTPStatus(), completedAt: req.GetCompletedAt(),
	})
	r.mu.Unlock()
	return nil
}

func (r *v0Recorder) snapshot() map[v0CallKey][]v0CallRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	records := make(map[v0CallKey][]v0CallRecord, len(r.records))
	for key, calls := range r.records {
		records[key] = append([]v0CallRecord(nil), calls...)
	}
	return records
}

func (r *v0Recorder) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, calls := range r.records {
		total += len(calls)
	}
	return total
}

func TestA2AV02RegistrationDiscoveryCallAndPullMonitoring(t *testing.T) {
	cfg := harness.Load(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	service := cfg.Unique("a2a-v0")
	if err := cfg.EnsureService(service, model.ServiceTypeAIAgent); err != nil {
		t.Fatalf("ensure AI_AGENT service: %v", err)
	}
	t.Cleanup(func() {
		if err := cfg.DeleteService(service, model.ServiceTypeAIAgent); err != nil {
			t.Logf("delete service %s: %v", service, err)
		}
	})

	host := cfg.LocalHost(t)
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	endpoint := "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/a2a"
	card := v0AgentCard(t, service, endpoint)
	server := &http.Server{Handler: newV0Handler(t, card), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = server.Shutdown(shutdown)
	})

	sdk, err := cfg.SDK(false, func(configuration polarisconfig.Configuration) {
		stats := configuration.GetGlobal().GetStatReporter()
		stats.SetEnable(true)
		stats.SetChain([]string{polarisprom.PluginName})
		if err := stats.SetPluginConfig(polarisprom.PluginName, &polarisprom.Config{
			Type: "pull", IP: "127.0.0.1", PortStr: "0", Interval: v0PullInterval, ReportVersion: 2,
		}); err != nil {
			t.Fatalf("configure Pull reporter: %v", err)
		}
	})
	if err != nil {
		t.Fatalf("create Polaris SDK: %v", err)
	}
	t.Cleanup(sdk.Destroy)

	providerConfig := adapterconfig.DefaultConfig()
	providerConfig.Namespace = cfg.Namespace
	providerConfig.ServiceName = service
	providerConfig.AgentName = service
	providerConfig.AgentVersion = "v1.0.0"
	providerConfig.A2AVersion = string(agentcard.SchemaVersionV03)
	providerConfig.AdvertiseHost = host
	providerConfig.AdvertisePort = port
	providerConfig.A2APath = "/a2a"
	providerConfig.Streaming = true
	providerConfig.PolarisRequestTimeout = cfg.RequestTimeout
	metadata, err := agentcard.BuildAgentInstanceMetadataFromRaw(
		providerConfig, agentcard.SchemaVersionV03, card,
	)
	if err != nil {
		t.Fatalf("build v0 AgentCard metadata: %v", err)
	}
	runtime, err := adapteragent.New(
		adapteragent.WithConfig(providerConfig),
		adapteragent.WithSDKContext(sdk),
		adapteragent.WithAgentInstanceMetadata(string(agentcard.SchemaVersionV03), metadata),
	)
	if err != nil {
		t.Fatalf("create provider Runtime: %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	if err := runtime.Prepare(ctx); err != nil {
		t.Fatalf("prepare provider Runtime: %v", err)
	}
	snapshot, err := runtime.RegistrationSnapshot()
	if err != nil {
		t.Fatalf("read registration snapshot: %v", err)
	}
	harness.RegisterProvider(
		t, sdk, cfg.Namespace, service, snapshot.Version,
		host, snapshot.RegistrationPort, snapshot.TTL,
	)

	consumer := &v0Recorder{
		ConsumerAPI: api.NewConsumerAPIByContext(sdk),
		records:     make(map[v0CallKey][]v0CallRecord),
	}
	var instance model.Instance
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		timeout := 2 * time.Second
		request := &api.GetInstancesRequest{GetInstancesRequest: model.GetInstancesRequest{
			Namespace: cfg.Namespace, Service: service, SkipRouteFilter: true, Timeout: &timeout,
		}}
		request.SetRetryCount(0)
		response, err := consumer.GetInstances(request)
		if err != nil {
			return err
		}
		var healthy []model.Instance
		for _, item := range response.GetInstances() {
			if item != nil && item.IsHealthy() && !item.IsIsolated() {
				healthy = append(healthy, item)
			}
		}
		if len(healthy) != 1 {
			return fmt.Errorf("healthy instances for %s=%d, want 1", service, len(healthy))
		}
		instance = healthy[0]
		return nil
	})
	if err != nil {
		t.Fatalf("wait for healthy v0 instance: %v", err)
	}
	parsed, discoveredCard, err := agentcard.ParseAgentInstanceMetadata(instance.GetMetadata())
	if err != nil {
		t.Fatalf("parse discovered v0 AgentCard metadata: %v", err)
	}
	require.Equal(t, service, parsed.AgentName)
	require.Equal(t, agentcard.SchemaVersionV03, parsed.A2AVersion)
	require.Equal(t, "v1.0.0", instance.GetVersion())
	require.Equal(t, uint32(snapshot.RegistrationPort), instance.GetPort())
	require.Empty(t, instance.GetProtocol())
	require.NotEmpty(t, discoveredCard.SupportedInterfaces)
	require.True(t, agentcard.IsV0ProtocolVersion(discoveredCard.SupportedInterfaces[0].ProtocolVersion))
	require.Equal(t, v0ProtocolVersion, discoveredCard.SupportedInterfaces[0].ProtocolVersion)

	resolver := adapternaming.NewResolver(adapternaming.ResolverOptions{
		Namespace: cfg.Namespace,
		Service:   service,
		Timeout:   cfg.RequestTimeout,
		Lister:    consumer,
		Reporter:  consumer,
	})
	t.Cleanup(func() { _ = resolver.Close() })
	var remote agent.Agent
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		created, err := resolver.NewRemoteAgentWithBindingAndProtocolOptions(
			ctx,
			"e2e-v0-caller",
			"JSONRPC",
			adapternaming.RemoteAgentProtocolOptions{
				V0: []adapternaming.RemoteAgentV0OptionsFactory{v0ClientFactory(cfg.RequestTimeout)},
			},
		)
		if err != nil {
			return err
		}
		remote = created
		return nil
	})
	if err != nil {
		t.Fatalf("discover v0 remote Agent: %v", err)
	}

	reply, err := invokeV0(ctx, remote, "hello", false)
	if err != nil {
		t.Fatalf("invoke v0 message/send: %v", err)
	}
	require.Equal(t, "v0|hello", reply)
	_, _ = invokeV0(ctx, remote, "task-failed", false)
	_, _ = invokeV0(ctx, remote, "forbidden", false)
	reply, err = invokeV0(ctx, remote, "stream", true)
	if err != nil {
		t.Fatalf("invoke v0 message/stream: %v", err)
	}
	require.Equal(t, "v0|stream", reply)
	_, _ = invokeV0(ctx, remote, "unavailable", true)

	require.NoError(t, harness.Eventually(ctx, cfg.RequestTimeout, 50*time.Millisecond, func() error {
		if total := consumer.total(); total != 5 {
			return fmt.Errorf("reported v0 calls=%d, want 5", total)
		}
		return nil
	}))
	require.NoError(t, resolver.Close())
	expected := expectedV0Metrics(consumer.snapshot())

	reporter, err := sdk.GetPlugins().GetPlugin(common.TypeStatReporter, polarisprom.PluginName)
	if err != nil {
		t.Fatalf("get Pull reporter: %v", err)
	}
	stats := reporter.(statreporter.StatReporter)
	httpClient := &http.Client{Timeout: time.Second}
	t.Cleanup(httpClient.CloseIdleConnections)
	require.NoError(t, harness.Eventually(ctx, 20*time.Second, 100*time.Millisecond, func() error {
		info := stats.Info()
		if info.Port == 0 {
			return fmt.Errorf("Polaris /metrics listener has not started")
		}
		got, err := scrapeV0Metrics(
			ctx, httpClient, fmt.Sprintf("http://127.0.0.1:%d/metrics", info.Port),
		)
		if err != nil {
			return err
		}
		return compareV0Metrics(got, expected)
	}))
	harness.KeepIfRequested(t)
}

func v0AgentCard(t *testing.T, service, endpoint string) []byte {
	t.Helper()
	card := map[string]any{
		"name": service, "description": "A2A v0.2.x integration fixture", "version": "v1.0.0",
		"url": endpoint, "preferredTransport": "JSONRPC", "protocolVersion": v0ProtocolVersion,
		"capabilities":       map[string]any{"streaming": true},
		"defaultInputModes":  []string{"text/plain"},
		"defaultOutputModes": []string{"text/plain"},
		"skills": []map[string]any{{
			"id": "answer", "name": "answer", "description": "answer", "tags": []string{"support"},
		}},
	}
	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatalf("marshal v0 AgentCard: %v", err)
	}
	return raw
}

func newV0Handler(t *testing.T, card []byte) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	serveCard := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(card)
	}
	mux.HandleFunc("/.well-known/agent-card.json", serveCard)
	mux.HandleFunc("/.well-known/agent.json", serveCard)
	mux.HandleFunc("/a2a/.well-known/agent-card.json", serveCard)
	mux.HandleFunc("/a2a/.well-known/agent.json", serveCard)
	handleRPC := func(w http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var rpc v0RPCRequest
		if err := json.Unmarshal(body, &rpc); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id := v0RequestID(rpc.ID)
		text := rpc.text()
		switch rpc.Method {
		case "message/send":
			switch text {
			case "forbidden":
				writeV0Error(w, id, http.StatusForbidden, "forbidden")
			case "unavailable":
				writeV0Error(w, id, http.StatusServiceUnavailable, "unavailable")
			case "task-failed":
				writeV0Result(w, id, map[string]any{
					"kind": "task", "id": "task", "contextId": "context",
					"status": map[string]any{"state": "failed"},
				})
			default:
				writeV0Result(w, id, v0DirectMessage("v0|"+text))
			}
		case "message/stream":
			if text == "unavailable" {
				writeV0Error(w, id, http.StatusServiceUnavailable, "unavailable")
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			writeV0SSE(w, id, v0DirectMessage("v0|"+text))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		default:
			writeV0Error(w, id, http.StatusNotFound, "method not found")
		}
	}
	mux.HandleFunc("/a2a", handleRPC)
	mux.HandleFunc("/a2a/", handleRPC)
	return mux
}

func v0RequestID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage(`"test"`)
	}
	return id
}

func v0DirectMessage(text string) map[string]any {
	return map[string]any{
		"kind": "message", "role": "agent", "messageId": "reply",
		"parts": []map[string]any{{"kind": "text", "text": text}},
	}
}

func writeV0Result(w http.ResponseWriter, id json.RawMessage, result any) {
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func writeV0Error(w http.ResponseWriter, id json.RawMessage, status int, message string) {
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32603, "message": message},
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func writeV0SSE(w http.ResponseWriter, id json.RawMessage, result any) {
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
}

func v0ClientFactory(timeout time.Duration) adapternaming.RemoteAgentV0OptionsFactory {
	return func(context.Context) ([]a2aagentv0.Option, error) {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		client := &http.Client{
			Transport: transport,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		return []a2aagentv0.Option{
			a2aagentv0.WithEnableStreaming(true),
			a2aagentv0.WithA2AClientExtraOptions(
				a2aclientv0.WithHTTPClient(client),
				a2aclientv0.WithTimeout(timeout),
			),
		}, nil
	}
}

func invokeV0(ctx context.Context, remote agent.Agent, message string, streaming bool) (string, error) {
	invocation := harness.Invocation(message)
	invocation.RunOptions.Stream = &streaming
	events, err := remote.Run(ctx, invocation)
	if err != nil {
		return "", err
	}
	reply, _, err := harness.Collect(ctx, events)
	return reply, err
}

func expectedV0Metrics(records map[v0CallKey][]v0CallRecord) map[string]float64 {
	expected := make(map[string]float64)
	for key, calls := range records {
		labels := map[string]string{
			"callee_namespace": key.namespace, "callee_service": key.service,
			"callee_instance": key.instance, "callee_instance_type": "agent",
			"callee_method": key.method, "callee_tool": "",
			"callee_result": key.result, "callee_result_code": key.code,
		}
		var sumNS, maxNS, minNS int64
		status4xx, status5xx, success := 0, 0, 0
		for index, call := range calls {
			if index == 0 {
				maxNS, minNS = call.delayNS, call.delayNS
			} else {
				maxNS = max(maxNS, call.delayNS)
				minNS = min(minNS, call.delayNS)
			}
			sumNS += call.delayNS
			switch {
			case call.httpStatus >= 400 && call.httpStatus <= 499:
				status4xx++
			case call.httpStatus >= 500 && call.httpStatus <= 599:
				status5xx++
			}
			if key.result == string(model.RetSuccess) {
				success++
			}
		}
		values := map[string]float64{
			"upstream_rq_total":       float64(len(calls)),
			"upstream_rq_success":     float64(success),
			"upstream_rq_4xx":         float64(status4xx),
			"upstream_rq_5xx":         float64(status5xx),
			"upstream_rq_timeout":     float64(sumNS) / float64(time.Millisecond),
			"upstream_rq_max_timeout": float64(maxNS) / float64(time.Millisecond),
			"upstream_rq_min_timeout": float64(minNS) / float64(time.Millisecond),
		}
		for name, value := range values {
			expected[v0SampleKey(name, labels)] = value
		}
	}
	return expected
}

func scrapeV0Metrics(ctx context.Context, client *http.Client, address string) (map[string]float64, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET /metrics: %s", response.Status)
	}
	var parser expfmt.TextParser
	families, err := parser.TextToMetricFamilies(response.Body)
	if err != nil {
		return nil, err
	}
	samples := make(map[string]float64)
	for name, family := range families {
		if !strings.HasPrefix(name, "upstream_rq_") {
			continue
		}
		for _, metric := range family.GetMetric() {
			values := make(map[string]string)
			for _, label := range metric.GetLabel() {
				values[label.GetName()] = label.GetValue()
			}
			labels := map[string]string{}
			for _, labelName := range []string{
				"callee_namespace", "callee_service", "callee_instance", "callee_instance_type",
				"callee_method", "callee_tool", "callee_result", "callee_result_code",
			} {
				value, ok := values[labelName]
				if !ok {
					return nil, fmt.Errorf("%s sample is missing %s", name, labelName)
				}
				labels[labelName] = value
			}
			key := v0SampleKey(name, labels)
			if _, exists := samples[key]; exists || metric.GetGauge() == nil {
				return nil, fmt.Errorf("expected one gauge for %s", key)
			}
			samples[key] = metric.GetGauge().GetValue()
		}
	}
	return samples, nil
}

func v0SampleKey(name string, labels map[string]string) string {
	names := make([]string, 0, len(labels))
	for labelName := range labels {
		names = append(names, labelName)
	}
	sort.Strings(names)
	var builder strings.Builder
	builder.WriteString(name)
	for _, labelName := range names {
		builder.WriteString("|")
		builder.WriteString(labelName)
		builder.WriteString("=")
		builder.WriteString(labels[labelName])
	}
	return builder.String()
}

func compareV0Metrics(got, want map[string]float64) error {
	for key, expected := range want {
		value, ok := got[key]
		if !ok {
			return fmt.Errorf("missing Pull sample %s", key)
		}
		if math.Abs(value-expected) > 1e-9 {
			return fmt.Errorf("Pull sample %s=%g, want %g", key, value, expected)
		}
	}
	if len(got) != len(want) {
		return fmt.Errorf("Pull samples=%d, want %d", len(got), len(want))
	}
	return nil
}
