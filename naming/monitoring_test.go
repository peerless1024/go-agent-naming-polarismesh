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
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	a2aagent "trpc.group/trpc-go/trpc-agent-go/agent/a2aagent/v1"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil"
)

type reportingInstanceLister struct {
	*testutil.FakeInstanceLister
	calls chan *api.ServiceCallResult
}

func (r *reportingInstanceLister) UpdateServiceCallResult(call *api.ServiceCallResult) error {
	r.calls <- call
	return nil
}

func takeA2ACall(t *testing.T, calls <-chan *api.ServiceCallResult) *api.ServiceCallResult {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(time.Second):
		t.Fatal("A2A call was not reported")
		return nil
	}
}

type a2aMonitorTransport func(*http.Request) (*http.Response, error)

func (f a2aMonitorTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRemoteAgentReportsA2AProtocolCompletion(t *testing.T) {
	const (
		working   = "data: {\"statusUpdate\":{\"taskId\":\"task\",\"contextId\":\"context\",\"status\":{\"state\":\"TASK_STATE_WORKING\"}}}\n\n"
		completed = "data: {\"statusUpdate\":{\"taskId\":\"task\",\"contextId\":\"context\",\"status\":{\"state\":\"TASK_STATE_COMPLETED\"}}}\n\n"
	)
	for _, tc := range []struct {
		name       string
		streaming  bool
		body       string
		httpStatus int
		requestErr error
		status     model.RetStatus
		code       int32
	}{
		{name: "submitted", body: `{"task":{"status":{"state":"TASK_STATE_SUBMITTED"}}}`, status: model.RetUnknown, code: -1},
		{name: "waiting input", body: `{"task":{"status":{"state":"TASK_STATE_INPUT_REQUIRED"}}}`, status: model.RetUnknown, code: -1},
		{name: "remote failure", body: `{"task":{"status":{"state":"TASK_STATE_FAILED"}}}`, status: model.RetFail, code: -1},
		{name: "forbidden", httpStatus: http.StatusForbidden, status: model.RetFail, code: http.StatusForbidden},
		{name: "unavailable", streaming: true, httpStatus: http.StatusServiceUnavailable, status: model.RetFail, code: http.StatusServiceUnavailable},
		{name: "timeout", requestErr: &net.DNSError{IsTimeout: true}, status: model.RetTimeout, code: -1},
		{name: "canceled", requestErr: context.Canceled, status: model.RetUnknown, code: -1},
		{name: "stream complete", streaming: true, body: working + "data: {\n\n" + completed, status: model.RetSuccess},
		{name: "incomplete stream", streaming: true, body: working, status: model.RetFail, code: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			cfg := testutil.ProviderConfig()
			card, err := agentcard.NewAgentCard(cfg)
			require.NoError(t, err)
			card.SupportedInterfaces = append(card.SupportedInterfaces, protocol.AgentInterface{
				URL: "http://127.0.0.1:19001/agent", ProtocolBinding: protocol.ProtocolBindingHTTPJSON, ProtocolVersion: "1.0",
			})
			metadata, err := agentcard.BuildAgentInstanceMetadata(cfg, card)
			require.NoError(t, err)
			instance := testutil.InstanceWithMetadata("agent", "127.0.0.1", 18080, true, false, metadata)
			reporter := &reportingInstanceLister{
				FakeInstanceLister: &testutil.FakeInstanceLister{
					Responses: []*model.InstancesResponse{testutil.InstancesResponse(instance)},
				},
				calls: make(chan *api.ServiceCallResult, 2),
			}
			resolver, err := newTestResolver(reporter)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, resolver.Close()) })
			factory := clientOptionsFactory(a2aMonitorTransport(func(req *http.Request) (*http.Response, error) {
				_ = req.Body.Close()
				if tc.requestErr != nil {
					return nil, tc.requestErr
				}
				status := tc.httpStatus
				if status == 0 {
					status = http.StatusOK
				}
				mediaType := protocol.MediaTypeJSON
				if tc.streaming {
					mediaType = protocol.MediaTypeEventStream
				}
				return &http.Response{
					StatusCode: status, Header: http.Header{"Content-Type": {mediaType}},
					Body: io.NopCloser(strings.NewReader(tc.body)), Request: req,
				}, nil
			}))
			remote, err := resolver.NewRemoteAgentWithBinding(ctx, "caller", protocol.ProtocolBindingHTTPJSON,
				func(ctx context.Context) ([]a2aagent.Option, error) {
					options, err := factory(ctx)
					return append(options, a2aagent.WithEnableStreaming(tc.streaming)), err
				},
			)
			require.NoError(t, err)
			require.Empty(t, reporter.calls, "discovery does not report a call")

			start := time.Now()
			stream, err := remote.Run(ctx, agent.NewInvocation())
			require.NoError(t, err)
			for range stream {
			}
			call := takeA2ACall(t, reporter.calls)
			require.Empty(t, reporter.calls)
			operation := protocol.MethodMessageSend
			if tc.streaming {
				operation = protocol.MethodMessageStream
			}
			expectedHTTPStatus := tc.httpStatus
			if tc.requestErr == nil && expectedHTTPStatus == 0 {
				expectedHTTPStatus = http.StatusOK
			}
			require.Same(t, instance, call.CalledInstance)
			require.Equal(t, model.InstanceTypeA2A, call.InstanceType)
			require.Equal(t, operation, call.Method)
			require.Equal(t, expectedHTTPStatus, call.HTTPStatus)
			require.False(t, call.CompletedAt.IsZero())
			require.Equal(t, tc.status, call.RetStatus)
			require.Equal(t, tc.code, *call.RetCode)
			require.Positive(t, *call.Delay)
			require.False(t, call.Timestamp.Before(start))
		})
	}
}
