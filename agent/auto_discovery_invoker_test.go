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
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	a2aclient "trpc.group/trpc-go/trpc-a2a-go/v2/client"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil"
	agentcardtest "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil/agentcard"
)

type recordingInstanceLister struct {
	mu       sync.Mutex
	requests []*api.GetInstancesRequest
	response *model.InstancesResponse
	err      error
}

func (l *recordingInstanceLister) GetInstances(
	request *api.GetInstancesRequest,
) (*model.InstancesResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests = append(l.requests, request)
	return l.response, l.err
}

func TestNewAgentInvocationResult(t *testing.T) {
	message := protocol.NewMessage(protocol.MessageRoleAgent, []*protocol.Part{
		protocol.NewTextPart("hello"),
		protocol.NewDataPart(map[string]any{"ignored": true}),
		protocol.NewTextPart("hello"),
		protocol.NewTextPart("world"),
	})
	result, err := newAgentInvocationResult(protocol.NewSendMessageResponseMessage(&message))
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.Status)
	require.Equal(t, "hello\nworld", result.Text)

	completed := &protocol.Task{
		ID: "task-1",
		Status: protocol.TaskStatus{
			State:   protocol.TaskStateCompleted,
			Message: protocol.NewAgentText("status"),
		},
		Artifacts: []protocol.Artifact{{
			ArtifactID: "artifact-1",
			Parts: []*protocol.Part{
				protocol.NewTextPart("status"),
				protocol.NewTextPart("artifact"),
			},
		}},
	}
	result, err = newAgentInvocationResult(protocol.NewSendMessageResponseTask(completed))
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.Status)
	require.Equal(t, "task-1", result.TaskID)
	require.Equal(t, "status\nartifact", result.Text)

	for state, expected := range map[protocol.TaskState]string{
		protocol.TaskStateInputRequired: InvocationStatusInputRequired,
		protocol.TaskStateAuthRequired:  InvocationStatusAuthRequired,
		protocol.TaskStateFailed:        InvocationStatusFailed,
		protocol.TaskStateRejected:      InvocationStatusFailed,
		protocol.TaskStateCanceled:      InvocationStatusFailed,
		protocol.TaskStateSubmitted:     InvocationStatusPending,
		protocol.TaskStateWorking:       InvocationStatusPending,
	} {
		task := &protocol.Task{
			ID: "task-2",
			Status: protocol.TaskStatus{
				State:   state,
				Message: protocol.NewAgentText(string(state)),
			},
		}
		result, err = newAgentInvocationResult(protocol.NewSendMessageResponseTask(task))
		require.NoError(t, err)
		require.Equal(t, expected, result.Status)
		require.Equal(t, string(state), result.Text)
	}

	_, err = newAgentInvocationResult(nil)
	require.Error(t, err)
	_, err = newAgentInvocationResult(&protocol.SendMessageResponse{})
	require.Error(t, err)
	_, err = newAgentInvocationResult(protocol.NewSendMessageResponseTask(&protocol.Task{}))
	require.Error(t, err)
}

func TestPolarisAgentInvokerQueriesOnlySelectedCandidate(t *testing.T) {
	type capturedRequest struct {
		headers http.Header
		params  protocol.SendMessageParams
	}
	captured := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var envelope struct {
			ID     json.RawMessage            `json:"id"`
			Params protocol.SendMessageParams `json:"params"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		captured <- capturedRequest{headers: request.Header.Clone(), params: envelope.Params}
		message := protocol.NewMessage(protocol.MessageRoleAgent,
			[]*protocol.Part{protocol.NewTextPart("remote result")})
		payload, err := json.Marshal(struct {
			JSONRPC string                        `json:"jsonrpc"`
			ID      json.RawMessage               `json:"id"`
			Result  *protocol.SendMessageResponse `json:"result"`
		}{"2.0", envelope.ID, protocol.NewSendMessageResponseMessage(&message)})
		if err != nil {
			http.Error(writer, "invalid response", http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(payload)
	}))
	defer server.Close()
	host, port := serverHostPort(t, server.URL)
	instance := testutil.InstanceWithMetadata(
		"instance", host, uint32(port), true, false,
		agentcardtest.CardMetadata(t, host, port))
	lister := &recordingInstanceLister{response: testutil.InstancesResponse(instance)}
	runtime := newInvokerRuntime(t, lister)
	candidate := AgentCandidate{Namespace: "Production", Service: "customer-agent", Source: "catalog"}
	clientFactoryCalls := 0
	requestFactoryCalls := 0
	invoker := &polarisAgentInvoker{
		runtime: runtime,
		clientOptions: func(_ context.Context, actual AgentCandidate) ([]a2aclient.Option, error) {
			clientFactoryCalls++
			require.Equal(t, candidate.Service, actual.Service)
			return []a2aclient.Option{
				a2aclient.WithHTTPClient(server.Client()),
				a2aclient.WithTimeout(time.Second),
				a2aclient.WithProtocolBinding(protocol.ProtocolBindingHTTPJSON),
				a2aclient.WithTenant("spoofed-tenant"),
				nil,
			}, nil
		},
		requestOptions: func(_ context.Context, actual AgentCandidate) ([]a2aclient.RequestOption, error) {
			requestFactoryCalls++
			require.Equal(t, candidate.Service, actual.Service)
			return []a2aclient.RequestOption{
				a2aclient.WithRequestHeader("X-Custom", "custom"),
				a2aclient.WithRequestHeaders(map[string]string{
					agentchain.HeaderChainID: "spoofed",
					agentchain.HeaderMaxHops: "5",
				}),
				nil,
			}, nil
		},
	}
	chain := agentchain.Context{ID: "chain-1", HopCount: 1, MaxHops: 3}

	result, err := invoker.Invoke(context.Background(), AgentInvocationRequest{
		Candidate: candidate,
		Task:      "refund order 123",
		CallerKey: "caller-1",
		Chain:     chain,
	})
	require.NoError(t, err)
	require.Equal(t, InvocationStatusCompleted, result.Status)
	require.Equal(t, "remote result", result.Text)
	require.Equal(t, 1, clientFactoryCalls)
	require.Equal(t, 1, requestFactoryCalls)
	require.Len(t, lister.requests, 1)
	require.Equal(t, "Production", lister.requests[0].Namespace)
	require.Equal(t, "customer-agent", lister.requests[0].Service)

	request := <-captured
	require.Equal(t, chain.ID, request.headers.Get(agentchain.HeaderChainID))
	require.Equal(t, "1", request.headers.Get(agentchain.HeaderHopCount))
	require.Equal(t, "3", request.headers.Get(agentchain.HeaderMaxHops))
	require.Equal(t, "custom", request.headers.Get("X-Custom"))
	require.Len(t, request.params.Message.Parts, 1)
	require.Equal(t, "refund order 123", request.params.Message.Parts[0].TextContent())
	require.Empty(t, request.params.Tenant)
}

func TestPolarisAgentInvokerBoundsRemoteCall(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		select {
		case <-request.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	host, port := serverHostPort(t, server.URL)
	instance := testutil.InstanceWithMetadata(
		"instance", host, uint32(port), true, false,
		agentcardtest.CardMetadata(t, host, port))
	lister := &recordingInstanceLister{response: testutil.InstancesResponse(instance)}
	config := adapterconfig.DefaultConfig()
	config.Namespace = "Production"
	config.ServiceName = "coordinator"
	config.AgentName = "coordinator"
	config.PolarisRequestTimeout = 20 * time.Millisecond
	runtime, err := New(WithConfig(config), WithConsumerAPI(lister))
	require.NoError(t, err)
	require.NoError(t, runtime.Prepare(context.Background()))
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })
	invoker := &polarisAgentInvoker{
		runtime: runtime,
		clientOptions: func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
			return []a2aclient.Option{a2aclient.WithHTTPClient(server.Client())}, nil
		},
	}

	_, err = invoker.Invoke(context.Background(), AgentInvocationRequest{
		Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent", Source: "catalog"},
		Task:      "task",
		CallerKey: "caller",
		Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
	})
	close(release)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestPolarisAgentInvokerRequiresContextAwareListerForPerCallCredentials(t *testing.T) {
	lister := &recordingInstanceLister{response: testutil.InstancesResponse()}
	runtime := newInvokerRuntime(t, lister)
	invoker := &polarisAgentInvoker{runtime: runtime, requireContextLister: true}

	_, err := invoker.Invoke(context.Background(), AgentInvocationRequest{
		Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent"},
		Task:      "task",
		CallerKey: "caller",
		Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
	})
	require.ErrorContains(t, err, "context-aware instance lister")
	require.Empty(t, lister.requests)
}

func TestPolarisAgentInvokerRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Content-Length", "2048")
		_, _ = writer.Write(make([]byte, 2048))
	}))
	defer server.Close()
	host, port := serverHostPort(t, server.URL)
	instance := testutil.InstanceWithMetadata(
		"instance", host, uint32(port), true, false,
		agentcardtest.CardMetadata(t, host, port))
	lister := &recordingInstanceLister{response: testutil.InstancesResponse(instance)}
	runtime := newInvokerRuntime(t, lister)
	invoker := &polarisAgentInvoker{
		runtime:          runtime,
		maxResponseBytes: 1024,
		clientOptions: func(context.Context, AgentCandidate) ([]a2aclient.Option, error) {
			return []a2aclient.Option{a2aclient.WithHTTPClient(server.Client())}, nil
		},
	}

	_, err := invoker.Invoke(context.Background(), AgentInvocationRequest{
		Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent", Source: "catalog"},
		Task:      "task",
		CallerKey: "caller",
		Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
	})
	require.ErrorIs(t, err, errA2AResponseTooLarge)
}

func TestPolarisAgentInvokerClassifiesCandidateResolution(t *testing.T) {
	tests := []struct {
		name     string
		lister   *recordingInstanceLister
		expected string
	}{
		{
			name: "unauthorized",
			lister: &recordingInstanceLister{
				err: model.NewSDKError(model.ErrCodeUnauthorized, nil, "denied"),
			},
			expected: InvocationStatusCandidateUnauthorized,
		},
		{
			name:     "no instance",
			lister:   &recordingInstanceLister{response: testutil.InstancesResponse()},
			expected: InvocationStatusCandidateUnavailable,
		},
		{
			name: "service not found",
			lister: &recordingInstanceLister{
				err: model.NewSDKError(model.ErrCodeServiceNotFound, nil, "missing"),
			},
			expected: InvocationStatusCandidateUnavailable,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime := newInvokerRuntime(t, test.lister)
			invoker := &polarisAgentInvoker{runtime: runtime}
			result, err := invoker.Invoke(context.Background(), AgentInvocationRequest{
				Candidate: AgentCandidate{Namespace: "Production", Service: "customer-agent"},
				Task:      "task",
				CallerKey: "caller",
				Chain:     agentchain.Context{ID: "chain-1", HopCount: 0, MaxHops: 3},
			})
			require.NoError(t, err)
			require.Equal(t, test.expected, result.Status)
		})
	}
}

func newInvokerRuntime(t *testing.T, lister *recordingInstanceLister) *Runtime {
	t.Helper()
	config := adapterconfig.DefaultConfig()
	config.Namespace = "Production"
	config.ServiceName = "coordinator"
	config.AgentName = "coordinator"
	runtime, err := New(WithConfig(config), WithConsumerAPI(lister))
	require.NoError(t, err)
	require.NoError(t, runtime.Prepare(context.Background()))
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })
	return runtime
}

func serverHostPort(t *testing.T, rawURL string) (string, int) {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)
	host, portValue, err := net.SplitHostPort(parsed.Host)
	require.NoError(t, err)
	port, err := strconv.Atoi(portValue)
	require.NoError(t, err)
	return host, port
}
