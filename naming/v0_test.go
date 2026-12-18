/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package naming

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	a2aclientv0 "trpc.group/trpc-go/trpc-a2a-go/client"
	a2aprotocolv0 "trpc.group/trpc-go/trpc-a2a-go/protocol"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	a2aagentv0 "trpc.group/trpc-go/trpc-agent-go/agent/a2aagent"
	a2aagent "trpc.group/trpc-go/trpc-agent-go/agent/a2aagent/v1"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil"
	agentcardtest "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil/agentcard"
)

const (
	v0WorkingFrame   = `{"kind":"status-update","taskId":"task","contextId":"context","status":{"state":"working"},"final":false}`
	v0CompletedFrame = `{"kind":"status-update","taskId":"task","contextId":"context","status":{"state":"completed"},"final":true}`
	v0DirectMessage  = `{"kind":"message","role":"agent","messageId":"reply","parts":[{"kind":"text","text":"hello"}]}`
)

func v0AgentInstance(t *testing.T, id string, port int) model.Instance {
	t.Helper()
	cfg := testutil.ProviderConfig()
	cfg.A2AVersion = "0.3"
	cfg.AdvertisePort = port
	cardJSON := fmt.Sprintf(`{
		"name": "customer-agent",
		"description": "legacy customer agent",
		"version": "1.2.3",
		"url": "http://127.0.0.1:%d/a2a",
		"preferredTransport": "JSONRPC",
		"protocolVersion": "0.2.5",
		"capabilities": {"streaming": true},
		"defaultInputModes": ["text/plain"],
		"defaultOutputModes": ["text/plain"],
		"skills": [{"id": "answer", "name": "answer", "description": "answer", "tags": ["support"]}]
	}`, port)
	metadata, err := agentcard.BuildAgentInstanceMetadataFromRaw(
		cfg, agentcard.SchemaVersionV03, []byte(cardJSON),
	)
	require.NoError(t, err)
	return testutil.InstanceWithMetadata(id, "127.0.0.1", uint32(port), true, false, metadata)
}

type v0RPCRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

func newV0A2AServer(
	t *testing.T,
	handler func(w http.ResponseWriter, req v0RPCRequest),
) *httptest.Server {
	t.Helper()
	return newV0A2AServerAtPath(t, "", handler)
}

func newV0A2AServerAtPath(
	t *testing.T,
	path string,
	handler func(w http.ResponseWriter, req v0RPCRequest),
) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path != "" && r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			t.Errorf("read v0 A2A request: %v", err)
			return
		}
		var request v0RPCRequest
		if err := json.Unmarshal(body, &request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			t.Errorf("decode v0 A2A request %q: %v", string(body), err)
			return
		}
		handler(w, request)
	}))
	t.Cleanup(server.Close)
	return server
}

func v0RequestID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage(`"test"`)
	}
	return id
}

func writeV0JSONRPCResult(w http.ResponseWriter, id json.RawMessage, result string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, v0RequestID(id), result)
}

func writeV0SSE(w http.ResponseWriter, id json.RawMessage, results ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for _, result := range results {
		_, _ = fmt.Fprintf(
			w,
			"data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n\n",
			v0RequestID(id),
			result,
		)
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func TestRemoteAgentV0ReportsA2AProtocolCompletion(t *testing.T) {
	for _, tc := range []struct {
		name       string
		streaming  bool
		httpStatus int
		response   string
		frames     []string
		status     model.RetStatus
		code       int32
	}{
		{
			name: "direct message", response: v0DirectMessage,
			status: model.RetSuccess,
		},
		{
			name:     "task completed",
			response: `{"kind":"task","id":"task","contextId":"context","status":{"state":"completed"}}`,
			status:   model.RetSuccess,
		},
		{
			name:     "task failed",
			response: `{"kind":"task","id":"task","contextId":"context","status":{"state":"failed"}}`,
			status:   model.RetFail, code: -1,
		},
		{
			name:     "task submitted",
			response: `{"kind":"task","id":"task","contextId":"context","status":{"state":"submitted"}}`,
			status:   model.RetUnknown, code: -1,
		},
		{
			name: "forbidden", httpStatus: http.StatusForbidden,
			response: `{"jsonrpc":"2.0","error":{"code":-32603,"message":"forbidden"}}`,
			status:   model.RetFail, code: http.StatusForbidden,
		},
		{
			name: "stream complete", streaming: true,
			frames: []string{v0WorkingFrame, v0CompletedFrame},
			status: model.RetSuccess,
		},
		{
			name: "incomplete stream", streaming: true,
			frames: []string{v0WorkingFrame},
			status: model.RetFail, code: -1,
		},
		{
			name: "unavailable stream", streaming: true, httpStatus: http.StatusServiceUnavailable,
			status: model.RetFail, code: http.StatusServiceUnavailable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			expectedMethod := "message/send"
			if tc.streaming {
				expectedMethod = "message/stream"
			}
			server := newV0A2AServer(t, func(w http.ResponseWriter, req v0RPCRequest) {
				if req.Method != expectedMethod {
					t.Errorf("v0 A2A method = %q, want %q", req.Method, expectedMethod)
				}
				if tc.httpStatus != 0 && tc.httpStatus != http.StatusOK {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.httpStatus)
					_, _ = io.WriteString(w, tc.response)
					return
				}
				if tc.streaming {
					writeV0SSE(w, req.ID, tc.frames...)
					return
				}
				writeV0JSONRPCResult(w, req.ID, tc.response)
			})
			port := server.Listener.Addr().(*net.TCPAddr).Port
			instance := v0AgentInstance(t, "v0-agent", port)
			reporter := &reportingInstanceLister{
				FakeInstanceLister: &testutil.FakeInstanceLister{
					Responses: []*model.InstancesResponse{testutil.InstancesResponse(instance)},
				},
				calls: make(chan *api.ServiceCallResult, 2),
			}
			resolver, err := newTestResolver(reporter)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, resolver.Close()) })
			remote, err := resolver.NewRemoteAgentWithBinding(ctx, "caller", "JSONRPC")
			require.NoError(t, err)
			info := remote.Info()
			require.Equal(t, "customer-agent", info.Name)
			require.Equal(t, "legacy customer agent", info.Description)
			require.Empty(t, reporter.calls, "discovery does not report a call")

			start := time.Now()
			invocation := agent.NewInvocation()
			streaming := tc.streaming
			invocation.RunOptions.Stream = &streaming
			events, err := remote.Run(ctx, invocation)
			require.NoError(t, err)
			for range events {
			}
			call := takeA2ACall(t, reporter.calls)
			require.NoError(t, resolver.Close())
			require.Empty(t, reporter.calls)

			expectedHTTPStatus := tc.httpStatus
			if expectedHTTPStatus == 0 {
				expectedHTTPStatus = http.StatusOK
			}
			require.Same(t, instance, call.CalledInstance)
			require.Equal(t, model.InstanceTypeA2A, call.InstanceType)
			require.Equal(t, expectedMethod, call.Method)
			require.Equal(t, expectedHTTPStatus, call.HTTPStatus)
			require.False(t, call.CompletedAt.IsZero())
			require.Equal(t, tc.status, call.RetStatus)
			require.Equal(t, tc.code, *call.RetCode)
			require.Positive(t, *call.Delay)
			require.False(t, call.Timestamp.Before(start))
			require.Equal(t, call.CompletedAt.Add(-*call.Delay), call.Timestamp)
		})
	}
}

func TestA2ACallFromV0PreservesCompletionFields(t *testing.T) {
	completedAt := time.Unix(1700000000, 123456789)
	cause := errors.New("stream failed")
	frameErr := errors.New("bad frame")
	for _, tc := range []struct {
		state a2aprotocolv0.TaskState
		want  a2aTaskState
	}{
		{a2aprotocolv0.TaskStateSubmitted, a2aTaskStateSubmitted},
		{a2aprotocolv0.TaskStateWorking, a2aTaskStateWorking},
		{a2aprotocolv0.TaskStateInputRequired, a2aTaskStateInput},
		{a2aprotocolv0.TaskStateCompleted, a2aTaskStateCompleted},
		{a2aprotocolv0.TaskStateCanceled, a2aTaskStateCanceled},
		{a2aprotocolv0.TaskStateFailed, a2aTaskStateFailed},
		{a2aprotocolv0.TaskStateRejected, a2aTaskStateRejected},
		{a2aprotocolv0.TaskStateAuthRequired, a2aTaskStateAuth},
		{a2aprotocolv0.TaskStateUnknown, a2aTaskStateUnknown},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			call := a2aCallFromV0(a2aclientv0.CallCompletion{
				Operation:        "message/stream",
				HTTPStatus:       http.StatusBadGateway,
				ResultKind:       a2aclientv0.CallResultTask,
				TaskState:        tc.state,
				Err:              cause,
				StreamEventError: frameErr,
				CompletedAt:      completedAt,
				Duration:         3 * time.Second,
			})
			require.Equal(t, "message/stream", call.Operation)
			require.Equal(t, http.StatusBadGateway, call.HTTPStatus)
			require.Equal(t, a2aCallResultTask, call.ResultKind)
			require.Equal(t, tc.want, call.TaskState)
			require.ErrorIs(t, call.Err, cause)
			require.ErrorIs(t, call.StreamEventError, frameErr)
			require.Equal(t, completedAt, call.CompletedAt)
			require.Equal(t, 3*time.Second, call.Duration)
		})
	}
	require.Equal(t, model.RetSuccess, a2aCallStatus(a2aCallFromV0(a2aclientv0.CallCompletion{
		Operation: "message/send", HTTPStatus: http.StatusOK, ResultKind: a2aclientv0.CallResultMessage,
	})))
	require.Equal(t, model.RetSuccess, a2aCallStatus(a2aCallFromV0(a2aclientv0.CallCompletion{
		Operation: "message/send", HTTPStatus: http.StatusOK, ResultKind: a2aclientv0.CallResultTask,
		TaskState: a2aprotocolv0.TaskStateCompleted,
	})))
	require.Equal(t, model.RetFail, a2aCallStatus(a2aCallFromV0(a2aclientv0.CallCompletion{
		Operation: "message/send", HTTPStatus: http.StatusOK, ResultKind: a2aclientv0.CallResultTask,
		TaskState: a2aprotocolv0.TaskStateFailed,
	})))
	require.Equal(t, model.RetUnknown, a2aCallStatus(a2aCallFromV0(a2aclientv0.CallCompletion{
		Operation: "message/send", HTTPStatus: http.StatusOK, ResultKind: a2aclientv0.CallResultTask,
		TaskState: a2aprotocolv0.TaskStateCanceled,
	})))
}

func TestResolverSelectsV0FactoriesByProtocolVersion(t *testing.T) {
	server := newV0A2AServer(t, func(w http.ResponseWriter, req v0RPCRequest) {
		writeV0JSONRPCResult(w, req.ID, v0DirectMessage)
	})
	port := server.Listener.Addr().(*net.TCPAddr).Port
	instance := v0AgentInstance(t, "v0-agent", port)
	resolver, err := newTestResolver(&testutil.FakeInstanceLister{
		Responses: []*model.InstancesResponse{testutil.InstancesResponse(instance)},
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resolver.Close()) })
	var v2Calls, v0Calls atomic.Int32
	remote, err := resolver.NewRemoteAgentWithBindingAndProtocolOptions(
		context.Background(), "caller", "JSONRPC",
		RemoteAgentProtocolOptions{
			V2: []RemoteAgentOptionsFactory{
				func(context.Context) ([]a2aagent.Option, error) {
					v2Calls.Add(1)
					return nil, errors.New("v2 factory must not be called for v0")
				},
			},
			V0: []RemoteAgentV0OptionsFactory{
				func(context.Context) ([]a2aagentv0.Option, error) {
					v0Calls.Add(1)
					return []a2aagentv0.Option{
						a2aagentv0.WithName("override-name"),
						a2aagentv0.WithDescription("override-description"),
					}, nil
				},
			},
		},
	)
	require.NoError(t, err)
	require.EqualValues(t, 1, v0Calls.Load())
	require.Zero(t, v2Calls.Load())
	info := remote.Info()
	require.Equal(t, "override-name", info.Name)
	require.Equal(t, "override-description", info.Description)
	invocation := agent.NewInvocation()
	streaming := false
	invocation.RunOptions.Stream = &streaming
	events, err := remote.Run(context.Background(), invocation)
	require.NoError(t, err)
	checkSuccessfulEvents(t, events)
	require.Zero(t, v2Calls.Load())
}

func TestRemoteAgentV0PreservesAdvertisedEndpointPath(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(strconv.FormatBool(streaming), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			expectedMethod := "message/send"
			if streaming {
				expectedMethod = "message/stream"
			}
			server := newV0A2AServerAtPath(t, "/a2a", func(w http.ResponseWriter, req v0RPCRequest) {
				if req.Method != expectedMethod {
					t.Errorf("v0 A2A method = %q, want %q", req.Method, expectedMethod)
				}
				if streaming {
					writeV0SSE(w, req.ID, v0WorkingFrame, v0CompletedFrame)
					return
				}
				writeV0JSONRPCResult(w, req.ID, v0DirectMessage)
			})
			port := server.Listener.Addr().(*net.TCPAddr).Port
			instance := v0AgentInstance(t, "v0-agent", port)
			resolver, err := newTestResolver(&testutil.FakeInstanceLister{
				Responses: []*model.InstancesResponse{testutil.InstancesResponse(instance)},
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, resolver.Close()) })
			remote, err := resolver.NewRemoteAgentWithBinding(ctx, "caller", "JSONRPC")
			require.NoError(t, err)
			invocation := agent.NewInvocation()
			stream := streaming
			invocation.RunOptions.Stream = &stream
			events, err := remote.Run(ctx, invocation)
			require.NoError(t, err)
			checkSuccessfulEvents(t, events)
		})
	}
}

func TestLegacyRemoteAgentConstructorRejectsV1FactoriesForV0(t *testing.T) {
	server := newV0A2AServerAtPath(t, "/a2a", func(w http.ResponseWriter, req v0RPCRequest) {
		writeV0JSONRPCResult(w, req.ID, v0DirectMessage)
	})
	port := server.Listener.Addr().(*net.TCPAddr).Port
	instance := v0AgentInstance(t, "v0-agent", port)
	resolver, err := newTestResolver(&testutil.FakeInstanceLister{
		Responses: []*model.InstancesResponse{testutil.InstancesResponse(instance)},
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resolver.Close()) })
	var factoryCalls atomic.Int32
	_, err = resolver.NewRemoteAgentWithBinding(
		context.Background(), "caller", "JSONRPC",
		func(context.Context) ([]a2aagent.Option, error) {
			factoryCalls.Add(1)
			return nil, nil
		},
	)
	require.ErrorIs(t, err, ErrProtocolOptionsMismatch)
	require.ErrorContains(t, err, "RemoteAgentProtocolOptions")
	require.Zero(t, factoryCalls.Load())
}

func TestResolverProtocolVersionFilter(t *testing.T) {
	v1Instance := testutil.InstanceWithMetadata(
		"a-v1", "127.0.0.1", 18080, true, false,
		agentcardtest.CardMetadata(t, "127.0.0.1", 18080),
	)
	v0Instance := v0AgentInstance(t, "b-v0", 18081)
	for _, tc := range []struct {
		filter string
		wantID string
	}{
		{filter: "1.0", wantID: "a-v1"},
		{filter: "0.2", wantID: "b-v0"},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			resolver, err := newTestResolver(&testutil.FakeInstanceLister{
				Responses: []*model.InstancesResponse{
					testutil.InstancesResponse(v1Instance, v0Instance),
				},
			})
			require.NoError(t, err)
			resolver.protocolVersion = tc.filter
			t.Cleanup(func() { require.NoError(t, resolver.Close()) })
			resolved, err := resolver.Resolve(context.Background(), "caller")
			require.NoError(t, err)
			require.Equal(t, tc.wantID, resolved.InstanceID)
		})
	}
}
