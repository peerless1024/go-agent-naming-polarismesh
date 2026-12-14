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
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	adaptermetrics "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/metrics"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

const (
	maxToolLabelLength    = 256
	maxDistinctToolLabels = 1024
	invalidToolLabel      = "__invalid__"
	overflowToolLabel     = "__overflow__"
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

// toolCallObservingTransport records the status of each actual tool POST, even
// when the HTTP client follows the response with a GET.
type toolCallObservingTransport struct {
	next http.RoundTripper
}

func (t toolCallObservingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.next.RoundTrip(request)
	ctx := request.Context()
	if request.Method == http.MethodPost && trpcmcp.RPCMethodFromContext(ctx) == trpcmcp.MethodToolsCall {
		if observation, _ := ctx.Value(toolCallObservationKey{}).(*toolCallHTTPObservation); observation != nil {
			observation.record(response, err)
		}
	}
	return response, err
}

func (t toolCallObservingTransport) CloseIdleConnections() {
	if transport, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		transport.CloseIdleConnections()
	}
}

func toolCallStatus(result *trpcmcp.CallToolResult, callErr, transportErr error) model.RetStatus {
	if callErr != nil || transportErr != nil {
		return adaptermetrics.CallErrorStatus(errors.Join(callErr, transportErr))
	}
	if result == nil || result.IsError {
		return model.RetFail
	}
	return model.RetSuccess
}

// toolLabel bounds caller-controlled Tool label cardinality and escapes valid
// names that could collide with an aggregate label.
func (p *Pool) toolLabel(name string) string {
	if name == "" || len(name) > maxToolLabelLength || !utf8.ValidString(name) ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return invalidToolLabel
	}
	switch strings.TrimLeft(name, "\\") {
	case invalidToolLabel, overflowToolLabel:
		name = "\\" + name
	}
	p.toolLabelMu.Lock()
	defer p.toolLabelMu.Unlock()
	if p.toolLabels == nil {
		p.toolLabels = make(map[string]struct{})
	}
	if _, ok := p.toolLabels[name]; ok {
		return name
	}
	if len(p.toolLabels) >= maxDistinctToolLabels {
		return overflowToolLabel
	}
	p.toolLabels[name] = struct{}{}
	return name
}

func (p *Pool) reportToolCall(call ToolCallCompletion) {
	if p.reporter == nil {
		return
	}
	p.reporter.Submit(&api.ServiceCallResult{ServiceCallResult: model.ServiceCallResult{
		CalledInstance: call.Instance,
		Method:         trpcmcp.MethodToolsCall,
		ToolName:       p.toolLabel(call.ToolName),
		HTTPStatus:     call.HTTPStatus,
		CompletedAt:    call.CompletedAt,
		RetStatus:      call.RetStatus,
		RetCode:        adaptermetrics.CallRetCode(call.RetStatus, call.HTTPStatus),
		Delay:          &call.Duration,
		Timestamp:      call.CompletedAt.Add(-call.Duration),
		InstanceType:   model.InstanceTypeMCP,
	}}, false)
}
