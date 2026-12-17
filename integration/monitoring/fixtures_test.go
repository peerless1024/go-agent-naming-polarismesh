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
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
	"github.com/polarismesh/polaris-go/test/mock"
	polarispb "github.com/polarismesh/specification/source/go/api/v1/service_manage"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

const (
	namespace     = "monitoring-test"
	agentService  = "monitored-agent"
	mcpService    = "monitored-mcp"
	microservice  = "monitored-microservice"
	loopback      = "127.0.0.1"
	mcpPath       = "/monitored/mcp"
	sdkInterval   = 2 * time.Second
	callTimeout   = 5 * time.Second
	responseDelay = 20 * time.Millisecond
	slowToolDelay = 60 * time.Millisecond
)

type endpoints struct {
	discovery string
	agent     string
	mcp       string
	micro     string
}

func startEndpoints(t *testing.T) endpoints {
	t.Helper()
	a2a := httptest.NewServer(http.HandlerFunc(serveAgent))
	t.Cleanup(a2a.Close)
	mcp := httptest.NewServer(http.HandlerFunc(serveMCP))
	t.Cleanup(mcp.Close)
	micro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(micro.Close)

	listener, err := net.Listen("tcp", net.JoinHostPort(loopback, "0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	registry := mock.NewNamingServer()
	registry.RegisterServerServices(loopback, listener.Addr().(*net.TCPAddr).Port)

	cfg := adapterconfig.DefaultConfig()
	cfg.Namespace, cfg.ServiceName, cfg.AgentName = namespace, agentService, agentService
	cfg.AgentVersion = "v1.0.0"
	cfg.AdvertiseHost, cfg.AdvertisePort = loopback, endpointPort(t, a2a.URL)
	cfg.A2APath, cfg.Streaming = "/a2a", true
	card, err := agentcard.NewAgentCard(cfg)
	require.NoError(t, err)
	card.SupportedInterfaces = []protocol.AgentInterface{{
		URL: a2a.URL + cfg.A2APath, ProtocolBinding: protocol.ProtocolBindingHTTPJSON, ProtocolVersion: "1.0",
	}}
	metadata, err := agentcard.BuildAgentInstanceMetadata(cfg, card)
	require.NoError(t, err)
	seedInstance(registry, agentService, cfg.AdvertisePort, metadata)

	mcpCfg := adaptermcp.DefaultConfig()
	mcpCfg.Namespace, mcpCfg.Service, mcpCfg.ServerName = namespace, mcpService, mcpService
	mcpCfg.Host, mcpCfg.Port, mcpCfg.EndpointPath = loopback, endpointPort(t, mcp.URL), mcpPath
	mcpCfg.ProtocolVersion = trpcmcp.ProtocolVersion_2025_03_26
	metadata, err = mcpCfg.BuildServerMetadata()
	require.NoError(t, err)
	seedInstance(registry, mcpService, mcpCfg.Port, metadata)
	seedInstance(registry, microservice, endpointPort(t, micro.URL), nil)

	grpcServer := grpc.NewServer()
	polarispb.RegisterPolarisGRPCServer(grpcServer, registry)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(grpcServer.Stop)
	return endpoints{
		discovery: listener.Addr().String(), agent: a2a.Listener.Addr().String(),
		mcp: mcp.Listener.Addr().String(), micro: micro.Listener.Addr().String(),
	}
}

func endpointPort(t *testing.T, address string) int {
	t.Helper()
	u, err := url.Parse(address)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	return port
}

func seedInstance(registry mock.NamingServer, name string, port int, metadata map[string]string) {
	service := &polarispb.Service{
		Namespace: wrapperspb.String(namespace),
		Name:      wrapperspb.String(name),
		Token:     wrapperspb.String(name + "-token"),
	}
	registry.RegisterService(service)
	registry.GenTestInstancesWithHostPortAndMeta(service, 1, loopback, port, metadata)
}

func newSDK(t *testing.T, discover, mode, gateway string) api.SDKContext {
	t.Helper()
	cfg := polarisconfig.NewDefaultConfiguration([]string{discover})
	cfg.GetGlobal().GetAPI().SetBindIP(loopback)
	cfg.GetGlobal().GetAPI().SetTimeout(callTimeout)
	cfg.GetGlobal().GetAPI().SetMaxRetryTimes(0)
	cfg.GetConsumer().GetLocalCache().SetPersistEnable(false)
	cfg.GetConsumer().GetLocalCache().SetPersistDir(t.TempDir())
	stats := cfg.GetGlobal().GetStatReporter()
	stats.SetEnable(true)
	stats.SetChain([]string{polarisprom.PluginName})
	require.NoError(t, stats.SetPluginConfig(polarisprom.PluginName, &polarisprom.Config{
		Type: mode, IP: loopback, PortStr: "0", Interval: sdkInterval, Address: gateway, ReportVersion: 2,
		PushGatewayBatchSemantics: mode == "push",
	}))
	sdk, err := api.InitContextByConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(sdk.Destroy)
	return sdk
}

func serveAgent(w http.ResponseWriter, r *http.Request) {
	var request protocol.SendMessageParams
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&request) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	time.Sleep(responseDelay)
	for _, part := range request.Message.Parts {
		if part.TextContent() == "forbidden" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	}
	message := protocol.NewAgentText("monitoring reply")
	switch r.URL.Path {
	case "/a2a/message:send":
		w.Header().Set("Content-Type", protocol.MediaTypeJSON)
		_ = json.NewEncoder(w).Encode(protocol.NewSendMessageResponseMessage(message))
	case "/a2a/message:stream":
		w.Header().Set("Content-Type", protocol.MediaTypeEventStream)
		body, _ := json.Marshal(protocol.NewStreamResponseMessage(message))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", body)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func serveMCP(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage        `json:"id"`
		Method string                 `json:"method"`
		Params trpcmcp.CallToolParams `json:"params"`
	}
	if r.Method != http.MethodPost || r.URL.Path != mcpPath || json.NewDecoder(r.Body).Decode(&request) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if len(request.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any
	switch request.Method {
	case trpcmcp.MethodInitialize:
		result = trpcmcp.InitializeResult{
			ProtocolVersion: trpcmcp.ProtocolVersion_2025_03_26,
			ServerInfo:      trpcmcp.Implementation{Name: mcpService, Version: "1.0.0"},
		}
	case trpcmcp.MethodToolsList:
		result = trpcmcp.ListToolsResult{Tools: []trpcmcp.Tool{
			*trpcmcp.NewTool("search"), *trpcmcp.NewTool("lookup"),
		}}
	case trpcmcp.MethodToolsCall:
		status := request.Params.Arguments["status"]
		delay := responseDelay
		if request.Params.Name == "lookup" || status == "slow" {
			delay = slowToolDelay
		}
		time.Sleep(delay)
		switch status {
		case "forbidden":
			w.WriteHeader(http.StatusForbidden)
			return
		case "unavailable":
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case "tool-error":
			result = trpcmcp.NewErrorResult("tool failed")
		default:
			result = trpcmcp.NewTextResult(request.Params.Name)
		}
	default:
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

func connectAndListTools(ctx context.Context, cfg adaptermcp.Config, endpoint string) (trpcmcp.Connector, error) {
	client, err := adaptermcp.NewClient(ctx, cfg, endpoint)
	if err != nil {
		return nil, err
	}
	result, err := client.ListTools(ctx, &trpcmcp.ListToolsRequest{})
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	if result == nil {
		_ = client.Close()
		return nil, fmt.Errorf("fixture returned no MCP tool list")
	}
	if len(result.Tools) != 2 {
		_ = client.Close()
		return nil, fmt.Errorf("fixture returned %d MCP tools, want 2", len(result.Tools))
	}
	return client, nil
}
