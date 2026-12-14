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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	maxToolCallInspectBytes = 1 << 20
	maxToolLabelLength      = 256
	maxDistinctToolLabels   = 1024
	invalidToolLabel        = "__invalid__"
	overflowToolLabel       = "__overflow__"
)

type toolCallRequestBody struct {
	io.Reader
	io.Closer
}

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

// toolCallPOST reports whether the request carries the tools/call submission of
// the observed logical call. The SDK clears GetBody for task submissions to
// prevent replay, so their body is buffered and restored without restoring
// GetBody. Bodies larger than maxToolCallInspectBytes stay streamable and are
// not observed. Only tools/call is observed, so tool listing and task polling
// cannot overwrite the tool response.
func toolCallPOST(request *http.Request) (bool, error) {
	if request.Method != http.MethodPost {
		return false, nil
	}
	if request.GetBody != nil {
		// Read a copy so auxiliary MCP POSTs cannot overwrite the tool response.
		body, err := request.GetBody()
		if err != nil {
			return false, nil
		}
		defer func() { _ = body.Close() }()
		prefix, err := io.ReadAll(io.LimitReader(body, maxToolCallInspectBytes+1))
		if err != nil || len(prefix) > maxToolCallInspectBytes {
			return false, nil
		}
		return isToolCallBody(bytes.NewReader(prefix)), nil
	}
	if request.Body == nil {
		return false, nil
	}
	original := request.Body
	body, err := io.ReadAll(io.LimitReader(original, maxToolCallInspectBytes+1))
	if err != nil {
		_ = original.Close()
		return false, fmt.Errorf("read MCP request body: %w", err)
	}
	if len(body) > maxToolCallInspectBytes {
		// Preserve the unread stream without restoring GetBody or buffering it.
		request.Body = toolCallRequestBody{
			Reader: io.MultiReader(bytes.NewReader(body), original),
			Closer: original,
		}
		return false, nil
	}
	_ = original.Close()
	request.Body = io.NopCloser(bytes.NewReader(body))
	return isToolCallBody(bytes.NewReader(body)), nil
}

func isToolCallBody(body io.Reader) bool {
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

// toolLabel bounds caller-controlled Tool label cardinality while preserving
// valid names exactly. Invalid and overflow names use stable aggregate labels.
func (p *Pool) toolLabel(name string) string {
	if name == "" || len(name) > maxToolLabelLength || !utf8.ValidString(name) ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return invalidToolLabel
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

func (p *Pool) reportToolCall(ctx context.Context, call ToolCallCompletion) {
	if reporter := p.config.Reporter; reporter != nil {
		_ = reporter.UpdateServiceCallResult(&api.ServiceCallResult{ServiceCallResult: model.ServiceCallResult{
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
		}})
	}
	if onCompletion := p.config.OnCallCompletion; onCompletion != nil {
		onCompletion(ctx, call)
	}
}
