//go:build integration

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package a2a_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	a2aclient "trpc.group/trpc-go/trpc-a2a-go/v2/client"
	frameworkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	frameworkmodel "trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
)

type integrationDiscoverOutput struct {
	Candidates []struct {
		CandidateID string `json:"candidate_id"`
		Name        string `json:"name"`
	} `json:"candidates"`
	Reason string `json:"reason"`
}

type integrationInvokeOutput struct {
	Status  string `json:"status"`
	Text    string `json:"text"`
	Message string `json:"message"`
}

type autoDiscoveryProvider struct {
	service string
	echo    *harness.EchoAgent
}

func TestA2AAutoDiscoverySearchInvalidationAndInvocation(t *testing.T) {
	cfg := harness.Load(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	sdk, err := cfg.SDK(false)
	require.NoError(t, err)
	t.Cleanup(sdk.Destroy)

	billing := startAutoDiscoveryProvider(t, cfg, sdk, cfg.Unique("auto-billing"))
	order := startAutoDiscoveryProvider(t, cfg, sdk, cfg.Unique("auto-order"))

	coordinatorConfig := adapterconfig.DefaultConfig()
	coordinatorConfig.Namespace = cfg.Namespace
	coordinatorConfig.ServiceName = cfg.Unique("auto-coordinator")
	coordinatorConfig.AgentName = coordinatorConfig.ServiceName
	coordinatorConfig.RegistryEnabled = false
	coordinatorConfig.DiscoveryEnabled = true
	coordinatorConfig.PolarisToken = cfg.Token
	coordinatorConfig.PolarisRequestTimeout = cfg.RequestTimeout
	coordinatorConfig.AutoDiscovery.Enabled = true
	options := []adapteragent.Option{
		adapteragent.WithConfig(coordinatorConfig),
		adapteragent.WithSDKContext(sdk),
	}
	if catalog := newIntegrationAgentCatalog(t, cfg, sdk); catalog != nil {
		options = append(options, adapteragent.WithAgentCatalog(catalog))
	}
	coordinator, err := adapteragent.New(options...)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, coordinator.Close(context.Background())) })
	require.NoError(t, coordinator.Prepare(ctx))
	discovery, err := coordinator.NewAutoDiscovery(
		adapteragent.WithA2AClientOptions(func(
			context.Context, adapteragent.AgentCandidate,
		) ([]a2aclient.Option, error) {
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.Proxy = nil
			client := &http.Client{Transport: transport, Timeout: cfg.RequestTimeout}
			return []a2aclient.Option{
				a2aclient.WithHTTPClient(client),
				a2aclient.WithTimeout(cfg.RequestTimeout),
			}, nil
		}),
	)
	require.NoError(t, err)
	require.True(t, discovery.Enabled())
	tools := discovery.Tools()

	invocation := frameworkagent.NewInvocation()
	invocationCtx := frameworkagent.NewInvocationContext(ctx, invocation)
	var billingCandidateID string
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		output, callErr := callIntegrationTool(invocationCtx, tools,
			adapteragent.DiscoverAgentsToolName,
			map[string]any{"query": billing.service, "top_k": 5},
			new(integrationDiscoverOutput))
		if callErr != nil {
			return callErr
		}
		discovered := output.(*integrationDiscoverOutput)
		for _, candidate := range discovered.Candidates {
			if candidate.Name == billing.service {
				billingCandidateID = candidate.CandidateID
				return nil
			}
		}
		return fmt.Errorf("catalog does not contain %s yet", billing.service)
	})
	require.NoError(t, err)

	var invoked *integrationInvokeOutput
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		output, callErr := callIntegrationTool(invocationCtx, tools,
			adapteragent.InvokeAgentToolName,
			map[string]any{"candidate_id": billingCandidateID, "task": "hello"},
			new(integrationInvokeOutput))
		if callErr != nil {
			return callErr
		}
		invoked = output.(*integrationInvokeOutput)
		if invoked.Status != adapteragent.InvocationStatusCompleted {
			return fmt.Errorf("invoke status=%s message=%s", invoked.Status, invoked.Message)
		}
		if invoked.Text != "echo|v1.0.0|hello" {
			return fmt.Errorf("unexpected invoke text %q", invoked.Text)
		}
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, harness.Eventually(ctx, cfg.RequestTimeout, 100*time.Millisecond, func() error {
		if active := billing.echo.Active.Load(); active != 0 {
			return fmt.Errorf("billing provider still has %d active invocation(s)", active)
		}
		return nil
	}))

	output, err := callIntegrationTool(invocationCtx, tools,
		adapteragent.DiscoverAgentsToolName,
		map[string]any{"query": order.service, "top_k": 5},
		new(integrationDiscoverOutput))
	require.NoError(t, err)
	orderCandidates := output.(*integrationDiscoverOutput).Candidates
	require.NotEmpty(t, orderCandidates)
	require.Equal(t, order.service, orderCandidates[0].Name)

	expired, err := callIntegrationTool(invocationCtx, tools,
		adapteragent.InvokeAgentToolName,
		map[string]any{"candidate_id": billingCandidateID, "task": "hello"},
		new(integrationInvokeOutput))
	require.NoError(t, err)
	require.Equal(t, adapteragent.InvocationStatusCandidateExpired,
		expired.(*integrationInvokeOutput).Status)

	limitCtx := agentchain.WithContext(invocationCtx,
		agentchain.Context{ID: "integration-chain", HopCount: 3, MaxHops: 3})
	limited, err := callIntegrationTool(limitCtx, tools,
		adapteragent.InvokeAgentToolName,
		map[string]any{"candidate_id": orderCandidates[0].CandidateID, "task": "hello"},
		new(integrationInvokeOutput))
	require.NoError(t, err)
	require.Equal(t, adapteragent.InvocationStatusHopLimitExceeded,
		limited.(*integrationInvokeOutput).Status)

	// The service can appear in SERVICES before its instance is visible.
	// Wait on the instance snapshot before issuing the one handoff.
	consumer := api.NewConsumerAPIByContext(sdk)
	require.NoError(t, harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		response, err := consumer.GetInstances(&api.GetInstancesRequest{
			GetInstancesRequest: model.GetInstancesRequest{Namespace: cfg.Namespace, Service: order.service},
		})
		if err != nil {
			return err
		}
		if response == nil {
			return fmt.Errorf("waiting for the instance snapshot of %s", order.service)
		}
		for _, instance := range response.GetInstances() {
			if instance != nil && instance.IsHealthy() && !instance.IsIsolated() {
				return nil
			}
		}
		return fmt.Errorf("waiting for a healthy instance of %s", order.service)
	}))

	agentRunner := runner.NewRunnerWithAgentFactory("auto-discovery", "coordinator",
		func(context.Context, frameworkagent.RunOptions) (frameworkagent.Agent, error) {
			callbacks := frameworkagent.NewCallbacks().RegisterBeforeAgent(discovery.SubAgentCallback(order.service, nil))
			return llmagent.New("coordinator",
				llmagent.WithAgentCallbacks(callbacks),
				llmagent.WithModel(&autoDiscoveryHandoffModel{target: order.service}),
			), nil
		},
	)
	t.Cleanup(func() { _ = agentRunner.Close() })
	events, err := agentRunner.Run(ctx, "test-user", "auto-discovery", frameworkmodel.NewUserMessage("hello"))
	require.NoError(t, err)
	text, _, err := harness.Collect(ctx, events)
	require.NoError(t, err)
	require.Contains(t, text, "echo|v1.0.0|hello")
	harness.KeepIfRequested(t)
}

type autoDiscoveryHandoffModel struct {
	target string
}

func (*autoDiscoveryHandoffModel) Info() frameworkmodel.Info {
	return frameworkmodel.Info{Name: "auto-discovery-handoff"}
}

func (m *autoDiscoveryHandoffModel) GenerateContent(
	_ context.Context, req *frameworkmodel.Request,
) (<-chan *frameworkmodel.Response, error) {
	if req.Tools["transfer_to_agent"] == nil {
		return nil, fmt.Errorf("transfer_to_agent is unavailable for %s", m.target)
	}
	args, err := json.Marshal(map[string]string{"agent_name": m.target, "message": "hello"})
	if err != nil {
		return nil, err
	}
	message := frameworkmodel.NewAssistantMessage("")
	message.ToolCalls = []frameworkmodel.ToolCall{{
		Type: "function", ID: "handoff",
		Function: frameworkmodel.FunctionDefinitionParam{Name: "transfer_to_agent", Arguments: args},
	}}
	responses := make(chan *frameworkmodel.Response, 1)
	responses <- &frameworkmodel.Response{
		ID: "handoff", Done: true, Object: frameworkmodel.ObjectTypeChatCompletion,
		Choices: []frameworkmodel.Choice{{Message: message}},
	}
	close(responses)
	return responses, nil
}

func startAutoDiscoveryProvider(
	t *testing.T, cfg *harness.Config, sdk api.SDKContext, service string,
) *autoDiscoveryProvider {
	t.Helper()
	require.NoError(t, cfg.EnsureService(service, model.ServiceTypeAIAgent))
	t.Cleanup(func() {
		if err := cfg.DeleteService(service, model.ServiceTypeAIAgent); err != nil {
			t.Logf("delete service %s: %v", service, err)
		}
	})
	host := cfg.LocalHost(t)
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	port := listener.Addr().(*net.TCPAddr).Port

	providerConfig := adapterconfig.DefaultConfig()
	providerConfig.Namespace = cfg.Namespace
	providerConfig.ServiceName = service
	providerConfig.AgentName = service
	providerConfig.AgentVersion = "v1.0.0"
	providerConfig.AdvertiseHost = host
	providerConfig.AdvertisePort = port
	providerConfig.A2APath = "/a2a"
	providerConfig.Streaming = true
	providerConfig.PolarisToken = cfg.Token
	providerConfig.PolarisRequestTimeout = cfg.RequestTimeout
	echo := &harness.EchoAgent{Name: service, Version: "v1.0.0"}
	localRunner := runner.NewRunner(service, echo)
	t.Cleanup(func() { _ = localRunner.Close() })
	runtime, err := adapteragent.New(
		adapteragent.WithConfig(providerConfig),
		adapteragent.WithSDKContext(sdk),
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })
	require.NoError(t, runtime.Prepare(context.Background()))
	harness.StartA2A(t, runtime, localRunner, listener)
	snapshot, err := runtime.RegistrationSnapshot()
	require.NoError(t, err)
	harness.RegisterProvider(
		t, sdk, cfg.Namespace, service, "v1.0.0",
		host, snapshot.RegistrationPort, snapshot.TTL,
	)
	return &autoDiscoveryProvider{service: service, echo: echo}
}

func callIntegrationTool(
	ctx context.Context,
	tools []tool.Tool,
	name string,
	input any,
	output any,
) (any, error) {
	for _, candidate := range tools {
		if candidate.Declaration().Name != name {
			continue
		}
		callable, ok := candidate.(tool.CallableTool)
		if !ok {
			return nil, fmt.Errorf("tool %s is not callable", name)
		}
		payload, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		result, err := callable.Call(ctx, payload)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(encoded, output); err != nil {
			return nil, err
		}
		return output, nil
	}
	return nil, fmt.Errorf("tool %s is not registered", name)
}
