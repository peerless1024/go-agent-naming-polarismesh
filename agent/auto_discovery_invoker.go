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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	a2aclient "trpc.group/trpc-go/trpc-a2a-go/v2/client"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
	adaptermetrics "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/metrics"
	adapternaming "trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
)

const maxA2AResponseBytes int64 = 4 * 1024 * 1024

var errA2AResponseTooLarge = errors.New("A2A response body exceeds the adapter limit")

type polarisAgentInvoker struct {
	runtime          *Runtime
	protocolBinding  string
	clientOptions    A2AClientOptionsFactory
	requestOptions   A2ARequestOptionsFactory
	maxResponseBytes int64
}

func (i *polarisAgentInvoker) Invoke(
	ctx context.Context, request AgentInvocationRequest,
) (*AgentInvocationResult, error) {
	return i.invoke(ctx, request, nil)
}

func (i *polarisAgentInvoker) invoke(
	ctx context.Context, request AgentInvocationRequest, admit func() error,
) (*AgentInvocationResult, error) {
	if i == nil || i.runtime == nil {
		return nil, errors.New("polaris agent invoker is not configured")
	}
	if err := request.Chain.Validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.New("polaris agent invoker requires a context")
	}
	if timeout := i.runtime.Config().PolarisRequestTimeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	lister, err := i.runtime.instanceLister()
	if err != nil {
		return nil, err
	}
	if _, ok := lister.(adapternaming.ContextInstanceLister); !ok {
		owner, _ := lister.(api.ConsumerAPI)
		if i.runtime.requiresContextLister(ctx, owner) {
			return nil, errors.New(
				"agent catalog credentials require a context-aware instance lister")
		}
	}
	resolver := adapternaming.NewResolver(adapternaming.ResolverOptions{
		Namespace:                 request.Candidate.Namespace,
		Service:                   request.Candidate.Service,
		Timeout:                   i.runtime.Config().PolarisRequestTimeout,
		Lister:                    lister,
		ProtocolBinding:           i.protocolBinding,
		ProtocolVersion:           protocol.ProtocolVersionV1,
		ExpectedAgentName:         request.Candidate.Service,
		RejectPushEmptyProtection: true,
		RequireInstanceOrigin:     true,
	})
	defer func() { _ = resolver.Close() }()
	resolveStarted := time.Now()
	resolved, err := resolver.ResolveWithBinding(ctx, request.CallerKey, i.protocolBinding)
	adaptermetrics.ReportAutoDiscoveryDuration(request.Candidate.Namespace, "resolve_instance", time.Since(resolveStarted))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if status, ok := candidateResolutionStatus(err); ok {
			return &AgentInvocationResult{Status: status}, nil
		}
		return nil, err
	}
	if resolved == nil {
		return nil, errors.New("polaris resolver returned an empty Agent")
	}
	client, err := i.newClient(ctx, request, resolved, admit)
	if err != nil {
		return nil, err
	}
	var requestOptions []a2aclient.RequestOption
	if i.requestOptions != nil {
		custom, err := i.requestOptions(ctx, request.Candidate)
		if err != nil {
			return nil, fmt.Errorf("create A2A request options: %w", err)
		}
		for _, option := range custom {
			if option != nil {
				requestOptions = append(requestOptions, option)
			}
		}
	}
	sendStarted := time.Now()
	response, err := client.SendMessage(ctx, protocol.SendMessageParams{
		RPCID: protocol.GenerateRPCID(),
		Message: protocol.NewMessage(
			protocol.MessageRoleUser,
			[]*protocol.Part{protocol.NewTextPart(request.Task)},
		),
	}, requestOptions...)
	adaptermetrics.ReportAutoDiscoveryDuration(request.Candidate.Namespace, "a2a", time.Since(sendStarted))
	if err != nil {
		return nil, err
	}
	return newAgentInvocationResult(response)
}

func (i *polarisAgentInvoker) newClient(
	ctx context.Context,
	request AgentInvocationRequest,
	resolved *adapternaming.ResolvedAgent,
	admit func() error,
) (*a2aclient.A2AClient, error) {
	options := make([]a2aclient.Option, 0, 5)
	if i.clientOptions != nil {
		custom, err := i.clientOptions(ctx, request.Candidate)
		if err != nil {
			return nil, fmt.Errorf("create A2A client options: %w", err)
		}
		for _, option := range custom {
			if option != nil {
				options = append(options, option)
			}
		}
	}
	// 目录和 AgentCard 已确认的协议绑定与租户最后应用，不能被自定义客户端选项覆盖。
	binding := strings.TrimSpace(resolved.ProtocolBinding)
	if binding == "" {
		binding = protocol.ProtocolBindingJSONRPC
	}
	options = append(options,
		a2aclient.WithProtocolBinding(binding),
		a2aclient.WithTenant(strings.TrimSpace(resolved.Tenant)),
		a2aclient.WithHTTPReqHandler(boundedA2AHTTPHandler{
			maxBytes: i.responseLimit(),
			chain:    request.Chain,
			admit:    admit,
		}),
	)
	client, err := a2aclient.NewA2AClient(resolved.Endpoint, options...)
	if err != nil {
		return nil, fmt.Errorf("create A2A client: %w", err)
	}
	return client, nil
}

func (i *polarisAgentInvoker) responseLimit() int64 {
	if i.maxResponseBytes > 0 {
		return i.maxResponseBytes
	}
	return maxA2AResponseBytes
}

type a2aHTTPStatusError int

func (e a2aHTTPStatusError) Error() string {
	return fmt.Sprintf("A2A endpoint returned HTTP status %d", e)
}

// boundedA2AHTTPHandler keeps the supplied transport and authentication, while
// finalizing the chain headers and admitting the call at the send boundary.
type boundedA2AHTTPHandler struct {
	maxBytes int64
	chain    ChainContext
	admit    func() error
}

func (h boundedA2AHTTPHandler) Handle(
	ctx context.Context, client *http.Client, request *http.Request,
) (*http.Response, error) {
	if client == nil {
		return nil, errors.New("A2A HTTP client is nil")
	}
	callClient := *client
	callClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	callClient.Transport = a2aInvocationTransport{base: client.Transport, chain: h.chain, admit: h.admit}
	response, err := callClient.Do(request.WithContext(ctx))
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		return nil, fmt.Errorf("A2A HTTP request failed: %w", err)
	}
	if response == nil || response.Body == nil {
		return nil, errors.New("A2A HTTP response body is nil")
	}
	bodyReader := response.Body
	defer func() { _ = bodyReader.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, a2aHTTPStatusError(response.StatusCode)
	}
	if response.ContentLength > h.maxBytes {
		return nil, fmt.Errorf("%w: content length %d exceeds %d",
			errA2AResponseTooLarge, response.ContentLength, h.maxBytes)
	}
	body, err := io.ReadAll(io.LimitReader(bodyReader, h.maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read A2A response: %w", err)
	}
	if int64(len(body)) > h.maxBytes {
		return nil, errA2AResponseTooLarge
	}
	if response.ContentLength >= 0 && int64(len(body)) != response.ContentLength {
		return nil, io.ErrUnexpectedEOF
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	return response, nil
}

type a2aInvocationTransport struct {
	base  http.RoundTripper
	chain ChainContext
	admit func() error
}

func (t a2aInvocationTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	sendRequest := request.Clone(request.Context())
	agentchain.SetHeaders(sendRequest.Header, t.chain)
	// Stop the underlying transport from retrying a request with a message
	// body. Keep the original GetBody for net/http's 307/308 handling.
	sendRequest.GetBody = nil
	err := sendRequest.Context().Err()
	if err == nil && t.admit != nil {
		// Admission and search invalidation use the same lock. Once admitted,
		// this call proceeds without holding the lock during network I/O.
		err = t.admit()
	}
	if err != nil {
		if sendRequest.Body != nil {
			_ = sendRequest.Body.Close()
		}
		return nil, err
	}
	return base.RoundTrip(sendRequest)
}

func (r *Runtime) instanceLister() (adapternaming.InstanceLister, error) {
	if err := r.ensureConsumerAPI(); err != nil {
		return nil, err
	}
	r.stateMu.RLock()
	lister := r.consumerAPI
	state := r.state
	r.stateMu.RUnlock()
	if state == runtimeStateClosed {
		return nil, ErrClosed
	}
	if lister == nil {
		return nil, errors.New("polaris instance lister is not configured")
	}
	return lister, nil
}

func candidateResolutionStatus(err error) (string, bool) {
	var sdkError model.SDKError
	if errors.As(err, &sdkError) {
		switch sdkError.ErrorCode() {
		case model.ErrCodeUnauthorized:
			return InvocationStatusCandidateUnauthorized, true
		case model.ErrCodeServiceNotFound, model.ErrCodeAPIInstanceNotFound:
			return InvocationStatusCandidateUnavailable, true
		}
	}
	if errors.Is(err, adapternaming.ErrNoAvailableInstance) {
		return InvocationStatusCandidateUnavailable, true
	}
	return "", false
}

func newAgentInvocationResult(response *protocol.SendMessageResponse) (*AgentInvocationResult, error) {
	if response == nil {
		return nil, errors.New("A2A SendMessage returned an empty response")
	}
	if message := response.GetMessage(); message != nil {
		return &AgentInvocationResult{
			Status: InvocationStatusCompleted,
			Text:   textFromParts(message.Parts),
		}, nil
	}
	task := response.GetTask()
	if task == nil {
		return nil, errors.New("A2A SendMessage returned neither a message nor a task")
	}
	statusText := ""
	statusSegments := []string(nil)
	if task.Status.Message != nil {
		statusSegments = textSegmentsFromParts(task.Status.Message.Parts)
		statusText = joinTextSegments(statusSegments...)
	}
	result := &AgentInvocationResult{TaskID: task.ID}
	switch task.Status.State {
	case protocol.TaskStateCompleted:
		result.Status = InvocationStatusCompleted
		segments := append([]string(nil), statusSegments...)
		for _, artifact := range task.Artifacts {
			segments = append(segments, textSegmentsFromParts(artifact.Parts)...)
		}
		result.Text = joinTextSegments(segments...)
	case protocol.TaskStateInputRequired:
		result.Status = InvocationStatusInputRequired
		result.Text = statusText
	case protocol.TaskStateAuthRequired:
		result.Status = InvocationStatusAuthRequired
		result.Text = statusText
	case protocol.TaskStateFailed, protocol.TaskStateRejected, protocol.TaskStateCanceled:
		result.Status = InvocationStatusFailed
		result.Text = statusText
	case protocol.TaskStateSubmitted, protocol.TaskStateWorking:
		result.Status = InvocationStatusPending
		result.Text = statusText
	default:
		return nil, fmt.Errorf("A2A SendMessage returned unsupported task state %q", task.Status.State)
	}
	return result, nil
}

func textFromParts(parts []*protocol.Part) string {
	return joinTextSegments(textSegmentsFromParts(parts)...)
}

func textSegmentsFromParts(parts []*protocol.Part) []string {
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if text := part.TextContent(); text != "" {
			segments = append(segments, text)
		}
	}
	return segments
}

func joinTextSegments(segments ...string) string {
	seen := make(map[string]struct{}, len(segments))
	result := make([]string, 0, len(segments))
	for _, segment := range segments {
		if segment == "" {
			continue
		}
		if _, exists := seen[segment]; exists {
			continue
		}
		seen[segment] = struct{}{}
		result = append(result, segment)
	}
	return strings.Join(result, "\n")
}
