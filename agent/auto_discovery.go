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

var errAutoDiscoveryDisabled = errors.New("dynamic Agent discovery is not enabled")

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
	// DiscoveryReasonInvalidRequest means the SDK rejected the discovery request or credentials.
	DiscoveryReasonInvalidRequest = "invalid_request"
	// DiscoveryReasonClosed means the SDK or runtime is closed.
	DiscoveryReasonClosed = "discovery_closed"
	// DiscoveryReasonUnsupported means the server or SDK lacks Agent discovery.
	DiscoveryReasonUnsupported = "discovery_unsupported"
	// DiscoveryReasonTimeout means the discovery budget or server deadline expired.
	DiscoveryReasonTimeout = "discovery_timeout"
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
	// InvocationStatusRequestRejected means the remote endpoint rejected the call or its credentials.
	InvocationStatusRequestRejected = "request_rejected"
	// InvocationStatusRevalidationFailed means the catalog returned an error while rechecking the candidate.
	InvocationStatusRevalidationFailed = "revalidation_failed"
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

// AgentInvoker invokes one selected candidate. Custom invokers are admitted
// when Invoke starts and must honor the supplied context and chain.
type AgentInvoker interface {
	Invoke(ctx context.Context, request AgentInvocationRequest) (*AgentInvocationResult, error)
}

// CatalogContextProvider attaches catalog metadata to ctx. Use WithCatalogToken
// for per-call credentials. If it returns a separate context, only metadata,
// the catalog token, and its deadline are carried into the original call.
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

// StaticFallback selects an authorized static Agent for the original root task.
type StaticFallback func(ctx context.Context, task string) (StaticAgent, bool)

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
	runtime        *Runtime
	config         adapterconfig.AutoDiscoveryConfig
	namespace      string
	selfService    string
	catalog        AgentCatalog
	invoker        AgentInvoker
	catalogContext CatalogContextProvider
	staticFallback StaticFallback
	staticMatcher  StaticTargetMatcher
	stateKey       string
	tools          []tool.Tool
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
	Fallback   *invokeAgentOutput    `json:"fallback,omitempty"`
}

type invokeAgentInput struct {
	CandidateID string `json:"candidate_id" description:"Opaque candidate ID returned by discover_agents"`
	Task        string `json:"task" description:"Task delegated to the selected Agent"`
}

type invokeAgentOutput struct {
	CandidateID string `json:"candidate_id,omitempty"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
	Text        string `json:"text,omitempty"`
	TaskID      string `json:"task_id,omitempty"`
	Message     string `json:"message,omitempty"`
}

// DiscoveredSubAgents contains lazy Agents for one request-scoped coordinator.
type DiscoveredSubAgents struct {
	Agents         []frameworkagent.Agent
	Reason         string
	Fallback       *AgentInvocationResult
	FallbackReason string
}

type discoveredAgent struct {
	discovery   *AutoDiscovery
	candidateID string
	info        frameworkagent.Info
}

type candidatePool struct {
	mu                sync.Mutex
	rootID            string
	rootTask          string
	search            *candidateSearch
	fallbackAttempted bool
	staticHit         sync.Once
}

type candidateSearch struct {
	candidates map[string]AgentCandidate
	credential catalogCredential
	hit        sync.Once
}

type candidateQuery struct {
	normalized string
	tokens     []string
	bigrams    []string
}

var (
	autoDiscoveryStateMu sync.Mutex
	errDiscoveryContext  = errors.New("agent discovery requires a context")
	errCandidateExpired  = errors.New("candidate is no longer current, run discover_agents again")
)

type discoveryTool struct {
	tool.CallableTool
}

func (t discoveryTool) Call(ctx context.Context, args []byte) (any, error) {
	if ctx == nil {
		return nil, errDiscoveryContext
	}
	return t.CallableTool.Call(ctx, args)
}

func (discoveryTool) IsConcurrencySafe() bool { return false }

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
		runtime:        r,
		config:         config.AutoDiscovery,
		namespace:      config.Namespace,
		selfService:    config.ServiceName,
		catalog:        resolved.catalog,
		catalogContext: resolved.catalogContext,
		staticFallback: resolved.staticFallback,
		staticMatcher:  resolved.staticMatcher,
		stateKey:       "polaris:auto-discovery:" + uuid.NewString(),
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
			runtime:         r,
			protocolBinding: resolved.protocolBinding,
			clientOptions:   resolved.clientOptions,
			requestOptions:  resolved.requestOptions,
		}
	}
	discovery.tools = []tool.Tool{
		discoveryTool{function.NewFunctionTool(
			discovery.discover,
			function.WithName(DiscoverAgentsToolName),
			function.WithDescription(
				"Find authorized A2A Agents that can help with a task. "+
					"Use a returned candidate_id with invoke_agent. If the result contains fallback, use its status and result."),
		)},
		discoveryTool{function.NewFunctionTool(
			discovery.invoke,
			function.WithName(InvokeAgentToolName),
			function.WithDescription(
				"Invoke one Agent selected from the latest discover_agents result."),
		)},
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

// BeforeAgent initializes discovery for the actual invocation before the agent
// starts its flow. Register it with the coordinator's agent callbacks when using
// the discovery tools. A handoff callback can call it before DiscoverSubAgents.
func (d *AutoDiscovery) BeforeAgent(
	ctx context.Context, args *frameworkagent.BeforeAgentArgs,
) (*frameworkagent.BeforeAgentResult, error) {
	if !d.Enabled() {
		return nil, nil
	}
	if ctx == nil || args == nil || args.Invocation == nil {
		return nil, errors.New("agent discovery requires a tRPC-Agent-Go invocation context")
	}
	ctx = frameworkagent.NewInvocationContext(ctx, args.Invocation)
	pool, err := d.poolForContext(ctx)
	if err != nil {
		return nil, err
	}
	if d.staticTargetMatched(ctx) {
		pool.staticHit.Do(func() { adaptermetrics.ReportAutoDiscoveryStaticMatch(d.namespace) })
	}
	return &frameworkagent.BeforeAgentResult{Context: ctx}, nil
}

// SubAgentCallback installs lazy candidates during a request-scoped
// coordinator's invocation. Use runner.NewRunnerWithAgentFactory to give each
// run its own coordinator. A static fallback returns its result directly to
// the caller.
func (d *AutoDiscovery) SubAgentCallback(query string, topK *int) frameworkagent.BeforeAgentCallbackStructured {
	if topK != nil {
		limit := *topK
		topK = &limit
	}
	return func(ctx context.Context, args *frameworkagent.BeforeAgentArgs) (*frameworkagent.BeforeAgentResult, error) {
		run, err := d.BeforeAgent(ctx, args)
		if err != nil || run == nil {
			return run, err
		}
		if d.staticTargetMatched(run.Context) {
			return run, nil
		}
		coordinator, ok := args.Invocation.Agent.(frameworkagent.SubAgentSetter)
		if !ok {
			return nil, errors.New("coordinator must implement SubAgentSetter")
		}
		discovered, err := d.DiscoverSubAgents(run.Context, query, topK)
		if err != nil {
			return nil, err
		}
		coordinator.SetSubAgents(mergeSubAgents(args.Invocation.Agent.SubAgents(), discovered.Agents))
		if fallback := discovered.Fallback; fallback != nil {
			text := fallback.Text
			if fallback.Status != InvocationStatusCompleted {
				text = fallback.Status + ": " + text
			}
			run.CustomResponse = &frameworkmodel.Response{
				Object:  frameworkmodel.ObjectTypeChatCompletion,
				Done:    true,
				Choices: []frameworkmodel.Choice{{Message: frameworkmodel.NewAssistantMessage(text)}},
			}
		}
		return run, nil
	}
}

// mergeSubAgents keeps the configured list first and appends only discovered
// Agents whose names are not already present. A configured static Agent
// therefore wins a name collision with a catalog result.
func mergeSubAgents(configured, discovered []frameworkagent.Agent) []frameworkagent.Agent {
	merged := make([]frameworkagent.Agent, 0, len(configured)+len(discovered))
	names := make(map[string]struct{}, len(configured)+len(discovered))
	for _, subAgent := range configured {
		merged = append(merged, subAgent)
		if subAgent != nil {
			names[subAgent.Info().Name] = struct{}{}
		}
	}
	for _, subAgent := range discovered {
		if subAgent == nil {
			continue
		}
		name := subAgent.Info().Name
		if _, exists := names[name]; exists {
			continue
		}
		merged = append(merged, subAgent)
		names[name] = struct{}{}
	}
	return merged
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
	return ctx != nil && d != nil && d.staticMatcher != nil && d.staticMatcher(ctx)
}

func (d *AutoDiscovery) discover(
	ctx context.Context, input discoverAgentsInput,
) (discoverAgentsOutput, error) {
	if !d.Enabled() {
		return discoverAgentsOutput{}, errAutoDiscoveryDisabled
	}
	if d.staticTargetMatched(ctx) {
		return discoverAgentsOutput{}, errors.New("dynamic Agent discovery is disabled for a statically matched run")
	}
	candidates, reason, fallback, err := d.search(ctx, input.Query, input.TopK)
	if err != nil {
		return discoverAgentsOutput{}, err
	}
	output := discoverAgentsOutput{
		Candidates: make([]discoveredCandidate, 0, len(candidates)),
		Reason:     reason,
		Fallback:   fallback,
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
	return output, nil
}

func (d *AutoDiscovery) search(
	ctx context.Context, query string, topK *int,
) ([]AgentCandidate, string, *invokeAgentOutput, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, "", nil, errors.New("query must not be empty")
	}
	if utf8.RuneCountInString(query) > maxDiscoverQueryRunes {
		return nil, "", nil, fmt.Errorf("query exceeds %d characters", maxDiscoverQueryRunes)
	}
	limit, err := resolveTopK(topK, d.config.MaxCandidates)
	if err != nil {
		return nil, "", nil, err
	}
	pool, err := d.poolForContext(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	chain, err := d.chainForContext(ctx, pool.rootID)
	if err != nil {
		return nil, "", nil, err
	}
	search := pool.begin()
	started := time.Now()
	candidates, credential, reason, catalogErr := d.searchCandidates(ctx, query, limit)
	elapsed := time.Since(started)
	adaptermetrics.ReportAutoDiscoveryDuration(d.namespace, "search", elapsed)
	if err := ctx.Err(); err != nil {
		adaptermetrics.ReportAutoDiscoverySearch(d.namespace, "canceled")
		return nil, "", nil, err
	}
	if catalogErr != nil {
		reason = catalogErrorReason(catalogErr)
		if reason == DiscoveryReasonUnsupported || reason == DiscoveryReasonTimeout {
			reason = DiscoveryReasonUnavailable
		}
	}
	if !pool.commit(search, candidates, credential) {
		candidates = nil
		reason = DiscoveryReasonSuperseded
	}
	outcome := reason
	if catalogErr != nil && reason != DiscoveryReasonSuperseded {
		outcome = catalogErrorReason(catalogErr)
	}
	if outcome == "" {
		outcome = "success"
	}
	adaptermetrics.ReportAutoDiscoverySearch(d.namespace, outcome)
	log.Infof(
		"Polaris Agent auto discovery search: chain_id=%s namespace=%s outcome=%s matches=%d elapsed=%s",
		chain.ID, d.namespace, outcome, len(candidates), elapsed)
	if reason == DiscoveryReasonUnavailable && canFallbackCatalogError(catalogErr) {
		fallback, err := d.tryStaticFallback(ctx, pool, search, catalogErr)
		if fallback != nil {
			return nil, DiscoveryReasonStaticFallback, fallback, err
		}
		return nil, reason, nil, err
	}
	return candidates, reason, nil, nil
}

func (d *AutoDiscovery) searchCandidates(
	ctx context.Context, query string, topK int,
) ([]AgentCandidate, catalogCredential, string, error) {
	catalogContext, cancel, err := d.boundedCatalogContext(ctx)
	if err != nil {
		return nil, catalogCredential{}, "", err
	}
	defer cancel()
	credential := credentialForCatalog(catalogContext)
	catalog, err := d.agentCatalog()
	if err != nil {
		return nil, credential, "", err
	}
	response, err := catalog.DiscoverAgentServices(catalogContext, d.namespace)
	if ctxErr := catalogContext.Err(); ctxErr != nil {
		return nil, credential, "", ctxErr
	}
	if err != nil {
		return nil, credential, "", err
	}
	if response == nil {
		return nil, credential, DiscoveryReasonInvalidCatalog, nil
	}
	if len(response.Services) > maxCatalogServices {
		return nil, credential, DiscoveryReasonCatalogTooLarge, nil
	}
	candidates := d.rankCandidates(response.Services, query, topK)
	if err := catalogContext.Err(); err != nil {
		return nil, credential, "", err
	}
	if len(candidates) == 0 {
		return nil, credential, DiscoveryReasonNoEligibleMatch, nil
	}
	return candidates, credential, "", nil
}

func (d *AutoDiscovery) tryStaticFallback(
	ctx context.Context, pool *candidatePool, search *candidateSearch, catalogErr error,
) (*invokeAgentOutput, error) {
	if d.staticFallback == nil || validateInvocationTask(pool.rootTask) != nil || !pool.canFallback(search) {
		return nil, nil
	}
	fallbackCtx, cancel := d.withRequestTimeout(ctx)
	defer cancel()
	target, ok := d.staticFallback(fallbackCtx, pool.rootTask)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ok || fallbackCtx.Err() != nil {
		return nil, nil
	}
	candidate, valid := d.newStaticCandidate(target)
	if !valid {
		log.Warnf("Polaris Agent auto discovery ignored an invalid static fallback for namespace %s", d.namespace)
		return nil, nil
	}
	reason := catalogErrorReason(catalogErr)
	admit := func() error {
		if !pool.admitFallback(search) {
			return errCandidateExpired
		}
		adaptermetrics.ReportAutoDiscoveryFallback(d.namespace, reason)
		return nil
	}
	result, err := d.invokeCandidate(ctx, fallbackCtx, pool, nil, candidate, pool.rootTask, admit)
	if err != nil {
		return nil, err
	}
	if result.Status == InvocationStatusCandidateExpired {
		return nil, nil
	}
	result.Reason = reason
	return &result, nil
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
		return InvocationStatusRevalidationFailed, err
	}
	response, err := catalog.DiscoverAgentServices(catalogCtx, d.namespace)
	if ctxErr := callerCtx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	if ctxErr := catalogCtx.Err(); ctxErr != nil {
		err = ctxErr
	}
	if err != nil {
		if catalogErrorReason(err) == DiscoveryReasonPermissionDenied {
			return InvocationStatusCandidateUnauthorized, nil
		}
		return InvocationStatusRevalidationFailed, err
	}
	if response == nil {
		return InvocationStatusRevalidationFailed, model.NewSDKError(
			model.ErrCodeInvalidResponse, nil, "Polaris returned an empty Agent catalog")
	}
	if len(response.Services) > maxCatalogServices {
		return InvocationStatusRevalidationFailed, model.NewSDKError(
			model.ErrCodeRequestLimit, nil, "Polaris Agent catalog exceeds the adapter limit")
	}
	for _, service := range response.Services {
		if service.Namespace == candidate.Namespace && service.Name == candidate.Service {
			return "", nil
		}
	}
	return InvocationStatusCandidateExpired, nil
}

func (d *AutoDiscovery) invoke(
	ctx context.Context, input invokeAgentInput,
) (invokeAgentOutput, error) {
	if !d.Enabled() {
		return invokeAgentOutput{}, errAutoDiscoveryDisabled
	}
	if d.staticTargetMatched(ctx) {
		return invokeAgentOutput{}, errors.New("dynamic Agent discovery is disabled for a statically matched run")
	}
	candidateID := strings.TrimSpace(input.CandidateID)
	task := strings.TrimSpace(input.Task)
	if candidateID == "" {
		return invokeAgentOutput{}, errors.New("candidate_id must not be empty")
	}
	if err := validateInvocationTask(task); err != nil {
		return invokeAgentOutput{}, err
	}
	pool, err := d.poolForContext(ctx)
	if err != nil {
		return invokeAgentOutput{}, err
	}
	candidate, search, ok := pool.lookup(candidateID)
	if !ok {
		return d.candidateExpired(candidateID), nil
	}
	return d.invokeCandidate(ctx, ctx, pool, search, candidate, task, nil)
}

func validateInvocationTask(task string) error {
	if strings.TrimSpace(task) == "" {
		return errors.New("task must not be empty")
	}
	if utf8.RuneCountInString(task) > maxInvokeTaskRunes {
		return fmt.Errorf("task exceeds %d characters", maxInvokeTaskRunes)
	}
	return nil
}

func (d *AutoDiscovery) candidateExpired(candidateID string) invokeAgentOutput {
	adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, InvocationStatusCandidateExpired)
	return invokeAgentOutput{
		CandidateID: candidateID,
		Status:      InvocationStatusCandidateExpired,
		Message:     errCandidateExpired.Error(),
	}
}

func (d *AutoDiscovery) invokeCandidate(
	ctx context.Context,
	budgetCtx context.Context,
	pool *candidatePool,
	search *candidateSearch,
	candidate AgentCandidate,
	task string,
	admit func() error,
) (invokeAgentOutput, error) {
	chain, err := d.chainForContext(ctx, pool.rootID)
	if err != nil {
		return invokeAgentOutput{}, err
	}
	if chain.HopCount >= chain.MaxHops {
		adaptermetrics.ReportAutoDiscoveryHopLimit(d.namespace)
		adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, InvocationStatusHopLimitExceeded)
		log.Warnf("Polaris Agent auto discovery rejected a call at the hop limit: chain_id=%s hop=%d max=%d",
			chain.ID, chain.HopCount, chain.MaxHops)
		return invokeAgentOutput{
			CandidateID: candidate.ID,
			Status:      InvocationStatusHopLimitExceeded,
			Message:     "remote Agent hop limit reached",
		}, nil
	}
	callCtx, cancel, err := d.boundedCatalogContext(budgetCtx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return invokeAgentOutput{}, ctxErr
		}
		status := InvocationStatusRevalidationFailed
		if search == nil {
			status = InvocationStatusInvocationFailed
		}
		return invokeAgentOutput{
			CandidateID: candidate.ID,
			Status:      status,
			Reason:      catalogErrorReason(err),
			Message:     "Agent invocation context could not be prepared",
		}, nil
	}
	defer cancel()
	if admit == nil && search == nil {
		return invokeAgentOutput{}, errors.New("agent invocation requires a candidate or fallback admission")
	}
	if search != nil {
		if search.credential != credentialForCatalog(callCtx) {
			adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, InvocationStatusCandidateUnauthorized)
			return invokeAgentOutput{
				CandidateID: candidate.ID,
				Status:      InvocationStatusCandidateUnauthorized,
				Message:     "catalog credentials changed, run discover_agents again",
			}, nil
		}
		revalidationStarted := time.Now()
		status, revalidationErr := d.revalidateCandidate(ctx, callCtx, candidate)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return invokeAgentOutput{}, ctxErr
		}
		if status != "" {
			if status == InvocationStatusCandidateExpired {
				return d.candidateExpired(candidate.ID), nil
			}
			adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, status)
			message := "candidate is no longer visible, run discover_agents again"
			reason := DiscoveryReasonPermissionDenied
			if revalidationErr != nil {
				message = "candidate could not be revalidated"
				reason = catalogErrorReason(revalidationErr)
			}
			log.Infof("Polaris Agent candidate revalidation: chain_id=%s namespace=%s status=%s reason=%s elapsed=%s",
				chain.ID, d.namespace, status, reason, time.Since(revalidationStarted))
			return invokeAgentOutput{
				CandidateID: candidate.ID,
				Status:      status,
				Reason:      reason,
				Message:     message,
			}, nil
		}
		if !pool.current(search) {
			return d.candidateExpired(candidate.ID), nil
		}
		admit = func() error {
			if !pool.current(search) {
				return errCandidateExpired
			}
			return nil
		}
	}
	chain.HopCount++
	started := time.Now()
	request := AgentInvocationRequest{
		Candidate: candidate,
		Task:      task,
		CallerKey: pool.rootID,
		Chain:     chain,
	}
	var result *AgentInvocationResult
	if invoker, ok := d.invoker.(*polarisAgentInvoker); ok {
		result, err = invoker.invoke(callCtx, request, admit)
	} else if err = callCtx.Err(); err == nil {
		if err = admit(); err == nil {
			result, err = d.invoker.Invoke(callCtx, request)
		}
	}
	stage := "invocation"
	if search == nil {
		stage = "fallback"
	}
	elapsed := time.Since(started)
	adaptermetrics.ReportAutoDiscoveryDuration(d.namespace, stage, elapsed)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return invokeAgentOutput{}, ctxErr
	}
	if ctxErr := callCtx.Err(); ctxErr != nil {
		err = ctxErr
	}
	if err != nil {
		if errors.Is(err, errCandidateExpired) {
			return d.candidateExpired(candidate.ID), nil
		}
		status := InvocationStatusInvocationFailed
		message := "remote Agent invocation failed"
		httpCode := 0
		var httpErr a2aHTTPStatusError
		if errors.As(err, &httpErr) {
			httpCode = int(httpErr)
			if httpCode == 401 || httpCode == 403 {
				status = InvocationStatusRequestRejected
				message = "remote Agent endpoint rejected the request credentials"
			}
		}
		adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, status)
		log.Warnf("Polaris Agent auto discovery invocation failed: chain_id=%s namespace=%s service=%s status=%s http_code=%d elapsed=%s",
			chain.ID, candidate.Namespace, candidate.Service, status, httpCode, elapsed)
		return invokeAgentOutput{
			CandidateID: candidate.ID,
			Status:      status,
			Message:     message,
		}, nil
	}
	if result == nil {
		return invokeAgentOutput{}, errors.New("agent invoker returned an empty result")
	}
	if result.Status == InvocationStatusCompleted && search != nil {
		search.hit.Do(func() { adaptermetrics.ReportAutoDiscoveryHit(d.namespace) })
	}
	adaptermetrics.ReportAutoDiscoveryInvocation(d.namespace, result.Status)
	log.Infof("Polaris Agent auto discovery invocation: chain_id=%s namespace=%s service=%s status=%s elapsed=%s",
		chain.ID, candidate.Namespace, candidate.Service, result.Status, elapsed)
	return invokeAgentOutput{
		CandidateID: candidate.ID,
		Status:      result.Status,
		Text:        truncateRunes(result.Text, maxInvocationResultRunes),
		TaskID:      truncateRunes(result.TaskID, maxCandidateNameRunes),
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
	candidates, reason, fallback, err := d.search(ctx, query, topK)
	if err != nil {
		return nil, err
	}
	result := &DiscoveredSubAgents{
		Agents: make([]frameworkagent.Agent, 0, len(candidates)),
		Reason: reason,
	}
	if fallback != nil {
		result.FallbackReason = fallback.Reason
		result.Fallback = &AgentInvocationResult{Status: fallback.Status, Text: fallback.Text, TaskID: fallback.TaskID}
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
	return result, nil
}

func (a *discoveredAgent) Run(
	ctx context.Context, invocation *frameworkagent.Invocation,
) (<-chan *frameworkevent.Event, error) {
	if a == nil || a.discovery == nil || invocation == nil {
		return nil, errors.New("discovered Agent is not configured")
	}
	if ctx == nil {
		return nil, errors.New("discovered Agent requires a context")
	}
	runCtx := frameworkagent.NewInvocationContext(ctx, invocation)
	if a.discovery.staticTargetMatched(runCtx) {
		return nil, errors.New("dynamic Agent discovery is disabled for a statically matched run")
	}
	task := strings.TrimSpace(invocation.Message.Content)
	if err := validateInvocationTask(task); err != nil {
		return nil, err
	}
	pool, err := a.discovery.poolForContext(runCtx)
	if err != nil {
		return nil, err
	}
	candidate, search, ok := pool.lookup(a.candidateID)
	if !ok {
		return nil, errors.New("discovered Agent candidate is no longer current")
	}
	output, err := a.discovery.invokeCandidate(
		runCtx, runCtx, pool, search, candidate, task, nil)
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

func (d *AutoDiscovery) poolForContext(ctx context.Context) (*candidatePool, error) {
	if ctx == nil {
		return nil, errDiscoveryContext
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	invocation, ok := frameworkagent.InvocationFromContext(ctx)
	if !ok || invocation == nil {
		return nil, errors.New("agent discovery requires a tRPC-Agent-Go invocation context")
	}
	root := invocation
	for parent := root.GetParentInvocation(); parent != nil; parent = root.GetParentInvocation() {
		root = parent
	}
	if root.InvocationID == "" {
		return nil, errors.New("agent discovery invocation has no ID")
	}
	// The coordinator initializes the opaque pool before the framework makes
	// parallel views. Views preserve its pointer and transfers can read it
	// from their parent. The caller's RuntimeState map is never modified.
	if pool, ok := frameworkagent.GetStateValue[*candidatePool](root, d.stateKey); ok {
		return pool, nil
	}
	autoDiscoveryStateMu.Lock()
	defer autoDiscoveryStateMu.Unlock()
	if pool, ok := frameworkagent.GetStateValue[*candidatePool](root, d.stateKey); ok {
		return pool, nil
	}
	pool := &candidatePool{rootID: root.InvocationID}
	if root.Message.Role == frameworkmodel.RoleUser {
		pool.rootTask = root.Message.Content
	}
	root.SetState(d.stateKey, pool)
	return pool, nil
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
		name  string
		score int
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
		if _, exists := seen[service.Name]; exists {
			continue
		}
		seen[service.Name] = struct{}{}
		score := features.score(service.Name)
		if score == 0 {
			continue
		}
		scored = append(scored, scoredCandidate{name: service.Name, score: score})
	}
	sort.SliceStable(scored, func(left, right int) bool {
		if scored[left].score != scored[right].score {
			return scored[left].score > scored[right].score
		}
		return scored[left].name < scored[right].name
	})
	if len(scored) > topK {
		scored = scored[:topK]
	}
	candidates := make([]AgentCandidate, 0, len(scored))
	for _, item := range scored {
		candidates = append(candidates, AgentCandidate{
			ID:        uuid.NewString(),
			Namespace: d.namespace,
			Service:   item.name,
			Skills:    []AgentSkillSummary{},
			Source:    "catalog",
		})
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
	if errors.Is(err, errAgentDiscoveryUnsupported) || isAgentDiscoveryUnsupportedSDKError(err) {
		return DiscoveryReasonUnsupported
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return DiscoveryReasonTimeout
	}
	if errors.Is(err, ErrClosed) || errors.Is(err, ErrNotPrepared) {
		return DiscoveryReasonClosed
	}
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
	case model.ErrCodeAPIInvalidArgument, model.ErrCodeInvalidRequest,
		model.ErrCodeAPIInvalidConfig:
		return DiscoveryReasonInvalidRequest
	case model.ErrCodeInvalidStateError:
		return DiscoveryReasonClosed
	case model.ErrCodeAPITimeoutError, model.ErrorCodeRpcTimeout:
		return DiscoveryReasonTimeout
	default:
		return DiscoveryReasonUnavailable
	}
}

func canFallbackCatalogError(err error) bool {
	if errors.Is(err, errAgentDiscoveryUnsupported) || isAgentDiscoveryUnsupportedSDKError(err) {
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

func (p *candidatePool) begin() *candidateSearch {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.search = &candidateSearch{}
	return p.search
}

func (p *candidatePool) commit(search *candidateSearch, candidates []AgentCandidate, credential catalogCredential) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.search != search {
		return false
	}
	search.candidates = make(map[string]AgentCandidate, len(candidates))
	search.credential = credential
	for _, candidate := range candidates {
		search.candidates[candidate.ID] = candidate
	}
	return true
}

func (p *candidatePool) lookup(candidateID string) (AgentCandidate, *candidateSearch, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.search == nil {
		return AgentCandidate{}, nil, false
	}
	candidate, ok := p.search.candidates[candidateID]
	return candidate, p.search, ok
}

func (p *candidatePool) current(search *candidateSearch) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return search == p.search
}

func (p *candidatePool) admitFallback(search *candidateSearch) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.search != search || p.fallbackAttempted {
		return false
	}
	p.fallbackAttempted = true
	return true
}

func (p *candidatePool) canFallback(search *candidateSearch) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.search == search && !p.fallbackAttempted
}
