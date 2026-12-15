/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	frameworkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	frameworkmodel "trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

type discoveryTestModel struct {
	respond func(*frameworkmodel.Request) frameworkmodel.Message
}

func (*discoveryTestModel) Info() frameworkmodel.Info {
	return frameworkmodel.Info{Name: "discovery-test"}
}

func (m *discoveryTestModel) GenerateContent(
	_ context.Context, request *frameworkmodel.Request,
) (<-chan *frameworkmodel.Response, error) {
	responses := make(chan *frameworkmodel.Response, 1)
	responses <- &frameworkmodel.Response{
		ID:      fmt.Sprintf("discovery-test-%d", len(request.Messages)),
		Object:  frameworkmodel.ObjectTypeChatCompletion,
		Done:    true,
		Choices: []frameworkmodel.Choice{{Message: m.respond(request)}},
	}
	close(responses)
	return responses, nil
}

func discoveryTestToolCall(name, arguments string) frameworkmodel.ToolCall {
	return frameworkmodel.ToolCall{Type: "function", ID: name, Function: frameworkmodel.FunctionDefinitionParam{
		Name: name, Arguments: []byte(arguments),
	}}
}

func runDiscoveryCoordinator(t *testing.T, agentRunner runner.Runner) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events, err := agentRunner.Run(ctx, "user", "session", frameworkmodel.NewUserMessage("original task"))
	require.NoError(t, err)
	var content strings.Builder
	for event := range events {
		if event == nil || event.Response == nil {
			continue
		}
		require.Nil(t, event.Error)
		for _, choice := range event.Choices {
			content.WriteString(choice.Message.Content)
		}
	}
	return content.String()
}

func TestAutoDiscoveryRunnerPreservesCandidatesAcrossToolBatches(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		t.Run(fmt.Sprintf("parallel=%t", parallel), func(t *testing.T) {
			rt := newAutoDiscoveryRuntime(t, &fakeAgentCatalog{
				response: catalogResponse(catalogService("customer-agent")),
			}, nil)
			invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
			discovery, err := rt.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
			require.NoError(t, err)
			model := &discoveryTestModel{respond: func(req *frameworkmodel.Request) frameworkmodel.Message {
				reply := frameworkmodel.NewAssistantMessage("")
				for i := len(req.Messages) - 1; i >= 0; i-- {
					previous := req.Messages[i]
					var result invokeAgentOutput
					if json.Unmarshal([]byte(previous.Content), &result) == nil && result.Status != "" {
						reply.Content = "reply=" + result.Status
						return reply
					}
					var search discoverAgentsOutput
					if json.Unmarshal([]byte(previous.Content), &search) == nil && len(search.Candidates) > 0 {
						args, _ := json.Marshal(invokeAgentInput{CandidateID: search.Candidates[0].CandidateID, Task: "test task"})
						reply.ToolCalls = []frameworkmodel.ToolCall{discoveryTestToolCall(InvokeAgentToolName, string(args))}
						return reply
					}
				}
				reply.ToolCalls = []frameworkmodel.ToolCall{discoveryTestToolCall(DiscoverAgentsToolName, `{"query":"customer"}`)}
				if parallel {
					reply.ToolCalls = append(reply.ToolCalls, discoveryTestToolCall("echo", "{}"))
				}
				return reply
			}}
			echo := function.NewFunctionTool(func(context.Context, struct{}) (string, error) {
				return "echo", nil
			}, function.WithName("echo"), function.WithDescription("Echo a test message"))
			coordinator := llmagent.New("coordinator",
				llmagent.WithModel(model),
				llmagent.WithEnableParallelTools(parallel),
				llmagent.WithTools(append(discovery.Tools(), echo)),
				llmagent.WithAgentCallbacks(frameworkagent.NewCallbacks().RegisterBeforeAgent(discovery.BeforeAgent)),
			)
			agentRunner := runner.NewRunner("coordinator", coordinator)
			t.Cleanup(func() { _ = agentRunner.Close() })
			result := runDiscoveryCoordinator(t, agentRunner)
			require.Contains(t, result, "reply=completed")
			require.Len(t, invoker.Requests(), 1)
		})
	}
}

func TestAutoDiscoveryRunnerTransfersToDiscoveredSubAgent(t *testing.T) {
	rt := newAutoDiscoveryRuntime(t, &fakeAgentCatalog{
		response: catalogResponse(catalogService("customer-agent")),
	}, nil)
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted, Text: "remote answer"}}
	discovery, err := rt.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	model := &discoveryTestModel{respond: func(req *frameworkmodel.Request) frameworkmodel.Message {
		reply := frameworkmodel.NewAssistantMessage("")
		if req.Tools["transfer_to_agent"] == nil {
			reply.Content = "transfer tool unavailable"
			return reply
		}
		reply.ToolCalls = []frameworkmodel.ToolCall{
			discoveryTestToolCall("transfer_to_agent", `{"agent_name":"customer-agent","message":"delegated task"}`),
		}
		return reply
	}}
	agentRunner := runner.NewRunnerWithAgentFactory("coordinator", "coordinator",
		func(context.Context, frameworkagent.RunOptions) (frameworkagent.Agent, error) {
			callbacks := frameworkagent.NewCallbacks().RegisterBeforeAgent(discovery.SubAgentCallback("customer", nil))
			return llmagent.New("coordinator", llmagent.WithModel(model), llmagent.WithAgentCallbacks(callbacks)), nil
		},
	)
	t.Cleanup(func() { _ = agentRunner.Close() })
	result := runDiscoveryCoordinator(t, agentRunner)
	require.Contains(t, result, "remote answer")
	require.Len(t, invoker.Requests(), 1)
	require.Equal(t, "delegated task", invoker.Requests()[0].Task)
	require.Equal(t, 1, invoker.Requests()[0].Chain.HopCount)
}

func TestAutoDiscoveryRunnerPreservesConfiguredSubAgents(t *testing.T) {
	tests := []struct {
		name     string
		services []AgentCatalogService
	}{
		{name: "empty catalog"},
		{
			name: "non-empty catalog",
			services: []AgentCatalogService{
				catalogService("customer-agent"),
				catalogService("static-agent"),
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rt := newAutoDiscoveryRuntime(t, &fakeAgentCatalog{
				response: catalogResponse(test.services...),
			}, nil)
			discovery, err := rt.NewAutoDiscovery(WithAutoDiscoveryInvoker(&fakeAgentInvoker{}))
			require.NoError(t, err)
			model := &discoveryTestModel{respond: func(*frameworkmodel.Request) frameworkmodel.Message {
				return frameworkmodel.NewAssistantMessage("done")
			}}
			staticAgent := llmagent.New("static-agent")
			var coordinator *llmagent.LLMAgent
			agentRunner := runner.NewRunnerWithAgentFactory("coordinator", "coordinator",
				func(context.Context, frameworkagent.RunOptions) (frameworkagent.Agent, error) {
					callbacks := frameworkagent.NewCallbacks().RegisterBeforeAgent(
						discovery.SubAgentCallback("agent", nil))
					coordinator = llmagent.New("coordinator",
						llmagent.WithModel(model),
						llmagent.WithSubAgents([]frameworkagent.Agent{staticAgent}),
						llmagent.WithAgentCallbacks(callbacks),
					)
					return coordinator, nil
				},
			)
			t.Cleanup(func() { _ = agentRunner.Close() })

			require.Equal(t, "done", runDiscoveryCoordinator(t, agentRunner))
			require.NotNil(t, coordinator)
			require.Same(t, staticAgent, coordinator.FindSubAgent("static-agent"))
			if len(test.services) == 0 {
				require.Len(t, coordinator.SubAgents(), 1)
				require.Nil(t, coordinator.FindSubAgent("customer-agent"))
				return
			}
			require.Len(t, coordinator.SubAgents(), 2)
			require.NotNil(t, coordinator.FindSubAgent("customer-agent"))
		})
	}
}

func TestAutoDiscoveryIsolatesRootsWithSharedCallerState(t *testing.T) {
	rt := newAutoDiscoveryRuntime(t, &fakeAgentCatalog{
		response: catalogResponse(catalogService("customer-agent")),
	}, nil)
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
	discovery, err := rt.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	state := map[string]any{"caller": "fixture"}
	runOptions := frameworkagent.WithInvocationRunOptions(frameworkagent.RunOptions{RuntimeState: state})
	first := frameworkagent.NewInvocationContext(context.Background(), frameworkagent.NewInvocation(runOptions))
	second := frameworkagent.NewInvocationContext(context.Background(), frameworkagent.NewInvocation(runOptions))
	firstSearch, err := discovery.discover(first, discoverAgentsInput{Query: "customer"})
	require.NoError(t, err)
	secondSearch, err := discovery.discover(second, discoverAgentsInput{Query: "customer"})
	require.NoError(t, err)
	firstID, secondID := firstSearch.Candidates[0].CandidateID, secondSearch.Candidates[0].CandidateID
	out, err := discovery.invoke(first, invokeAgentInput{CandidateID: secondID, Task: "test"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCandidateExpired, out.Status)
	out, err = discovery.invoke(first, invokeAgentInput{CandidateID: firstID, Task: "test"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, out.Status)
	out, err = discovery.invoke(second, invokeAgentInput{CandidateID: secondID, Task: "test"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, out.Status)
	require.Len(t, invoker.Requests(), 2)
	require.Equal(t, map[string]any{"caller": "fixture"}, state)
}
