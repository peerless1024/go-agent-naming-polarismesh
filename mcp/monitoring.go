/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	adaptermetrics "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/metrics"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

// ToolCallCompletion describes one logical tool call against a Polaris instance.
type ToolCallCompletion struct {
	Instance     model.Instance
	EndpointPath string
	ToolName     string
	// HTTPStatus is the status of the last tool POST attempt, or zero if the
	// attempt received no response or bypassed the adapter's HTTP handler.
	HTTPStatus  int
	CompletedAt time.Time
	Duration    time.Duration
	RetStatus   model.RetStatus
}

type toolCallObservationKey struct{}

type toolCallHTTPObservation struct {
	mu     sync.Mutex
	status int
	err    error
}

func (o *toolCallHTTPObservation) record(response *http.Response, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.status = 0
	if response != nil {
		o.status = response.StatusCode
	}
	o.err = err
}

func (o *toolCallHTTPObservation) result() (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.status, o.err
}

func isToolCallPOST(request *http.Request) bool {
	if request.Method != http.MethodPost || request.GetBody == nil {
		return false
	}
	// Read a copy so auxiliary MCP POSTs cannot overwrite the tool response.
	body, err := request.GetBody()
	if err != nil {
		return false
	}
	defer func() { _ = body.Close() }()
	var envelope struct {
		Method string `json:"method"`
	}
	return json.NewDecoder(body).Decode(&envelope) == nil && envelope.Method == trpcmcp.MethodToolsCall
}

func toolCallStatus(result *trpcmcp.CallToolResult, callErr, transportErr error, httpStatus int) model.RetStatus {
	if callErr != nil || transportErr != nil {
		// The pinned transport does not wrap the original HTTP handler error.
		return adaptermetrics.CallErrorStatus(errors.Join(callErr, transportErr))
	}
	if result == nil || result.IsError || httpStatus >= 300 {
		return model.RetFail
	}
	return model.RetSuccess
}

func (p *Pool) reportToolCall(ctx context.Context, call ToolCallCompletion) {
	if reporter := p.config.Reporter; reporter != nil {
		_ = reporter.UpdateServiceCallResult(&api.ServiceCallResult{ServiceCallResult: model.ServiceCallResult{
			CalledInstance: call.Instance,
			Method:         trpcmcp.MethodToolsCall,
			RetStatus:      call.RetStatus,
			RetCode:        adaptermetrics.CallRetCode(call.RetStatus, call.HTTPStatus),
			Delay:          &call.Duration,
			Timestamp:      call.CompletedAt.Add(-call.Duration),
			InstanceType:   model.InstanceTypeMCP,
		}})
	}
	if onCompletion := p.config.OnCallCompletion; onCompletion != nil {
		onCompletion(ctx, call)
	}
}
