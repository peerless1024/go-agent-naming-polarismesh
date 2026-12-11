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
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/polarismesh/polaris-go/pkg/model"
	"google.golang.org/grpc/metadata"
	a2aclient "trpc.group/trpc-go/trpc-a2a-go/v2/client"
	frameworkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	frameworkevent "trpc.group/trpc-go/trpc-agent-go/event"
	frameworkmodel "trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
	adaptermetrics "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/metrics"
	"trpc.group/trpc-go/trpc-go/log"
)

const (
	// DiscoverAgentsToolName is the model-visible catalog search tool name.
	DiscoverAgentsToolName = "discover_agents"
	// InvokeAgentToolName is the model-visible selected Agent invocation tool name.
	InvokeAgentToolName = "invoke_agent"

	defaultDiscoverTopK      = 5
	maxDiscoverTopK          = 10
	maxDiscoverQueryRunes    = 4096
	maxInvokeTaskRunes       = 65536
	maxCandidateNameRunes    = 256
	maxCandidateQueryTokens  = 64
	maxCandidateQueryBigrams = 128
	maxCatalogServices       = 10000
	maxInvocationResultRunes = 128 * 1024
)

const (
	// DiscoveryReasonNoEligibleMatch means the catalog had no relevant candidate.
	DiscoveryReasonNoEligibleMatch = "no_eligible_match"
	// DiscoveryReasonUnavailable means the catalog could not be queried.
	DiscoveryReasonUnavailable = "discovery_unavailable"
	// DiscoveryReasonPermissionDenied means the caller cannot query the catalog.
	DiscoveryReasonPermissionDenied = "permission_denied"
	// DiscoveryReasonInvalidCatalog means the catalog response violated the contract.
	DiscoveryReasonInvalidCatalog = "invalid_catalog"
	// DiscoveryReasonRateLimited means the catalog request exceeded a server limit.
	DiscoveryReasonRateLimited = "rate_limited"
	// DiscoveryReasonCatalogTooLarge means the catalog exceeded the processing bound.
	DiscoveryReasonCatalogTooLarge = "catalog_too_large"
	// DiscoveryReasonStaticFallback means a statically configured Agent replaced the catalog result.
	DiscoveryReasonStaticFallback = "static_fallback"
	// DiscoveryReasonSuperseded means a newer search invalidated this search.
	DiscoveryReasonSuperseded = "search_superseded"
)

const (
	// InvocationStatusCompleted means the remote Agent returned a final result.
	InvocationStatusCompleted = "completed"
	// InvocationStatusInputRequired means the remote Agent needs another user input.
	InvocationStatusInputRequired = "input_required"
	// InvocationStatusAuthRequired means the remote Agent needs authorization.
	InvocationStatusAuthRequired = "auth_required"
	// InvocationStatusPending means the remote Agent returned a non-terminal task.
	InvocationStatusPending = "pending"
	// InvocationStatusFailed means the remote Agent rejected or failed the task.
	InvocationStatusFailed = "failed"
	// InvocationStatusCandidateUnavailable means the selected candidate has no usable instance.
	InvocationStatusCandidateUnavailable = "candidate_unavailable"
	// InvocationStatusCandidateUnauthorized means the selected candidate is no longer authorized.
	InvocationStatusCandidateUnauthorized = "candidate_unauthorized"
	// InvocationStatusCandidateExpired means the candidate ID is no longer current.
	InvocationStatusCandidateExpired = "candidate_expired"
	// InvocationStatusHopLimitExceeded means the delegation chain cannot make another call.
	InvocationStatusHopLimitExceeded = "hop_limit_exceeded"
	// InvocationStatusInvocationFailed means the remote call failed before returning a protocol result.
	InvocationStatusInvocationFailed = "invocation_failed"
)

// AgentSkillSummary is the bounded Skill information exposed to the model.
type AgentSkillSummary struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// AgentCandidate is one immutable candidate stored for a coordinator run.
type AgentCandidate struct {
	ID           string
	Namespace    string
	Service      string
	Description  string
	AgentCardURL string
	Skills       []AgentSkillSummary
	Source       string
}

// AgentInvocationRequest describes one selected remote Agent call.
type AgentInvocationRequest struct {
	Candidate AgentCandidate
	Task      string
	CallerKey string
	Chain     ChainContext
}

// AgentInvocationResult is the bounded result of one remote Agent call.
type AgentInvocationResult struct {
	Status string
	Text   string
	TaskID string
}

// AgentInvoker invokes one selected candidate.
type AgentInvoker interface {
	Invoke(ctx context.Context, request AgentInvocationRequest) (*AgentInvocationResult, error)
}

// CatalogContextProvider attaches per-call catalog credentials to ctx.
type CatalogContextProvider func(ctx context.Context) (context.Context, error)

// A2AClientOptionsFactory creates client options for one selected candidate.
// The default invoker applies the validated protocol binding, tenant, and a
// bounded response handler last, so custom options cannot override them.
// Use HTTP client and authentication options for transport customization.
type A2AClientOptionsFactory func(
	ctx context.Context, candidate AgentCandidate,
) ([]a2aclient.Option, error)

// A2ARequestOptionsFactory creates request options for one selected candidate.
type A2ARequestOptionsFactory func(
	ctx context.Context, candidate AgentCandidate,
) ([]a2aclient.RequestOption, error)

// StaticAgent identifies one statically configured fallback Agent.
type StaticAgent struct {
	Namespace string
	Service   string
}

// StaticFallback returns a statically configured Agent when the catalog is unavailable.
type StaticFallback func(ctx context.Context, query string) (StaticAgent, bool)

// StaticTargetMatcher reports whether the current run already has a static target.
type StaticTargetMatcher func(ctx context.Context) bool

// AutoDiscoveryOption configures one AutoDiscovery component.
type AutoDiscoveryOption func(*autoDiscoveryOptions)

type autoDiscoveryOptions struct {
	catalog         AgentCatalog
	invoker         AgentInvoker
	catalogContext  CatalogContextProvider
	clientOptions   A2AClientOptionsFactory
	requestOptions  A2ARequestOptionsFactory
	staticFallback  StaticFallback
	staticMatcher   StaticTargetMatcher
	protocolBinding string
}

// WithAutoDiscoveryCatalog overrides the Runtime Agent catalog.
func WithAutoDiscoveryCatalog(catalog AgentCatalog) AutoDiscoveryOption {
	return func(options *autoDiscoveryOptions) {
		options.catalog = catalog
	}
}

// WithAutoDiscoveryInvoker overrides the selected Agent invoker.
func WithAutoDiscoveryInvoker(invoker AgentInvoker) AutoDiscoveryOption {
	return func(options *autoDiscoveryOptions) {
		options.invoker = invoker
	}
}

// WithCatalogContext attaches per-call catalog credentials.
func WithCatalogContext(provider CatalogContextProvider) AutoDiscoveryOption {
	return func(options *autoDiscoveryOptions) {
		options.catalogContext = provider
	}
}

// WithA2AClientOptions creates A2A client options for each selected candidate.
func WithA2AClientOptions(factory A2AClientOptionsFactory) AutoDiscoveryOption {
	return func(options *autoDiscoveryOptions) {
		options.clientOptions = factory
	}
}

// WithA2ARequestOptions creates A2A request options for each selected candidate.
func WithA2ARequestOptions(factory A2ARequestOptionsFactory) AutoDiscoveryOption {
	return func(options *autoDiscoveryOptions) {
		options.requestOptions = factory
	}
}

// WithStaticFallback supplies a fallback Agent for an unavailable catalog.
func WithStaticFallback(fallback StaticFallback) AutoDiscoveryOption {
	return func(options *autoDiscoveryOptions) {
		options.staticFallback = fallback
	}
}

// WithStaticTargetMatcher hides discovery tools when a static target already matched.
func WithStaticTargetMatcher(matcher StaticTargetMatcher) AutoDiscoveryOption {
	return func(options *autoDiscoveryOptions) {
		options.staticMatcher = matcher
	}
}

// WithAutoDiscoveryProtocolBinding selects one A2A protocol binding for candidates.
func WithAutoDiscoveryProtocolBinding(binding string) AutoDiscoveryOption {
	return func(options *autoDiscoveryOptions) {
		options.protocolBinding = binding
	}
}

// AutoDiscovery owns the model-visible dynamic Agent discovery tools.
type AutoDiscovery struct {
	runtime         *Runtime
	config          adapterconfig.AutoDiscoveryConfig
	namespace       string
	selfService     string
	catalog         AgentCatalog
	invoker         AgentInvoker
	catalogContext  CatalogContextProvider
	staticFallback  StaticFallback
	staticMatcher   StaticTargetMatcher
	protocolBinding string
	stateKey        string
	tools           []tool.Tool
}

type discoverAgentsInput struct {
	Query string `json:"query" description:"Task description used to find a suitable Agent"`
	TopK  *int   `json:"top_k,omitempty" description:"Maximum candidates to return, from 1 to 10"`
}

type discoveredCandidate struct {
	CandidateID  string              `json:"candidate_id"`
	Name         string              `json:"name"`
	Description  string              `json:"description,omitempty"`
	Skills       []AgentSkillSummary `json:"skills"`
	AgentCardURL string              `json:"agentCardUrl,omitempty"`
}

type discoverAgentsOutput struct {
	Candidates []discoveredCandidate `json:"candidates"`
	Reason     string                `json:"reason,omitempty"`
}

type invokeAgentInput struct {
	CandidateID string `json:"candidate_id" description:"Opaque candidate ID returned by discover_agents"`
	Task        string `json:"task" description:"Task delegated to the selected Agent"`
}

type invokeAgentOutput struct {
	CandidateID string `json:"candidate_id"`
	Status      string `json:"status"`
	Text        string `json:"text,omitempty"`
	TaskID      string `json:"task_id,omitempty"`
	Message     string `json:"message,omitempty"`
}

// DiscoveredSubAgents contains lazy Agents for one request-scoped coordinator.
type DiscoveredSubAgents struct {
	Agents []frameworkagent.Agent
	Reason string
}

type discoveredAgent struct {
	discovery   *AutoDiscovery
	candidateID string
	info        frameworkagent.Info
}

type candidatePool struct {
	mu         sync.Mutex
	rootID     string
	generation uint64
	candidates map[string]AgentCandidate
}

type candidateQuery struct {
	normalized string
	tokens     []string
	bigrams    []string
}

var autoDiscoveryStateMu sync.Mutex

var (
	_ AgentInvoker         = (*polarisAgentInvoker)(nil)
	_ frameworkagent.Agent = (*discoveredAgent)(nil)
)

// NewAutoDiscovery creates the dynamic Agent discovery tools for this Runtime.
func (r *Runtime) NewAutoDiscovery(options ...AutoDiscoveryOption) (*AutoDiscovery, error) {
	if r == nil {
		return nil, errors.New("runtime is required")
	}
	config := r.Config()
	resolved := autoDiscoveryOptions{}
	for _, option := range options {
		if option != nil {
			option(&resolved)
		}
	}
	discovery := &AutoDiscovery{
		runtime:         r,
		config:          config.AutoDiscovery,
		namespace:       config.Namespace,
		selfService:     config.ServiceName,
		catalog:         resolved.catalog,
		catalogContext:  resolved.catalogContext,
		staticFallback:  resolved.staticFallback,
		staticMatcher:   resolved.staticMatcher,
		protocolBinding: resolved.protocolBinding,
		stateKey:        "polaris:auto-discovery:" + uuid.NewString(),
	}
	if !config.AutoDiscovery.Enabled {
		return discovery, nil
	}
	if err := config.AutoDiscovery.Validate(config.Namespace); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	discovery.invoker = resolved.invoker
	if discovery.invoker == nil {
		discovery.invoker = &polarisAgentInvoker{
			runtime:              r,
			protocolBinding:      resolved.protocolBinding,
			clientOptions:        resolved.clientOptions,
			requestOptions:       resolved.requestOptions,
			requireContextLister: resolved.catalogContext != nil,
		}
	}
	discovery.tools = []tool.Tool{
		function.NewFunctionTool(
			discovery.discover,
			function.WithName(DiscoverAgentsToolName),
			function.WithDescription(
				"Find authorized A2A Agents that can help with a task. "+
					"Use the returned candidate_id with invoke_agent."),
			function.WithConcurrencySafe(false),
		),
		function.NewFunctionTool(
			discovery.invoke,
			function.WithName(InvokeAgentToolName),
			function.WithDescription(
				"Invoke one Agent selected from the latest discover_agents result."),
			function.WithConcurrencySafe(false),
		),
	}
	return discovery, nil
}

// Enabled reports whether dynamic discovery is enabled.
func (d *AutoDiscovery) Enabled() bool {
	return d != nil && len(d.tools) > 0
}

// Tools returns the model-visible discovery tools. It is empty when disabled.
func (d *AutoDiscovery) Tools() []tool.Tool {
	if d == nil || len(d.tools) == 0 {
		return nil
	}
	return append([]tool.Tool(nil), d.tools...)
}

// ToolFilter hides discovery tools when a static target already matched.
func (d *AutoDiscovery) ToolFilter() tool.FilterFunc {
	return func(ctx context.Context, candidate tool.Tool) bool {
		if d == nil || candidate == nil || candidate.Declaration() == nil {
			return true
		}
		name := candidate.Declaration().Name
		if name != DiscoverAgentsToolName && name != InvokeAgentToolName {
			return true
		}
		if !d.Enabled() {
			return false
		}
		return !d.staticTargetMatched(ctx)
	}
}

func (d *AutoDiscovery) staticTargetMatched(ctx context.Context) bool {
	return d != nil && d.staticMatcher != nil && d.staticMatcher(ctx)
}

func (d *AutoDiscovery) discover(
	ctx context.Context, input discoverAgentsInput,
) (discoverAgentsOutput, error) {
	if d.staticTargetMatched(ctx) {
		return discoverAgentsOutput{}, errors.New("dynamic Agent discovery is disabled for a statically matched run")
	}
	query := strings.TrimSpace(input.Query)
	if query == "" {
		return discoverAgentsOutput{}, errors.New("query must not be empty")
	}
	if utf8.RuneCountInString(query) > maxDiscoverQueryRunes {
		return discoverAgentsOutput{}, fmt.Errorf("query exceeds %d characters", maxDiscoverQueryRunes)
	}
	topK, err := resolveTopK(input.TopK, d.config.MaxCandidates)
	if err != nil {
		return discoverAgentsOutput{}, err
	}
	pool, rootID, err := d.poolForContext(ctx)
	if err != nil {
		return discoverAgentsOutput{}, err
	}
	generation := pool.begin()
	started := time.Now()
	candidates, reason, err := d.searchCandidates(ctx, query, topK)
	if err != nil {
		return discoverAgentsOutput{}, err
	}
	if !pool.commit(generation, candidates) {
		reason = DiscoveryReasonSuperseded
		candidates = nil
	}
	output := discoverAgentsOutput{
		Candidates: make([]discoveredCandidate, 0, len(candidates)),
		Reason:     reason,
	}
	for _, candidate := range candidates {
		output.Candidates = append(output.Candidates, discoveredCandidate{
			CandidateID:  candidate.ID,
			Name:         candidate.Service,
			Description:  candidate.Description,
			Skills:       append([]AgentSkillSummary{}, candidate.Skills...),
			AgentCardURL: candidate.AgentCardURL,
		})
	}
	outcome := reason
	if outcome == "" {
		outcome = "success"
	}
	adaptermetrics.ReportAutoDiscoverySearch(d.namespace, outcome)
	log.Infof(
		"Polaris Agent auto discovery search: chain_id=%s namespace=%s outcome=%s matches=%d elapsed=%s",
		rootID, d.namespace, outcome, len(output.Candidates), time.Since(started))
	return output, nil
}

func (d *AutoDiscovery) searchCandidates(
	ctx context.Context, query string, topK int,
) ([]AgentCandidate, string, error) {
	catalogContext, cancel, err := d.boundedCatalogContext(ctx)
	if err != nil {
		return nil, "", err
	}
	defer cancel()
	catalog, err := d.agentCatalog()
	if err != nil {
		return nil, "", err
	}
	response, err := catalog.DiscoverAgentServices(catalogContext, d.namespace)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		log.Infof("Polaris Agent auto discovery catalog query failed: namespace=%s error=%v",
			d.namespace, err)
		reason := catalogErrorReason(err)
		if !canFallbackCatalogError(err) || d.staticFallback == nil {
			return nil, reason, nil
		}
		fallbackCtx, fallbackCancel := d.withRequestTimeout(ctx)
		defer fallbackCancel()
		fallback, ok := d.staticFallback(fallbackCtx, query)
		if !ok {
			return nil, reason, nil
		}
		candidate, valid := d.newStaticCandidate(fallback)
		if !valid {
			log.Warnf("Polaris Agent auto discovery ignored an invalid static fallback for namespace %s",
				d.namespace)
			return nil, reason, nil
		}
		adaptermetrics.ReportAutoDiscoveryFallback(d.namespace)
		return []AgentCandidate{candidate}, DiscoveryReasonStaticFallback, nil
	}
	if response == nil {
		return nil, DiscoveryReasonInvalidCatalog, nil
	}
	if len(response.Services) > maxCatalogServices {
		return nil, DiscoveryReasonCatalogTooLarge, nil
	}
	candidates := d.rankCandidates(response.Services, query, topK)
	if len(candidates) == 0 {
		return nil, DiscoveryReasonNoEligibleMatch, nil
	}
	return candidates, "", nil
}

func (d *AutoDiscovery) agentCatalog() (AgentCatalog, error) {
	if d.catalog != nil {
		return d.catalog, nil
	}
	catalog, err := d.runtime.ensureAgentCatalog()
	if err != nil {
		return nil, err
	}
	return catalog, nil
}

func (d *AutoDiscovery) revalidateCandidate(
	callerCtx context.Context, catalogCtx context.Context, candidate AgentCandidate,
) (string, error) {
	catalog, err := d.agentCatalog()
	if err != nil {
		return "", err
	}
	response, err := catalog.DiscoverAgentServices(catalogCtx, d.namespace)
	if err != nil {
		if callerCtx.Err() != nil {
			return "", callerCtx.Err()
		}
		log.Infof("Polaris Agent auto discovery candidate revalidation failed: namespace=%s service=%s error=%v",
			d.namespace, candidate.Service, err)
		if catalogErrorReason(err) == DiscoveryReasonPermissionDenied {
			return InvocationStatusCandidateUnauthorized, nil
		}
		return InvocationStatusCandidateUnavailable, nil
	}
	if response == nil || len(response.Services) > maxCatalogServices {
		return InvocationStatusCandidateUnavailable, nil
	}
	for _, service := range response.Services {
		if service.Namespace == candidate.Namespace && service.Name == candidate.Service {
			return "", nil
		}
	}
	log.Infof("Polaris Agent auto discovery candidate revalidation found no match: namespace=%s service=%s catalog_size=%d",
		d.namespace, candidate.Service, len(response.Services))
	return InvocationStatusCandidateExpired, nil
}

func (d *AutoDiscovery) invoke(
	ctx context.Context, input invokeAgentInput,
) (invokeAgentOutput, error) {
	if d.staticTargetMatched(ctx) {
		return invokeAgentOutput{}, errors.New("dynamic Agent discovery is disabled for a statically matched run")
	}
	candidateID := strings.TrimSpace(input.CandidateID)
	task := strings.TrimSpace(input.Task)
	if candidateID == "" {
		return invokeAgentOutput{}, errors.New("candidate_id must not be empty")
	}
	if task == "" {
		return invokeAgentOutput{}, errors.New("task must not be empty")
	}
	if utf8.RuneCountInString(task) > maxInvokeTaskRunes {
		return invokeAgentOutput{}, fmt.Errorf("task exceeds %d characters", maxInvokeTaskRunes)
	}
	pool, rootID, err := d.poolForContext(ctx)
	if err != nil {
		return invokeAgentOutput{}, err
	}
	candidate, generation, ok := pool.lookup(candidateID)
	if !ok {
		adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, InvocationStatusCandidateExpired)
		return invokeAgentOutput{
			CandidateID: candidateID,
			Status:      InvocationStatusCandidateExpired,
			Message:     "candidate is no longer current, run discover_agents again",
		}, nil
	}
	return d.invokeCandidate(ctx, rootID, pool, generation, candidateID, candidate, task)
}

func (d *AutoDiscovery) invokeCandidate(
	ctx context.Context,
	rootID string,
	pool *candidatePool,
	generation uint64,
	candidateID string,
	candidate AgentCandidate,
	task string,
) (invokeAgentOutput, error) {
	chain, err := d.chainForContext(ctx, rootID)
	if err != nil {
		return invokeAgentOutput{}, err
	}
	if chain.HopCount >= chain.MaxHops {
		adaptermetrics.ReportAutoDiscoveryHopLimit(d.namespace)
		adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, InvocationStatusHopLimitExceeded)
		log.Warnf("Polaris Agent auto discovery rejected a call at the hop limit: chain_id=%s hop=%d max=%d",
			chain.ID, chain.HopCount, chain.MaxHops)
		return invokeAgentOutput{
			CandidateID: candidateID,
			Status:      InvocationStatusHopLimitExceeded,
			Message:     "remote Agent hop limit reached",
		}, nil
	}
	callCtx, cancel, err := d.boundedCatalogContext(ctx)
	if err != nil {
		return invokeAgentOutput{}, err
	}
	defer cancel()
	if candidate.Source == "catalog" {
		status, err := d.revalidateCandidate(ctx, callCtx, candidate)
		if err != nil {
			return invokeAgentOutput{}, err
		}
		if status != "" {
			adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, status)
			message := "candidate is no longer visible, run discover_agents again"
			if status == InvocationStatusCandidateUnavailable {
				message = "candidate could not be revalidated"
			}
			return invokeAgentOutput{
				CandidateID: candidateID,
				Status:      status,
				Message:     message,
			}, nil
		}
	}
	if !pool.current(generation, candidateID) {
		adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, InvocationStatusCandidateExpired)
		return invokeAgentOutput{
			CandidateID: candidateID,
			Status:      InvocationStatusCandidateExpired,
			Message:     "candidate is no longer current, run discover_agents again",
		}, nil
	}
	chain.HopCount++
	started := time.Now()
	result, err := d.invoker.Invoke(callCtx, AgentInvocationRequest{
		Candidate: candidate,
		Task:      task,
		CallerKey: rootID,
		Chain:     chain,
	})
	if err != nil {
		if ctx.Err() != nil {
			return invokeAgentOutput{}, ctx.Err()
		}
		adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, InvocationStatusInvocationFailed)
		log.Warnf("Polaris Agent auto discovery invocation failed: chain_id=%s namespace=%s service=%s elapsed=%s error=%v",
			chain.ID, candidate.Namespace, candidate.Service, time.Since(started), err)
		return invokeAgentOutput{
			CandidateID: candidateID,
			Status:      InvocationStatusInvocationFailed,
			Message:     "remote Agent invocation failed",
		}, nil
	}
	if result == nil {
		return invokeAgentOutput{}, errors.New("agent invoker returned an empty result")
	}
	if result.Status == InvocationStatusCompleted && candidate.Source == "catalog" {
		adaptermetrics.ReportAutoDiscoveryHit(d.namespace)
	}
	adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, result.Status)
	log.Infof("Polaris Agent auto discovery invocation: chain_id=%s namespace=%s service=%s status=%s elapsed=%s",
		chain.ID, candidate.Namespace, candidate.Service, result.Status, time.Since(started))
	return invokeAgentOutput{
		CandidateID: candidateID,
		Status:      result.Status,
		Text:        truncateRunes(result.Text, maxInvocationResultRunes),
		TaskID:      result.TaskID,
	}, nil
}

// DiscoverSubAgents searches the catalog and returns lazy Agents for a
// request-scoped coordinator. Each Agent revalidates its candidate before Run.
func (d *AutoDiscovery) DiscoverSubAgents(
	ctx context.Context, query string, topK *int,
) (*DiscoveredSubAgents, error) {
	if !d.Enabled() {
		return &DiscoveredSubAgents{}, nil
	}
	if d.staticTargetMatched(ctx) {
		return nil, errors.New("dynamic Agent discovery is disabled for a statically matched run")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("query must not be empty")
	}
	if utf8.RuneCountInString(query) > maxDiscoverQueryRunes {
		return nil, fmt.Errorf("query exceeds %d characters", maxDiscoverQueryRunes)
	}
	resolvedTopK, err := resolveTopK(topK, d.config.MaxCandidates)
	if err != nil {
		return nil, err
	}
	pool, rootID, err := d.poolForContext(ctx)
	if err != nil {
		return nil, err
	}
	generation := pool.begin()
	started := time.Now()
	candidates, reason, err := d.searchCandidates(ctx, query, resolvedTopK)
	if err != nil {
		return nil, err
	}
	if !pool.commit(generation, candidates) {
		candidates = nil
		reason = DiscoveryReasonSuperseded
	}
	result := &DiscoveredSubAgents{
		Agents: make([]frameworkagent.Agent, 0, len(candidates)),
		Reason: reason,
	}
	for _, candidate := range candidates {
		candidate := candidate
		result.Agents = append(result.Agents, frameworkagent.NewLazyAgent(
			frameworkagent.Info{Name: candidate.Service, Description: candidate.Description},
			func(context.Context, frameworkagent.RunOptions) (frameworkagent.Agent, error) {
				return &discoveredAgent{
					discovery:   d,
					candidateID: candidate.ID,
					info: frameworkagent.Info{
						Name:        candidate.Service,
						Description: candidate.Description,
					},
				}, nil
			},
		))
	}
	outcome := reason
	if outcome == "" {
		outcome = "success"
	}
	adaptermetrics.ReportAutoDiscoverySearch(d.namespace, outcome)
	log.Infof(
		"Polaris Agent auto discovery sub-agent search: chain_id=%s namespace=%s outcome=%s matches=%d elapsed=%s",
		rootID, d.namespace, outcome, len(result.Agents), time.Since(started))
	return result, nil
}

func (a *discoveredAgent) Run(
	ctx context.Context, invocation *frameworkagent.Invocation,
) (<-chan *frameworkevent.Event, error) {
	if a == nil || a.discovery == nil || invocation == nil {
		return nil, errors.New("discovered Agent is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	task := strings.TrimSpace(invocation.Message.Content)
	if task == "" {
		return nil, errors.New("discovered Agent invocation message must not be empty")
	}
	runCtx := frameworkagent.NewInvocationContext(ctx, invocation)
	pool, rootID, err := a.discovery.poolForContext(runCtx)
	if err != nil {
		return nil, err
	}
	candidate, generation, ok := pool.lookup(a.candidateID)
	if !ok {
		return nil, errors.New("discovered Agent candidate is no longer current")
	}
	output, err := a.discovery.invokeCandidate(
		runCtx, rootID, pool, generation, a.candidateID, candidate, task)
	if err != nil {
		return nil, err
	}
	if output.Status != InvocationStatusCompleted {
		return nil, fmt.Errorf("discovered Agent returned status %s", output.Status)
	}
	events := make(chan *frameworkevent.Event, 1)
	events <- frameworkevent.NewResponseEvent(
		invocation.InvocationID,
		a.info.Name,
		&frameworkmodel.Response{
			Object:  frameworkmodel.ObjectTypeChatCompletion,
			Done:    true,
			Choices: []frameworkmodel.Choice{{Message: frameworkmodel.NewAssistantMessage(output.Text)}},
		},
	)
	close(events)
	return events, nil
}

func (a *discoveredAgent) Tools() []tool.Tool {
	return nil
}

func (a *discoveredAgent) Info() frameworkagent.Info {
	return a.info
}

func (a *discoveredAgent) SubAgents() []frameworkagent.Agent {
	return nil
}

func (a *discoveredAgent) FindSubAgent(string) frameworkagent.Agent {
	return nil
}

func (d *AutoDiscovery) poolForContext(ctx context.Context) (*candidatePool, string, error) {
	invocation, ok := frameworkagent.InvocationFromContext(ctx)
	if !ok || invocation == nil {
		return nil, "", errors.New("agent discovery requires a tRPC-Agent-Go invocation context")
	}
	rootID := rootInvocationID(invocation)
	if rootID == "" {
		return nil, "", errors.New("agent discovery invocation has no ID")
	}
	autoDiscoveryStateMu.Lock()
	defer autoDiscoveryStateMu.Unlock()
	state := invocation.RunOptions.RuntimeState
	if state == nil {
		state = make(map[string]any)
		invocation.RunOptions.RuntimeState = state
	}
	if existing, ok := state[d.stateKey].(*candidatePool); ok &&
		existing != nil && existing.rootID == rootID {
		return existing, rootID, nil
	}
	pool := &candidatePool{rootID: rootID, candidates: make(map[string]AgentCandidate)}
	state[d.stateKey] = pool
	return pool, rootID, nil
}

func rootInvocationID(invocation *frameworkagent.Invocation) string {
	seen := make(map[*frameworkagent.Invocation]struct{})
	for invocation != nil {
		if _, exists := seen[invocation]; exists {
			return ""
		}
		seen[invocation] = struct{}{}
		parent := invocation.GetParentInvocation()
		if parent == nil {
			return invocation.InvocationID
		}
		invocation = parent
	}
	return ""
}

func (d *AutoDiscovery) chainForContext(ctx context.Context, rootID string) (ChainContext, error) {
	chain, ok := agentchain.FromContext(ctx)
	if !ok {
		chain = ChainContext{ID: rootID, HopCount: 0, MaxHops: d.config.MaxHops}
	}
	if err := chain.Validate(); err != nil {
		return ChainContext{}, err
	}
	if chain.MaxHops > d.config.MaxHops {
		chain.MaxHops = d.config.MaxHops
	}
	return chain, nil
}

func (d *AutoDiscovery) catalogRequestContext(ctx context.Context) (context.Context, error) {
	if d.catalogContext != nil {
		provided, err := d.catalogContext(ctx)
		if err != nil {
			return nil, err
		}
		if provided == nil {
			return nil, errors.New("catalog context provider returned a nil context")
		}
		return provided, nil
	}
	token := strings.TrimSpace(d.runtime.Config().PolarisToken)
	if token == "" {
		return ctx, nil
	}
	if outgoing, ok := metadata.FromOutgoingContext(ctx); ok &&
		len(outgoing.Get("x-polaris-token")) > 0 {
		return ctx, nil
	}
	return metadata.AppendToOutgoingContext(ctx, "x-polaris-token", token), nil
}

func (d *AutoDiscovery) boundedCatalogContext(
	ctx context.Context,
) (context.Context, context.CancelFunc, error) {
	providerCtx, providerCancel := d.withRequestTimeout(ctx)
	catalogCtx, err := d.catalogRequestContext(providerCtx)
	if err != nil {
		providerCancel()
		return nil, nil, err
	}
	bounded, cancel := d.withRequestTimeout(catalogCtx)
	return bounded, func() {
		cancel()
		providerCancel()
	}, nil
}

func (d *AutoDiscovery) withRequestTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := d.runtime.Config().PolarisRequestTimeout
	if timeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func (d *AutoDiscovery) rankCandidates(
	services []AgentCatalogService, query string, topK int,
) []AgentCandidate {
	type scoredCandidate struct {
		candidate AgentCandidate
		score     int
	}
	seen := make(map[string]struct{}, len(services))
	scored := make([]scoredCandidate, 0, len(services))
	features := newCandidateQuery(query)
	for _, service := range services {
		if service.Namespace != d.namespace || service.Name == "" ||
			service.Name == d.selfService ||
			!validCandidateName(service.Name) {
			continue
		}
		key := service.Namespace + "\x00" + service.Name
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		score := features.score(service.Name)
		if score == 0 {
			continue
		}
		scored = append(scored, scoredCandidate{
			candidate: AgentCandidate{
				ID:        uuid.NewString(),
				Namespace: service.Namespace,
				Service:   service.Name,
				Skills:    []AgentSkillSummary{},
				Source:    "catalog",
			},
			score: score,
		})
	}
	sort.SliceStable(scored, func(left, right int) bool {
		if scored[left].score != scored[right].score {
			return scored[left].score > scored[right].score
		}
		return scored[left].candidate.Service < scored[right].candidate.Service
	})
	if len(scored) > topK {
		scored = scored[:topK]
	}
	candidates := make([]AgentCandidate, 0, len(scored))
	for _, item := range scored {
		candidates = append(candidates, item.candidate)
	}
	return candidates
}

func (d *AutoDiscovery) newStaticCandidate(agent StaticAgent) (AgentCandidate, bool) {
	if strings.TrimSpace(agent.Namespace) == "" || strings.TrimSpace(agent.Service) == "" ||
		agent.Namespace != d.namespace || agent.Service == d.selfService ||
		!validCandidateName(agent.Service) {
		return AgentCandidate{}, false
	}
	return AgentCandidate{
		ID:        uuid.NewString(),
		Namespace: agent.Namespace,
		Service:   agent.Service,
		Skills:    []AgentSkillSummary{},
		Source:    "static",
	}, true
}

func validCandidateName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name ||
		utf8.RuneCountInString(name) > maxCandidateNameRunes {
		return false
	}
	for _, value := range name {
		if unicode.IsControl(value) {
			return false
		}
	}
	return true
}

func resolveTopK(topK *int, maxCandidates int) (int, error) {
	if topK == nil {
		topK = new(int)
		*topK = defaultDiscoverTopK
	}
	if *topK < 1 || *topK > maxDiscoverTopK {
		return 0, fmt.Errorf("top_k must be in 1..%d", maxDiscoverTopK)
	}
	if *topK > maxCandidates {
		return maxCandidates, nil
	}
	return *topK, nil
}

func newCandidateQuery(query string) candidateQuery {
	query = strings.ToLower(strings.TrimSpace(query))
	features := candidateQuery{normalized: query}
	if query == "" {
		return features
	}
	seenTokens := make(map[string]struct{})
	for _, token := range strings.FieldsFunc(query, func(value rune) bool {
		return unicode.IsSpace(value) || unicode.IsPunct(value) || unicode.IsSymbol(value)
	}) {
		if utf8.RuneCountInString(token) < 2 ||
			utf8.RuneCountInString(token) > maxCandidateNameRunes {
			continue
		}
		if _, exists := seenTokens[token]; exists {
			continue
		}
		seenTokens[token] = struct{}{}
		features.tokens = append(features.tokens, token)
		if len(features.tokens) == maxCandidateQueryTokens {
			break
		}
	}
	seenBigrams := make(map[string]struct{})
	runes := []rune(query)
	for index := 0; index+1 < len(runes); index++ {
		if !unicode.Is(unicode.Han, runes[index]) || !unicode.Is(unicode.Han, runes[index+1]) {
			continue
		}
		bigram := string(runes[index : index+2])
		if _, exists := seenBigrams[bigram]; exists {
			continue
		}
		seenBigrams[bigram] = struct{}{}
		features.bigrams = append(features.bigrams, bigram)
		if len(features.bigrams) == maxCandidateQueryBigrams {
			break
		}
	}
	return features
}

func (q candidateQuery) score(name string) int {
	query := q.normalized
	name = strings.ToLower(strings.TrimSpace(name))
	if query == "" || name == "" {
		return 0
	}
	if query == name {
		return 1000
	}
	if strings.Contains(query, name) || strings.Contains(name, query) {
		return 500
	}
	score := 0
	for _, token := range q.tokens {
		if strings.Contains(name, token) {
			score += 100
		}
	}
	for _, bigram := range q.bigrams {
		if strings.Contains(name, bigram) {
			score += 10
		}
	}
	return score
}

func catalogErrorReason(err error) string {
	var sdkError model.SDKError
	if !errors.As(err, &sdkError) {
		return DiscoveryReasonUnavailable
	}
	switch sdkError.ErrorCode() {
	case model.ErrCodeUnauthorized:
		return DiscoveryReasonPermissionDenied
	case model.ErrCodeInvalidResponse:
		return DiscoveryReasonInvalidCatalog
	case model.ErrCodeRequestLimit:
		return DiscoveryReasonRateLimited
	default:
		return DiscoveryReasonUnavailable
	}
}

func canFallbackCatalogError(err error) bool {
	if errors.Is(err, errAgentDiscoveryUnsupported) {
		return true
	}
	if isAgentDiscoveryUnsupportedSDKError(err) {
		return true
	}
	var sdkError model.SDKError
	if !errors.As(err, &sdkError) {
		return errors.Is(err, context.DeadlineExceeded)
	}
	switch sdkError.ErrorCode() {
	case model.ErrCodeAPITimeoutError,
		model.ErrCodeNetworkError,
		model.ErrCodeServerException,
		model.ErrCodeConnectError,
		model.ErrCodeServerError,
		model.ErrorCodeRpcTimeout:
		return true
	default:
		return false
	}
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}

func (p *candidatePool) begin() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation++
	p.candidates = make(map[string]AgentCandidate)
	return p.generation
}

func (p *candidatePool) commit(generation uint64, candidates []AgentCandidate) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if generation != p.generation {
		return false
	}
	p.candidates = make(map[string]AgentCandidate, len(candidates))
	for _, candidate := range candidates {
		p.candidates[candidate.ID] = candidate
	}
	return true
}

func (p *candidatePool) lookup(candidateID string) (AgentCandidate, uint64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	candidate, ok := p.candidates[candidateID]
	return candidate, p.generation, ok
}

func (p *candidatePool) current(generation uint64, candidateID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.generation != generation {
		return false
	}
	_, ok := p.candidates[candidateID]
	return ok
}
