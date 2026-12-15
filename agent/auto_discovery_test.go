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
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
	frameworkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	frameworkmodel "trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
)

type fakeAgentCatalog struct {
	mu        sync.Mutex
	response  *AgentCatalogResponse
	err       error
	namespace []string
	contexts  []context.Context
}

func (f *fakeAgentCatalog) DiscoverAgentServices(
	ctx context.Context, namespace string,
) (*AgentCatalogResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.namespace = append(f.namespace, namespace)
	f.contexts = append(f.contexts, ctx)
	return f.response, f.err
}

type fakeAgentInvoker struct {
	mu       sync.Mutex
	requests []AgentInvocationRequest
	contexts []context.Context
	result   *AgentInvocationResult
	err      error
}

func (f *fakeAgentInvoker) Invoke(
	ctx context.Context, request AgentInvocationRequest,
) (*AgentInvocationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, request)
	f.contexts = append(f.contexts, ctx)
	return f.result, f.err
}

func (f *fakeAgentInvoker) Requests() []AgentInvocationRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]AgentInvocationRequest(nil), f.requests...)
}

func (f *fakeAgentInvoker) Contexts() []context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]context.Context(nil), f.contexts...)
}

type blockingRevalidationCatalog struct {
	mu       sync.Mutex
	calls    int
	entered  chan struct{}
	release  chan struct{}
	once     sync.Once
	response *AgentCatalogResponse
}

func (c *blockingRevalidationCatalog) DiscoverAgentServices(
	context.Context, string,
) (*AgentCatalogResponse, error) {
	c.mu.Lock()
	c.calls++
	call := c.calls
	c.mu.Unlock()
	if call == 2 {
		c.once.Do(func() { close(c.entered) })
		<-c.release
	}
	return c.response, nil
}

type contextBlockingCatalog struct{}

func (contextBlockingCatalog) DiscoverAgentServices(
	ctx context.Context, _ string,
) (*AgentCatalogResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func newAutoDiscoveryRuntime(t *testing.T, catalog AgentCatalog, mutate func(*adapterconfig.Config)) *Runtime {
	t.Helper()
	config := adapterconfig.DefaultConfig()
	config.Namespace = "Production"
	config.ServiceName = "coordinator"
	config.AgentName = "coordinator"
	config.AutoDiscovery.Enabled = true
	if mutate != nil {
		mutate(&config)
	}
	runtime, err := New(WithConfig(config), WithAgentCatalog(catalog))
	require.NoError(t, err)
	require.NoError(t, runtime.Prepare(context.Background()))
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })
	return runtime
}

func newAutoInvocationContext() context.Context {
	return frameworkagent.NewInvocationContext(context.Background(), frameworkagent.NewInvocation(
		frameworkagent.WithInvocationMessage(frameworkmodel.NewUserMessage("original task"))))
}

func callAutoDiscoveryTool(
	t *testing.T, tools []tool.Tool, name string, input any,
) (any, error) {
	t.Helper()
	for _, candidate := range tools {
		if candidate.Declaration().Name != name {
			continue
		}
		callable, ok := candidate.(tool.CallableTool)
		require.True(t, ok)
		payload, err := json.Marshal(input)
		require.NoError(t, err)
		return callable.Call(newAutoInvocationContext(), payload)
	}
	t.Fatalf("tool %s is not registered", name)
	return nil, nil
}

func callAutoDiscoveryToolInContext(
	t *testing.T, ctx context.Context, tools []tool.Tool, name string, input any,
) (any, error) {
	t.Helper()
	for _, candidate := range tools {
		if candidate.Declaration().Name != name {
			continue
		}
		callable, ok := candidate.(tool.CallableTool)
		require.True(t, ok)
		payload, err := json.Marshal(input)
		require.NoError(t, err)
		return callable.Call(ctx, payload)
	}
	t.Fatalf("tool %s is not registered", name)
	return nil, nil
}

func catalogResponse(services ...AgentCatalogService) *AgentCatalogResponse {
	return &AgentCatalogResponse{Revision: "revision-1", Services: services}
}

func catalogService(name string) AgentCatalogService {
	return AgentCatalogService{Namespace: "Production", Name: name}
}

func TestAutoDiscoveryDisabledDoesNotExposeTools(t *testing.T) {
	config := adapterconfig.DefaultConfig()
	config.Namespace = "Production"
	config.ServiceName = "coordinator"
	config.AgentName = "coordinator"
	runtime, err := New(WithConfig(config), WithAgentCatalog(&fakeAgentCatalog{}))
	require.NoError(t, err)
	require.NoError(t, runtime.Prepare(context.Background()))
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })

	discovery, err := runtime.NewAutoDiscovery()
	require.NoError(t, err)
	require.False(t, discovery.Enabled())
	require.Empty(t, discovery.Tools())

	other := function.NewFunctionTool(
		func(context.Context, struct{}) (struct{}, error) { return struct{}{}, nil },
		function.WithName("other"),
		function.WithDescription("other"),
	)
	require.True(t, discovery.ToolFilter()(context.Background(), other))
	require.False(t, discovery.ToolFilter()(context.Background(), &namedTool{name: DiscoverAgentsToolName}))
}

func TestAutoDiscoveryRanksCurrentNamespaceCandidates(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(
		catalogService("order-support"),
		catalogService("billing-support"),
		catalogService("billing-refunds"),
		catalogService("billing-refunds"),
		catalogService("coordinator"),
		AgentCatalogService{Namespace: "External", Name: "billing-external"},
	)}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(&fakeAgentInvoker{}))
	require.NoError(t, err)

	result, err := callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing refunds", TopK: intPointer(2)})
	require.NoError(t, err)
	output := result.(discoverAgentsOutput)
	require.Empty(t, output.Reason)
	require.Len(t, output.Candidates, 2)
	require.Equal(t, "billing-refunds", output.Candidates[0].Name)
	require.Equal(t, "billing-support", output.Candidates[1].Name)
	require.NotEmpty(t, output.Candidates[0].CandidateID)
	require.NotEqual(t, output.Candidates[0].CandidateID, output.Candidates[1].CandidateID)
	require.Empty(t, output.Candidates[0].Description)
	require.Empty(t, output.Candidates[0].Skills)
	require.Equal(t, []string{"Production"}, catalog.namespace)
}

func TestAutoDiscoveryValidatesSearchInputAndCandidateLimit(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(
		catalogService("billing-refunds"),
		catalogService("billing-support"),
	)}
	runtime := newAutoDiscoveryRuntime(t, catalog, func(config *adapterconfig.Config) {
		config.AutoDiscovery.MaxCandidates = 1
	})
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(&fakeAgentInvoker{}))
	require.NoError(t, err)

	for _, input := range []discoverAgentsInput{
		{Query: " "},
		{Query: "billing", TopK: intPointer(0)},
		{Query: "billing", TopK: intPointer(11)},
	} {
		_, err = callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName, input)
		require.Error(t, err)
	}
	result, err := callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing", TopK: intPointer(10)})
	require.NoError(t, err)
	require.Len(t, result.(discoverAgentsOutput).Candidates, 1)
}

func TestAutoDiscoveryReturnsNoEligibleMatch(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("order-support"))}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(&fakeAgentInvoker{}))
	require.NoError(t, err)

	result, err := callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	output := result.(discoverAgentsOutput)
	require.Equal(t, DiscoveryReasonNoEligibleMatch, output.Reason)
	require.NotNil(t, output.Candidates)
	require.Empty(t, output.Candidates)
}

func TestAutoDiscoveryRejectsCatalogCapacityOverflow(t *testing.T) {
	services := make([]AgentCatalogService, maxCatalogServices+1)
	for index := range services {
		services[index] = catalogService("billing")
	}
	catalog := &fakeAgentCatalog{response: catalogResponse(services...)}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(&fakeAgentInvoker{}))
	require.NoError(t, err)

	result, err := callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	require.Equal(t, DiscoveryReasonCatalogTooLarge, result.(discoverAgentsOutput).Reason)
}

func TestAutoDiscoveryNewSearchInvalidatesPreviousCandidates(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(
		catalogService("billing-refunds"),
		catalogService("order-support"),
	)}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{
		Status: InvocationStatusCompleted,
		Text:   "done",
	}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	ctx := newAutoInvocationContext()

	first, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	oldID := first.(discoverAgentsOutput).Candidates[0].CandidateID
	second, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "order"})
	require.NoError(t, err)
	newID := second.(discoverAgentsOutput).Candidates[0].CandidateID

	expired, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: oldID, Task: "refund"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCandidateExpired, expired.(invokeAgentOutput).Status)
	require.Empty(t, invoker.Requests())

	invoked, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: newID, Task: "order status"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, invoked.(invokeAgentOutput).Status)
	require.Equal(t, "done", invoked.(invokeAgentOutput).Text)
	require.Len(t, invoker.Requests(), 1)
	require.Equal(t, "order-support", invoker.Requests()[0].Candidate.Service)
	require.Equal(t, "order status", invoker.Requests()[0].Task)
}

func TestAutoDiscoveryCandidateIDsAreScopedToRootRun(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)

	first, err := callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	candidateID := first.(discoverAgentsOutput).Candidates[0].CandidateID
	result, err := callAutoDiscoveryTool(t, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: candidateID, Task: "refund"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCandidateExpired, result.(invokeAgentOutput).Status)
	require.Empty(t, invoker.Requests())
}

func TestAutoDiscoveryCandidateSurvivesInvocationClone(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	invocation, ok := frameworkagent.InvocationFromContext(ctx)
	require.True(t, ok)
	search, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	candidateID := search.(discoverAgentsOutput).Candidates[0].CandidateID

	child := invocation.Clone()
	childCtx := frameworkagent.NewInvocationContext(context.Background(), child)
	result, err := callAutoDiscoveryToolInContext(t, childCtx, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: candidateID, Task: "refund"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.(invokeAgentOutput).Status)
	require.Len(t, invoker.Requests(), 1)
}

func TestAutoDiscoveryRevalidatesCandidateBeforeInvocation(t *testing.T) {
	tests := []struct {
		name     string
		response *AgentCatalogResponse
		err      error
		expected string
	}{
		{
			name:     "candidate removed",
			response: catalogResponse(catalogService("order-support")),
			expected: InvocationStatusCandidateExpired,
		},
		{
			name:     "catalog unauthorized",
			err:      model.NewSDKError(model.ErrCodeUnauthorized, nil, "denied"),
			expected: InvocationStatusCandidateUnauthorized,
		},
		{
			name:     "catalog unavailable",
			err:      model.NewSDKError(model.ErrCodeNetworkError, nil, "unavailable"),
			expected: InvocationStatusRevalidationFailed,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
			invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
			runtime := newAutoDiscoveryRuntime(t, catalog, nil)
			discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
			require.NoError(t, err)
			ctx := newAutoInvocationContext()
			search, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
				discoverAgentsInput{Query: "billing"})
			require.NoError(t, err)
			candidateID := search.(discoverAgentsOutput).Candidates[0].CandidateID
			catalog.mu.Lock()
			catalog.response = test.response
			catalog.err = test.err
			catalog.mu.Unlock()

			result, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), InvokeAgentToolName,
				invokeAgentInput{CandidateID: candidateID, Task: "refund"})
			require.NoError(t, err)
			require.Equal(t, test.expected, result.(invokeAgentOutput).Status)
			require.Empty(t, invoker.Requests())
		})
	}
}

func TestAutoDiscoveryStaticFallbackSkipsCatalogRevalidation(t *testing.T) {
	catalog := &fakeAgentCatalog{err: model.NewSDKError(model.ErrCodeNetworkError, nil, "unavailable")}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted, Text: "fallback result"}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(
		WithAutoDiscoveryInvoker(invoker),
		WithStaticFallback(func(_ context.Context, task string) (StaticAgent, bool) {
			require.Equal(t, "original task", task)
			return StaticAgent{Namespace: "Production", Service: "static-agent"}, true
		}),
	)
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	search, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	output := search.(discoverAgentsOutput)
	require.Empty(t, output.Candidates)
	require.Equal(t, DiscoveryReasonStaticFallback, output.Reason)
	require.NotNil(t, output.Fallback)
	require.Equal(t, InvocationStatusCompleted, output.Fallback.Status)
	require.Equal(t, "fallback result", output.Fallback.Text)
	require.Empty(t, output.Fallback.CandidateID)

	search, err = callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "rewritten task"})
	require.NoError(t, err)
	require.Empty(t, search.(discoverAgentsOutput).Candidates)
	require.Nil(t, search.(discoverAgentsOutput).Fallback)
	require.Len(t, invoker.Requests(), 1)
	require.Equal(t, "static", invoker.Requests()[0].Candidate.Source)
	require.Equal(t, "original task", invoker.Requests()[0].Task)
	require.Equal(t, 1, invoker.Requests()[0].Chain.HopCount)
	require.Len(t, catalog.contexts, 2)
}

func TestAutoDiscoveryFallbackDoesNotReplayAfterUncertainSend(t *testing.T) {
	catalog := &fakeAgentCatalog{err: model.NewSDKError(model.ErrCodeNetworkError, nil, "unavailable")}
	invoker := &fakeAgentInvoker{err: errors.New("response lost")}
	discovery, err := newAutoDiscoveryRuntime(t, catalog, nil).NewAutoDiscovery(
		WithAutoDiscoveryInvoker(invoker),
		WithStaticFallback(func(context.Context, string) (StaticAgent, bool) {
			return StaticAgent{Namespace: "Production", Service: "static-agent"}, true
		}),
	)
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	limited := agentchain.WithContext(ctx, ChainContext{ID: "test-chain", HopCount: 3, MaxHops: 3})
	output, err := discovery.discover(limited, discoverAgentsInput{Query: "rewritten task"})
	require.NoError(t, err)
	require.NotNil(t, output.Fallback)
	require.Equal(t, InvocationStatusHopLimitExceeded, output.Fallback.Status)
	require.Empty(t, invoker.Requests())

	output, err = discovery.discover(ctx, discoverAgentsInput{Query: "rewritten task"})
	require.NoError(t, err)
	require.NotNil(t, output.Fallback)
	require.Equal(t, InvocationStatusInvocationFailed, output.Fallback.Status)
	output, err = discovery.discover(ctx, discoverAgentsInput{Query: "rewritten task"})
	require.NoError(t, err)
	require.Nil(t, output.Fallback)
	require.Len(t, invoker.Requests(), 1)
}

func TestAutoDiscoveryBuildsLazySubAgents(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{
		Status: InvocationStatusCompleted,
		Text:   "done",
	}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	invocation, ok := frameworkagent.InvocationFromContext(ctx)
	require.True(t, ok)

	result, err := discovery.DiscoverSubAgents(ctx, "billing", intPointer(5))
	require.NoError(t, err)
	require.Empty(t, result.Reason)
	require.Len(t, result.Agents, 1)
	require.Equal(t, "billing-refunds", result.Agents[0].Info().Name)

	child := invocation.Clone(frameworkagent.WithInvocationMessage(
		frameworkmodel.NewUserMessage("refund order 123")))
	events, err := result.Agents[0].Run(context.Background(), child)
	require.NoError(t, err)
	var received int
	for range events {
		received++
	}
	require.Equal(t, 1, received)
	require.Len(t, invoker.Requests(), 1)
	require.Equal(t, "refund order 123", invoker.Requests()[0].Task)
	require.Equal(t, 1, invoker.Requests()[0].Chain.HopCount)
}

func TestAutoDiscoveryNewSearchInvalidatesLazySubAgent(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(
		catalogService("billing-refunds"),
		catalogService("order-support"),
	)}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	invocation, ok := frameworkagent.InvocationFromContext(ctx)
	require.True(t, ok)
	first, err := discovery.DiscoverSubAgents(ctx, "billing", intPointer(5))
	require.NoError(t, err)
	_, err = discovery.DiscoverSubAgents(ctx, "order", intPointer(5))
	require.NoError(t, err)

	child := invocation.Clone(frameworkagent.WithInvocationMessage(
		frameworkmodel.NewUserMessage("refund")))
	_, err = first.Agents[0].Run(context.Background(), child)
	require.ErrorContains(t, err, "no longer current")
	require.Empty(t, invoker.Requests())
}

func TestAutoDiscoveryLazySubAgentEnforcesStaticMatchAndTaskLimit(t *testing.T) {
	type staticMatchKey struct{}
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	invoker := &fakeAgentInvoker{}
	discovery, err := newAutoDiscoveryRuntime(t, catalog, nil).NewAutoDiscovery(
		WithAutoDiscoveryInvoker(invoker),
		WithStaticTargetMatcher(func(ctx context.Context) bool { return ctx.Value(staticMatchKey{}) == true }),
	)
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	result, err := discovery.DiscoverSubAgents(ctx, "billing", nil)
	require.NoError(t, err)
	require.Len(t, result.Agents, 1)
	root, _ := frameworkagent.InvocationFromContext(ctx)
	child := root.Clone()
	_, err = result.Agents[0].Run(context.WithValue(ctx, staticMatchKey{}, true), child)
	require.ErrorContains(t, err, "statically matched")
	child.Message = frameworkmodel.NewUserMessage(strings.Repeat("a", maxInvokeTaskRunes+1))
	_, err = result.Agents[0].Run(ctx, child)
	require.ErrorContains(t, err, "task exceeds")
	require.Len(t, catalog.contexts, 1)
	require.Empty(t, invoker.Requests())
}

func TestAutoDiscoveryStaleSearchCannotOverwriteNewerSearch(t *testing.T) {
	pool := &candidatePool{}
	oldGeneration := pool.begin()
	newGeneration := pool.begin()
	require.False(t, pool.commit(oldGeneration, []AgentCandidate{{ID: "old"}}, catalogCredential{}))
	require.True(t, pool.commit(newGeneration, []AgentCandidate{{ID: "new"}}, catalogCredential{}))
	_, _, ok := pool.lookup("old")
	require.False(t, ok)
	_, _, ok = pool.lookup("new")
	require.True(t, ok)
}

func TestAutoDiscoveryRejectsCandidateInvalidatedDuringRevalidation(t *testing.T) {
	catalog := &blockingRevalidationCatalog{
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
		response: catalogResponse(catalogService("billing-refunds")),
	}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	search, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	candidateID := search.(discoverAgentsOutput).Candidates[0].CandidateID

	type invocationResult struct {
		output any
		err    error
	}
	resultCh := make(chan invocationResult, 1)
	go func() {
		output, callErr := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), InvokeAgentToolName,
			invokeAgentInput{CandidateID: candidateID, Task: "refund"})
		resultCh <- invocationResult{output: output, err: callErr}
	}()
	select {
	case <-catalog.entered:
	case <-time.After(time.Second):
		t.Fatal("candidate revalidation did not start")
	}
	_, err = callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	close(catalog.release)

	select {
	case result := <-resultCh:
		require.NoError(t, result.err)
		require.Equal(t, InvocationStatusCandidateExpired,
			result.output.(invokeAgentOutput).Status)
	case <-time.After(time.Second):
		t.Fatal("candidate invocation did not finish")
	}
	require.Empty(t, invoker.Requests())
}

func TestAutoDiscoveryFallsBackOnlyForUnavailableCatalog(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		reason string
	}{
		{
			name:   "network error",
			err:    model.NewSDKError(model.ErrCodeNetworkError, nil, "unavailable"),
			reason: DiscoveryReasonStaticFallback,
		},
		{
			name:   "unsupported catalog",
			err:    errAgentDiscoveryUnsupported,
			reason: DiscoveryReasonStaticFallback,
		},
		{
			name:   "unauthorized",
			err:    model.NewSDKError(model.ErrCodeUnauthorized, nil, "denied"),
			reason: DiscoveryReasonPermissionDenied,
		},
		{
			name:   "invalid response",
			err:    model.NewSDKError(model.ErrCodeInvalidResponse, nil, "invalid"),
			reason: DiscoveryReasonInvalidCatalog,
		},
		{
			name:   "rate limited",
			err:    model.NewSDKError(model.ErrCodeRequestLimit, nil, "limited"),
			reason: DiscoveryReasonRateLimited,
		},
		{
			name:   "invalid argument",
			err:    model.NewSDKError(model.ErrCodeAPIInvalidArgument, nil, "invalid"),
			reason: DiscoveryReasonInvalidRequest,
		},
		{
			name:   "closed SDK",
			err:    model.NewSDKError(model.ErrCodeInvalidStateError, nil, "closed"),
			reason: DiscoveryReasonClosed,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			catalog := &fakeAgentCatalog{err: test.err}
			runtime := newAutoDiscoveryRuntime(t, catalog, nil)
			discovery, err := runtime.NewAutoDiscovery(
				WithAutoDiscoveryInvoker(&fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}),
				WithStaticFallback(func(context.Context, string) (StaticAgent, bool) {
					return StaticAgent{Namespace: "Production", Service: "static-agent"}, true
				}),
			)
			require.NoError(t, err)
			result, err := callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
				discoverAgentsInput{Query: "billing"})
			require.NoError(t, err)
			output := result.(discoverAgentsOutput)
			require.Equal(t, test.reason, output.Reason)
			require.Empty(t, output.Candidates)
			require.Equal(t, test.reason == DiscoveryReasonStaticFallback, output.Fallback != nil)
		})
	}
}

func TestAutoDiscoveryBoundsCatalogCall(t *testing.T) {
	tests := []struct {
		name     string
		fallback bool
		reason   string
	}{
		{name: "unavailable", reason: DiscoveryReasonUnavailable},
		{name: "static fallback", fallback: true, reason: DiscoveryReasonStaticFallback},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime := newAutoDiscoveryRuntime(t, contextBlockingCatalog{}, func(config *adapterconfig.Config) {
				config.PolarisRequestTimeout = 20 * time.Millisecond
			})
			options := []AutoDiscoveryOption{
				WithAutoDiscoveryInvoker(&fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}),
			}
			if test.fallback {
				options = append(options, WithStaticFallback(func(
					context.Context, string,
				) (StaticAgent, bool) {
					return StaticAgent{Namespace: "Production", Service: "static-agent"}, true
				}))
			}
			discovery, err := runtime.NewAutoDiscovery(options...)
			require.NoError(t, err)

			result, err := callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
				discoverAgentsInput{Query: "billing"})
			require.NoError(t, err)
			require.Equal(t, test.reason, result.(discoverAgentsOutput).Reason)
		})
	}
}

func TestAutoDiscoveryPreservesCallerCancellation(t *testing.T) {
	runtime := newAutoDiscoveryRuntime(t, contextBlockingCatalog{}, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(&fakeAgentInvoker{}))
	require.NoError(t, err)
	callerCtx, cancel := context.WithCancel(context.Background())
	cancel()
	ctx := frameworkagent.NewInvocationContext(callerCtx, frameworkagent.NewInvocation())

	_, err = callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.ErrorIs(t, err, context.Canceled)
}

func TestAutoDiscoveryBoundsStaticFallback(t *testing.T) {
	catalog := &fakeAgentCatalog{
		err: model.NewSDKError(model.ErrCodeNetworkError, nil, "unavailable"),
	}
	runtime := newAutoDiscoveryRuntime(t, catalog, func(config *adapterconfig.Config) {
		config.PolarisRequestTimeout = 20 * time.Millisecond
	})
	discovery, err := runtime.NewAutoDiscovery(
		WithAutoDiscoveryInvoker(&fakeAgentInvoker{}),
		WithStaticFallback(func(ctx context.Context, _ string) (StaticAgent, bool) {
			<-ctx.Done()
			return StaticAgent{}, false
		}),
	)
	require.NoError(t, err)

	result, err := callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	require.Equal(t, DiscoveryReasonUnavailable, result.(discoverAgentsOutput).Reason)
}

func TestAutoDiscoveryUsesCatalogContextProvider(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(
		WithAutoDiscoveryInvoker(&fakeAgentInvoker{}),
		WithCatalogContext(func(ctx context.Context) (context.Context, error) {
			return WithCatalogToken(ctx, "call-token"), nil
		}),
	)
	require.NoError(t, err)
	_, err = callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	require.Len(t, catalog.contexts, 1)
	token, ok := catalogToken(catalog.contexts[0])
	require.True(t, ok)
	require.Equal(t, "call-token", token)
}

func TestAutoDiscoveryPropagatesCatalogContextToInvocation(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(
		WithAutoDiscoveryInvoker(invoker),
		WithCatalogContext(func(ctx context.Context) (context.Context, error) {
			return WithCatalogToken(ctx, "call-token"), nil
		}),
	)
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	search, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	candidateID := search.(discoverAgentsOutput).Candidates[0].CandidateID
	result, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: candidateID, Task: "refund"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.(invokeAgentOutput).Status)
	require.Len(t, invoker.Contexts(), 1)
	token, ok := catalogToken(invoker.Contexts()[0])
	require.True(t, ok)
	require.Equal(t, "call-token", token)
}

func TestAutoDiscoveryRejectsAmbiguousCatalogCredentials(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	rt := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := rt.NewAutoDiscovery()
	require.NoError(t, err)
	for _, outgoing := range []metadata.MD{
		{catalogTokenHeader: {"single"}},
		{catalogTokenHeader: {"first"}, "X-Polaris-Token": {"second"}},
	} {
		ctx := WithCatalogToken(metadata.NewOutgoingContext(newAutoInvocationContext(), outgoing), "explicit")
		result, err := discovery.discover(ctx, discoverAgentsInput{Query: "billing"})
		require.NoError(t, err)
		require.Equal(t, DiscoveryReasonInvalidRequest, result.Reason)
		require.Empty(t, result.Candidates)
	}
	require.Empty(t, catalog.contexts)
}

func TestAutoDiscoveryRejectsCandidateAfterCredentialChanges(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	invoker := &fakeAgentInvoker{}
	discovery, err := newAutoDiscoveryRuntime(t, catalog, nil).NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	search, err := discovery.discover(WithCatalogToken(ctx, "first"), discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	require.Len(t, search.Candidates, 1)
	result, err := discovery.invoke(WithCatalogToken(ctx, "second"), invokeAgentInput{
		CandidateID: search.Candidates[0].CandidateID, Task: "test task",
	})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCandidateUnauthorized, result.Status)
	require.Len(t, catalog.contexts, 1)
	require.Empty(t, invoker.Requests())
}

func TestAutoDiscoveryPreservesCallerCancellationWithDetachedCatalogContext(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	rt := newAutoDiscoveryRuntime(t, catalog, nil)
	ctx, cancel := context.WithCancel(newAutoInvocationContext())
	defer cancel()
	discovery, err := rt.NewAutoDiscovery(WithCatalogContext(func(context.Context) (context.Context, error) {
		cancel()
		return WithCatalogToken(context.Background(), "caller-token"), nil
	}))
	require.NoError(t, err)
	out, err := discovery.discover(ctx, discoverAgentsInput{Query: "billing"})
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, out.Candidates)
	require.Empty(t, catalog.contexts)
}

func TestAutoDiscoveryUsesEarlierCatalogDeadline(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	rt := newAutoDiscoveryRuntime(t, catalog, nil)
	parentDeadline := time.Now().Add(time.Second)
	ctx, cancel := context.WithDeadline(newAutoInvocationContext(), parentDeadline)
	defer cancel()
	for _, providerDeadline := range []time.Time{parentDeadline.Add(time.Second), parentDeadline.Add(-500 * time.Millisecond)} {
		provided, stop := context.WithDeadline(context.Background(), providerDeadline)
		discovery, err := rt.NewAutoDiscovery(WithCatalogContext(func(context.Context) (context.Context, error) {
			return WithCatalogToken(provided, "caller-token"), nil
		}))
		require.NoError(t, err)
		call, cleanup, err := discovery.boundedCatalogContext(ctx)
		require.NoError(t, err)
		deadline, ok := call.Deadline()
		require.True(t, ok)
		expected := parentDeadline
		if providerDeadline.Before(expected) {
			expected = providerDeadline
		}
		require.Equal(t, expected, deadline)
		invocation, ok := frameworkagent.InvocationFromContext(call)
		require.True(t, ok)
		require.NotNil(t, invocation)
		cleanup()
		stop()
	}
}

func TestAutoDiscoveryUsesConfiguredTokenWhenCallContextHasNone(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	runtime := newAutoDiscoveryRuntime(t, catalog, func(config *adapterconfig.Config) {
		config.PolarisToken = "configured-token"
	})
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(&fakeAgentInvoker{}))
	require.NoError(t, err)
	_, err = callAutoDiscoveryTool(t, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	token, ok := CatalogTokenFromContext(catalog.contexts[0])
	require.True(t, ok)
	require.Equal(t, "configured-token", token)
}

func TestAutoDiscoveryPropagatesAndTightensHopBudget(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	invoker := &fakeAgentInvoker{result: &AgentInvocationResult{Status: InvocationStatusCompleted}}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	search, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	candidateID := search.(discoverAgentsOutput).Candidates[0].CandidateID

	chainCtx := agentchain.WithContext(ctx, agentchain.Context{ID: "chain-1", HopCount: 2, MaxHops: 5})
	result, err := callAutoDiscoveryToolInContext(t, chainCtx, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: candidateID, Task: "refund"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.(invokeAgentOutput).Status)
	require.Len(t, invoker.Requests(), 1)
	require.Equal(t, agentchain.Context{ID: "chain-1", HopCount: 3, MaxHops: 3},
		invoker.Requests()[0].Chain)

	limitCtx := agentchain.WithContext(ctx, agentchain.Context{ID: "chain-1", HopCount: 3, MaxHops: 3})
	result, err = callAutoDiscoveryToolInContext(t, limitCtx, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: candidateID, Task: "refund"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusHopLimitExceeded, result.(invokeAgentOutput).Status)
	require.Len(t, invoker.Requests(), 1)
}

func TestAutoDiscoveryStaticMatcherHidesTools(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(
		WithAutoDiscoveryInvoker(&fakeAgentInvoker{}),
		WithStaticTargetMatcher(func(context.Context) bool { return true }),
	)
	require.NoError(t, err)
	for _, candidate := range discovery.Tools() {
		require.False(t, discovery.ToolFilter()(context.Background(), candidate))
	}
	other := &namedTool{name: "other"}
	require.True(t, discovery.ToolFilter()(context.Background(), other))

	ctx := newAutoInvocationContext()
	_, err = callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.ErrorContains(t, err, "statically matched run")
	_, err = callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: "candidate", Task: "refund"})
	require.ErrorContains(t, err, "statically matched run")
	_, err = discovery.DiscoverSubAgents(ctx, "billing", nil)
	require.ErrorContains(t, err, "statically matched run")
	require.Empty(t, catalog.namespace)
}

func TestAutoDiscoveryRequiresInvocationContext(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(&fakeAgentInvoker{}))
	require.NoError(t, err)
	callable := discovery.Tools()[0].(tool.CallableTool)
	_, err = callable.Call(context.Background(), []byte(`{"query":"billing"}`))
	require.ErrorContains(t, err, "invocation context")
	var nilContext context.Context
	_, err = discovery.DiscoverSubAgents(nilContext, "billing", nil)
	require.ErrorContains(t, err, "requires a context")
	_, err = callable.Call(nilContext, []byte(`{"query":"billing"}`))
	require.ErrorContains(t, err, "requires a context")
	require.Empty(t, catalog.contexts)
}

func TestAutoDiscoveryInvocationFailureIsBounded(t *testing.T) {
	catalog := &fakeAgentCatalog{response: catalogResponse(catalogService("billing-refunds"))}
	invoker := &fakeAgentInvoker{err: errors.New("transport failed")}
	runtime := newAutoDiscoveryRuntime(t, catalog, nil)
	discovery, err := runtime.NewAutoDiscovery(WithAutoDiscoveryInvoker(invoker))
	require.NoError(t, err)
	ctx := newAutoInvocationContext()
	search, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), DiscoverAgentsToolName,
		discoverAgentsInput{Query: "billing"})
	require.NoError(t, err)
	candidateID := search.(discoverAgentsOutput).Candidates[0].CandidateID
	result, err := callAutoDiscoveryToolInContext(t, ctx, discovery.Tools(), InvokeAgentToolName,
		invokeAgentInput{CandidateID: candidateID, Task: "refund"})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusInvocationFailed, result.(invokeAgentOutput).Status)
	require.NotContains(t, result.(invokeAgentOutput).Message, "transport failed")
}

func TestTruncateRunes(t *testing.T) {
	require.Equal(t, "abc", truncateRunes("abc", 3))
	require.Equal(t, "退款", truncateRunes("退款完成", 2))
}

func TestCandidateQueryFeaturesAreBounded(t *testing.T) {
	query := strings.Repeat("ab ", 2000) + strings.Repeat("退款", 2000)
	features := newCandidateQuery(query)
	require.LessOrEqual(t, len(features.tokens), maxCandidateQueryTokens)
	require.LessOrEqual(t, len(features.bigrams), maxCandidateQueryBigrams)
	require.Equal(t, 100, features.score("xxab"))
	require.Equal(t, 10, features.score("xx退款"))
}

type namedTool struct {
	name string
}

func (t *namedTool) Declaration() *tool.Declaration {
	return &tool.Declaration{Name: t.name}
}

func intPointer(value int) *int {
	return &value
}
