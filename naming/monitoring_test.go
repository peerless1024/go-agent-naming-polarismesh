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
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	a2aagent "trpc.group/trpc-go/trpc-agent-go/agent/a2aagent/v1"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil"
	agentcardtest "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/testutil/agentcard"
)

const (
	a2aWorkingFrame   = "data: {\"statusUpdate\":{\"taskId\":\"task\",\"contextId\":\"context\",\"status\":{\"state\":\"TASK_STATE_WORKING\"}}}\n\n"
	a2aCompletedFrame = "data: {\"statusUpdate\":{\"taskId\":\"task\",\"contextId\":\"context\",\"status\":{\"state\":\"TASK_STATE_COMPLETED\"}}}\n\n"
)

type reportingInstanceLister struct {
	*testutil.FakeInstanceLister
	calls   chan *api.ServiceCallResult
	release <-chan struct{}
	err     error
}

func (r *reportingInstanceLister) UpdateServiceCallResult(call *api.ServiceCallResult) error {
	r.calls <- call
	if r.release != nil {
		<-r.release
	}
	return r.err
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

func a2aHTTPJSONInstance(t *testing.T, id string, port int) model.Instance {
	t.Helper()
	cfg := testutil.ProviderConfig()
	cfg.AdvertisePort = port
	card, err := agentcard.NewAgentCard(cfg)
	require.NoError(t, err)
	card.SupportedInterfaces = append(card.SupportedInterfaces, protocol.AgentInterface{
		URL:             "http://" + net.JoinHostPort(cfg.AdvertiseHost, strconv.Itoa(port)) + "/agent",
		ProtocolBinding: protocol.ProtocolBindingHTTPJSON, ProtocolVersion: "1.0",
	})
	metadata, err := agentcard.BuildAgentInstanceMetadata(cfg, card)
	require.NoError(t, err)
	return testutil.InstanceWithMetadata(id, cfg.AdvertiseHost, uint32(port), true, false, metadata)
}

func TestRemoteAgentReportsA2AProtocolCompletion(t *testing.T) {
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
		{name: "stream complete", streaming: true, body: a2aWorkingFrame + "data: {\n\n" + a2aCompletedFrame, status: model.RetSuccess},
		{name: "incomplete stream", streaming: true, body: a2aWorkingFrame, status: model.RetFail, code: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			instance := a2aHTTPJSONInstance(t, "agent", 18080)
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
			require.NoError(t, resolver.Close())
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

func TestRemoteAgentReportsJSONRPCResponseReadFailure(t *testing.T) {
	const port = 18080
	instance := testutil.InstanceWithMetadata("agent", "127.0.0.1", port, true, false,
		agentcardtest.CardMetadata(t, "127.0.0.1", port))
	reporter := &reportingInstanceLister{
		FakeInstanceLister: &testutil.FakeInstanceLister{
			Responses: []*model.InstancesResponse{testutil.InstancesResponse(instance)},
		},
		calls: make(chan *api.ServiceCallResult, 2),
	}
	resolver, err := newTestResolver(reporter)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resolver.Close()) })
	transport := a2aMonitorTransport(func(req *http.Request) (*http.Response, error) {
		resp, err := (jsonRPCResponseTransport{}).RoundTrip(req)
		if err != nil {
			return nil, err
		}
		// The JSON-RPC client still decodes this complete JSON response.
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(resp.Body, iotest.ErrReader(io.ErrUnexpectedEOF)), resp.Body}
		return resp, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	remote, err := resolver.NewRemoteAgentWithBinding(ctx, "caller", protocol.ProtocolBindingJSONRPC, clientOptionsFactory(transport))
	require.NoError(t, err)
	events, err := remote.Run(ctx, agent.NewInvocation())
	require.NoError(t, err)
	checkSuccessfulEvents(t, events)
	report := takeA2ACall(t, reporter.calls)
	require.Same(t, instance, report.CalledInstance)
	require.Equal(t, protocol.MethodMessageSend, report.Method)
	require.Equal(t, http.StatusOK, report.HTTPStatus)
	require.Equal(t, model.RetFail, report.RetStatus)
	require.EqualValues(t, -1, *report.RetCode)
	require.NoError(t, resolver.Close())
	require.Empty(t, reporter.calls)
}

func TestRemoteAgentStreamKeepsSelectedInstance(t *testing.T) {
	first := a2aHTTPJSONInstance(t, "first", 18080)
	second := a2aHTTPJSONInstance(t, "second", 18081)
	reporter := &reportingInstanceLister{
		FakeInstanceLister: &testutil.FakeInstanceLister{Responses: []*model.InstancesResponse{
			testutil.InstancesResponse(first), testutil.InstancesResponse(first), testutil.InstancesResponse(second),
		}},
		calls: make(chan *api.ServiceCallResult, 4),
	}
	resolver, err := newTestResolver(reporter)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resolver.Close()) })
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	defer func() { _ = reader.Close() }()
	transport := a2aMonitorTransport(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		var body io.ReadCloser
		switch req.URL.Port() {
		case "18080":
			body = reader
		case "18081":
			body = io.NopCloser(strings.NewReader(a2aCompletedFrame))
		default:
			return nil, errors.New("unexpected instance")
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {protocol.MediaTypeEventStream}},
			Body: body, Request: req,
		}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	remote, err := resolver.NewRemoteAgentWithBinding(ctx, "caller", protocol.ProtocolBindingHTTPJSON,
		clientOptionsFactoryWithTimeout(transport, 3*time.Second))
	require.NoError(t, err)
	streaming := true
	firstRun := agent.NewInvocation()
	firstRun.RunOptions.Stream = &streaming
	oldEvents, err := remote.Run(ctx, firstRun)
	require.NoError(t, err)
	writeDone := make(chan error, 1)
	go func() {
		_, err := io.WriteString(writer, a2aWorkingFrame)
		writeDone <- err
	}()
	select {
	case err := <-writeDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("old A2A stream did not start")
	}

	secondRun := agent.NewInvocation()
	secondRun.RunOptions.Stream = &streaming
	newEvents, err := remote.Run(ctx, secondRun)
	require.NoError(t, err)
	checkSuccessfulEvents(t, newEvents)
	newReport := takeA2ACall(t, reporter.calls)
	require.Same(t, second, newReport.CalledInstance)
	require.Equal(t, protocol.MethodMessageStream, newReport.Method)
	require.Equal(t, model.RetSuccess, newReport.RetStatus)

	go func() {
		_, err := io.WriteString(writer, a2aCompletedFrame)
		_ = writer.Close()
		writeDone <- err
	}()
	checkSuccessfulEvents(t, oldEvents)
	require.NoError(t, <-writeDone)
	oldReport := takeA2ACall(t, reporter.calls)
	require.Same(t, first, oldReport.CalledInstance)
	require.Equal(t, protocol.MethodMessageStream, oldReport.Method)
	require.Equal(t, model.RetSuccess, oldReport.RetStatus)
	require.NoError(t, resolver.Close())
	require.Empty(t, reporter.calls)
}

func TestRemoteAgentDeliversTerminalEventWhileReporterIsBlocked(t *testing.T) {
	instance := a2aHTTPJSONInstance(t, "agent", 18080)
	release := make(chan struct{})
	reporter := &reportingInstanceLister{
		FakeInstanceLister: &testutil.FakeInstanceLister{
			Responses: []*model.InstancesResponse{testutil.InstancesResponse(instance)},
		},
		calls: make(chan *api.ServiceCallResult, 2), release: release, err: errors.New("report rejected"),
	}
	resolver, err := newTestResolver(reporter)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resolver.Close()) })
	defer close(release)
	transport := a2aMonitorTransport(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {protocol.MediaTypeEventStream}},
			Body: io.NopCloser(strings.NewReader(a2aCompletedFrame)), Request: req,
		}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	remote, err := resolver.NewRemoteAgentWithBinding(ctx, "caller", protocol.ProtocolBindingHTTPJSON, clientOptionsFactory(transport))
	require.NoError(t, err)
	invocation := agent.NewInvocation()
	streaming := true
	invocation.RunOptions.Stream = &streaming
	events, err := remote.Run(ctx, invocation)
	require.NoError(t, err)
	report := takeA2ACall(t, reporter.calls)
	require.Equal(t, model.RetSuccess, report.RetStatus)
	checkSuccessfulEvents(t, events)
	require.NoError(t, ctx.Err())
}
