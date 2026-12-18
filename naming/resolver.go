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
	"hash/fnv"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	modelpb "github.com/polarismesh/polaris-go/pkg/model/pb"
	a2aclientv0 "trpc.group/trpc-go/trpc-a2a-go/client"
	a2aserverv0 "trpc.group/trpc-go/trpc-a2a-go/server"
	a2aclient "trpc.group/trpc-go/trpc-a2a-go/v2/client"
	a2aprotocolserver "trpc.group/trpc-go/trpc-a2a-go/v2/server"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	a2aagentv0 "trpc.group/trpc-go/trpc-agent-go/agent/a2aagent"
	a2aagent "trpc.group/trpc-go/trpc-agent-go/agent/a2aagent/v1"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
	adaptererrors "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/errors"
	adaptermetrics "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/metrics"
	"trpc.group/trpc-go/trpc-go/log"
)

const (
	maxResolverCallerEntries = 1024
	resolverFallbackTTL      = 30 * time.Second
	metadataPushEmptyProtect = "internal-empty-protection"
)

var (
	// ErrClosed indicates that the resolver has been closed.
	ErrClosed = adaptererrors.ErrClosed
	// ErrNotPrepared indicates that provider resources are not ready.
	ErrNotPrepared = adaptererrors.ErrNotPrepared
	// ErrNoAvailableInstance indicates that no usable instance is available.
	ErrNoAvailableInstance = adaptererrors.ErrNoAvailableInstance
	// ErrUnsupportedProtocolBinding indicates that the fixed A2A client cannot use a binding.
	ErrUnsupportedProtocolBinding = adaptererrors.ErrUnsupportedProtocolBinding
	// ErrProtocolOptionsMismatch indicates option factories do not match the selected protocol version.
	ErrProtocolOptionsMismatch = adaptererrors.ErrProtocolOptionsMismatch
)

// ResolvedAgent is one healthy, validated remote A2A instance.
type ResolvedAgent struct {
	InstanceID      string
	Endpoint        string
	Card            a2aprotocolserver.AgentCard
	CardJSON        string
	A2AVersion      agentcard.SchemaVersion
	Metadata        map[string]string
	ProtocolBinding string
	ProtocolVersion string
	Tenant          string
	instance        model.Instance
}

// Resolver discovers healthy A2A instances from Polaris.
type Resolver struct {
	namespace       string
	service         string
	timeout         time.Duration
	lister          InstanceLister
	reporter        *adaptermetrics.CallReporter
	protocolBinding string
	protocolVersion string
	expectedName    string
	rejectProtected bool
	requireOrigin   bool
	maxHops         int

	mu       sync.RWMutex
	closed   bool
	closedCh chan struct{}
	now      func() time.Time

	resolveSequence uint64
	bindingStates   map[string]*resolverBindingState
}

// ResolverOptions configures a Resolver.
type ResolverOptions struct {
	Namespace       string
	Service         string
	Timeout         time.Duration
	Lister          InstanceLister
	ProtocolBinding string
	// ProtocolVersion restricts interface selection to one wire protocol
	// version family, such as "1.0" or "0.2". Empty accepts every consumable
	// version.
	ProtocolVersion string
	// ExpectedAgentName rejects instances whose AgentCard belongs to another Agent.
	ExpectedAgentName string
	// RejectPushEmptyProtection rejects instances retained only by server-side push-empty protection.
	RejectPushEmptyProtection bool
	// RequireInstanceOrigin requires each instance to belong to the requested service.
	RequireInstanceOrigin bool
	// MaxHops tightens the inbound budget for known-service delegation.
	MaxHops int
	// Reporter defaults to Lister if it also implements CallResultReporter.
	// If set, the resolver owns the A2A client completion callback.
	Reporter CallResultReporter
}

type resolverCaller struct {
	instanceID string
	lastSeen   time.Time
	lastUsed   time.Time
}

type resolverBindingState struct {
	callers                map[string]resolverCaller
	agents                 map[string]ResolvedAgent
	lastCommittedIteration uint64
	lastCommittedError     error
	latestCandidates       []*ResolvedAgent
	latestSeen             time.Time
}

// NewResolver creates a Polaris A2A instance resolver.
func NewResolver(options ResolverOptions) *Resolver {
	if options.Timeout <= 0 {
		options.Timeout = 5 * time.Second
	}
	reporter := options.Reporter
	if reporter == nil {
		reporter, _ = options.Lister.(CallResultReporter)
	}
	resolver := &Resolver{
		namespace:       options.Namespace,
		service:         options.Service,
		timeout:         options.Timeout,
		lister:          options.Lister,
		protocolBinding: options.ProtocolBinding,
		protocolVersion: strings.TrimSpace(options.ProtocolVersion),
		expectedName:    options.ExpectedAgentName,
		rejectProtected: options.RejectPushEmptyProtection,
		requireOrigin:   options.RequireInstanceOrigin,
		maxHops:         options.MaxHops,
		bindingStates:   make(map[string]*resolverBindingState),
		now:             time.Now,
		closedCh:        make(chan struct{}),
	}
	if reporter != nil {
		resolver.reporter = adaptermetrics.NewCallReporter(reporter.UpdateServiceCallResult, model.InstanceTypeA2A)
	}
	return resolver
}

func (r *Resolver) bindingStateReadOnlyLocked(protocolBinding string) *resolverBindingState {
	return r.bindingStates[resolverBindingKey(protocolBinding)]
}

func (r *Resolver) bindingStateLocked(protocolBinding string) *resolverBindingState {
	key := resolverBindingKey(protocolBinding)
	state := r.bindingStates[key]
	if state == nil {
		state = &resolverBindingState{
			callers: make(map[string]resolverCaller),
			agents:  make(map[string]ResolvedAgent),
		}
		r.bindingStates[key] = state
	}
	return state
}

func resolverBindingKey(protocolBinding string) string {
	return strings.ToLower(strings.TrimSpace(protocolBinding))
}

// Resolve returns the sticky healthy instance for callerKey.
func (r *Resolver) Resolve(ctx context.Context, callerKey string) (*ResolvedAgent, error) {
	return r.ResolveWithBinding(ctx, callerKey, r.protocolBinding)
}

// ResolveWithBinding returns the sticky healthy instance and selects an
// interface matching protocolBinding.
func (r *Resolver) ResolveWithBinding(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
) (*ResolvedAgent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if callerKey == "" {
		callerKey = "default"
	}
	if err := agentcard.ValidateConsumerBinding(protocolBinding); err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		resolved, retry, err := r.resolveOnce(ctx, callerKey, protocolBinding)
		if !retry {
			return resolved, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%w: discovery result was superseded", ErrNoAvailableInstance)
}

func (r *Resolver) resolveOnce(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
) (*ResolvedAgent, bool, error) {
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return nil, false, ErrClosed
	}
	if r.lister == nil {
		r.mu.RUnlock()
		return nil, false, errors.New("polaris instance lister is required")
	}
	var stickyID string
	if state := r.bindingStateReadOnlyLocked(protocolBinding); state != nil {
		if caller, ok := state.callers[callerKey]; ok {
			stickyID = caller.instanceID
		}
	}
	r.mu.RUnlock()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, false, ErrClosed
	}
	r.resolveSequence++
	sequence := r.resolveSequence
	bindingState := r.bindingStateLocked(protocolBinding)
	r.mu.Unlock()

	timeout := r.timeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}
	if timeout <= 0 {
		return nil, false, context.DeadlineExceeded
	}
	request := &api.GetInstancesRequest{
		GetInstancesRequest: model.GetInstancesRequest{
			Namespace:       r.namespace,
			Service:         r.service,
			SkipRouteFilter: true,
			Timeout:         &timeout,
		},
	}
	request.SetRetryCount(0)
	var response *model.InstancesResponse
	var err error
	if contextual, ok := r.lister.(ContextInstanceLister); ok {
		response, err = contextual.GetInstancesWithContext(ctx, request)
	} else {
		response, err = r.lister.GetInstances(request)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, false, ctxErr
	}
	if err != nil {
		resolved, fallbackErr := r.resolveFallback(sequence, callerKey, protocolBinding, err)
		return resolved, false, fallbackErr
	}
	if response == nil {
		return r.commitInvalidResolve(sequence, callerKey, protocolBinding,
			fmt.Errorf("%w: polaris returned an empty instance response", ErrNoAvailableInstance))
	}

	candidates := make([]*ResolvedAgent, 0, len(response.GetInstances()))
	var rejected []error
	for _, instance := range response.GetInstances() {
		if instance == nil || !instance.IsHealthy() || instance.IsIsolated() {
			continue
		}
		if r.requireOrigin && !r.matchesInstanceOrigin(instance) {
			rejected = append(rejected, fmt.Errorf("instance %s: service origin does not match", instance.GetId()))
			adaptermetrics.ReportInvalidAgentInstance(r.namespace, r.service, instance.GetId())
			continue
		}
		if r.rejectProtected {
			if _, protected := instance.GetMetadata()[metadataPushEmptyProtect]; protected {
				rejected = append(rejected, fmt.Errorf(
					"instance %s: retained by push-empty protection", instance.GetId()))
				adaptermetrics.ReportInvalidAgentInstance(r.namespace, r.service, instance.GetId())
				log.Warnf("skip push-empty protected A2A Agent instance %s", instance.GetId())
				continue
			}
		}
		resolved, err := resolveInstanceWithProtocolVersion(instance, protocolBinding, r.protocolVersion)
		if err != nil {
			rejected = append(rejected, fmt.Errorf("instance %s: %w", instance.GetId(), err))
			adaptermetrics.ReportInvalidAgentInstance(r.namespace, r.service, instance.GetId())
			log.Warnf("skip invalid A2A Agent instance %s: %v", instance.GetId(), err)
			continue
		}
		if r.expectedName != "" && resolved.Card.Name != r.expectedName {
			rejected = append(rejected, fmt.Errorf(
				"instance %s: AgentCard name %q does not match %q",
				instance.GetId(), resolved.Card.Name, r.expectedName))
			adaptermetrics.ReportInvalidAgentInstance(r.namespace, r.service, instance.GetId())
			log.Warnf("skip A2A Agent instance %s with unexpected AgentCard name %q",
				instance.GetId(), resolved.Card.Name)
			continue
		}
		candidates = append(candidates, resolved)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].InstanceID < candidates[j].InstanceID
	})
	if len(candidates) == 0 {
		if len(rejected) > 0 {
			return r.commitInvalidResolve(sequence, callerKey, protocolBinding,
				fmt.Errorf("%w: %w", ErrNoAvailableInstance, errors.Join(rejected...)))
		}
		return r.commitInvalidResolve(sequence, callerKey, protocolBinding, ErrNoAvailableInstance)
	}

	selected := candidates[stableIndex(callerKey, len(candidates))]
	for _, candidate := range candidates {
		if candidate.InstanceID == stickyID {
			selected = candidate
			break
		}
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, false, ErrClosed
	}
	if r.isStaleResolveLocked(sequence, bindingState) {
		resolved, retry, err := r.recoverCurrentResolveLocked(bindingState, callerKey, protocolBinding)
		r.mu.Unlock()
		return resolved, retry, err
	}
	if err := r.commitSuccessfulResolveLocked(sequence, bindingState, callerKey, selected); err != nil {
		r.mu.Unlock()
		return nil, false, err
	}
	bindingState.latestCandidates = candidates
	bindingState.latestSeen = r.now()
	r.pruneUnavailableAgentsLocked(bindingState, candidates)
	result, err := cloneResolvedAgent(*selected)
	r.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	return &result, false, nil
}

func (r *Resolver) matchesInstanceOrigin(instance model.Instance) bool {
	if instance, ok := instance.(*modelpb.InstanceInProto); ok {
		// GetNamespace and GetService are derived from the response service
		// header. The original instance can belong to an alias or export target.
		return instance.Instance.GetNamespace().GetValue() == r.namespace &&
			instance.Instance.GetService().GetValue() == r.service
	}
	return instance.GetNamespace() == r.namespace && instance.GetService() == r.service
}

// NewRemoteAgent returns an agent.Agent that rediscovers the target instance
// before each new invocation. One Run call keeps one instance for its whole
// event stream; partial-output retries remain the caller's responsibility.
// Factories run when a client is built, and must return options whose mutable
// client configuration is owned by that build. Transports may be shared.
func (r *Resolver) NewRemoteAgent(
	ctx context.Context,
	callerKey string,
	factories ...RemoteAgentOptionsFactory,
) (agent.Agent, error) {
	return r.NewRemoteAgentWithBinding(ctx, callerKey, r.protocolBinding, factories...)
}

// NewRemoteAgentWithBinding returns a dynamic Agent restricted to one
// AgentCard protocol binding. The supplied factories are v1.0-only; if a
// v0.2.x interface is selected while non-nil v1 factories are provided, the
// call fails with ErrProtocolOptionsMismatch. Use
// NewRemoteAgentWithBindingAndProtocolOptions with RemoteAgentProtocolOptions
// to opt in to v0.2.x client options.
func (r *Resolver) NewRemoteAgentWithBinding(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
	factories ...RemoteAgentOptionsFactory,
) (agent.Agent, error) {
	return r.newRemoteAgent(
		ctx,
		callerKey,
		protocolBinding,
		RemoteAgentProtocolOptions{V2: factories},
		true,
	)
}

// RemoteAgentProtocolOptions groups protocol-specific client option factories.
// Only the list matching the resolved interface protocol version is invoked.
type RemoteAgentProtocolOptions struct {
	V2 []RemoteAgentOptionsFactory
	V0 []RemoteAgentV0OptionsFactory
}

// NewRemoteAgentWithBindingAndProtocolOptions returns a dynamic Agent restricted
// to one AgentCard protocol binding. V2 factories are used when the selected
// interface is A2A 1.0.x and V0 factories when it is A2A 0.2.x; factories for
// the other protocol are never invoked.
func (r *Resolver) NewRemoteAgentWithBindingAndProtocolOptions(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
	options RemoteAgentProtocolOptions,
) (agent.Agent, error) {
	return r.newRemoteAgent(ctx, callerKey, protocolBinding, options, false)
}

func (r *Resolver) newRemoteAgent(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
	options RemoteAgentProtocolOptions,
	legacyV1Factories bool,
) (agent.Agent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	remote := &dynamicRemoteAgent{
		resolver:          r,
		callerKey:         callerKey,
		protocolBinding:   protocolBinding,
		factories:         append([]RemoteAgentOptionsFactory(nil), options.V2...),
		factoriesV0:       append([]RemoteAgentV0OptionsFactory(nil), options.V0...),
		legacyV1Factories: legacyV1Factories,
		build:             make(chan struct{}, 1),
	}
	if _, err := remote.remoteForRun(ctx); err != nil {
		return nil, err
	}
	return remote, nil
}

// RemoteAgentOptionsFactory supplies options for one newly constructed A2A
// v1.0 client. Return a new http.Client if options change its timeout or
// transport; sharing an immutable Transport or authentication provider is
// supported. For trusted delegation chains the resolver installs its HTTP
// request handler. A superseded build can invoke the factory again, so it must
// be replay-safe.
type RemoteAgentOptionsFactory func(context.Context) ([]a2aagent.Option, error)

// RemoteAgentV0OptionsFactory supplies options for one newly constructed A2A
// v0.2.x client. The ownership and replay requirements match
// RemoteAgentOptionsFactory.
type RemoteAgentV0OptionsFactory func(context.Context) ([]a2aagentv0.Option, error)

// RegistrationSnapshot is the optional atomic registration contract exposed
// by metadata providers. The naming layer must evaluate it once per
// registration so metadata, host, version, port, and protocol cannot diverge.
type RegistrationSnapshot struct {
	Metadata         map[string]string
	Host             string
	Version          string
	RegistrationPort int
	Protocol         string
	SetProtocol      bool
	TTL              time.Duration
}

// Close releases resolver state and gives queued call reports up to one second
// to drain. SDK contexts and clients remain owned by callers.
func (r *Resolver) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	close(r.closedCh)
	for _, state := range r.bindingStates {
		state.callers = nil
		state.agents = nil
		state.latestCandidates = nil
	}
	r.bindingStates = nil
	r.mu.Unlock()
	if r.reporter != nil {
		r.reporter.Close()
	}
	return nil
}

// Forget removes caller-scoped resolver state when a caller session ends.
func (r *Resolver) Forget(callerKey string) {
	if callerKey == "" {
		callerKey = "default"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	for _, state := range r.bindingStates {
		caller, ok := state.callers[callerKey]
		delete(state.callers, callerKey)
		if ok && !state.agentHasOtherCallerLocked(caller.instanceID) {
			delete(state.agents, caller.instanceID)
		}
	}
}

type dynamicRemoteAgent struct {
	resolver          *Resolver
	callerKey         string
	protocolBinding   string
	factories         []RemoteAgentOptionsFactory
	factoriesV0       []RemoteAgentV0OptionsFactory
	legacyV1Factories bool

	build          chan struct{}
	mu             sync.RWMutex
	current        agent.Agent
	currentKey     string
	currentChained bool
}

func (a *dynamicRemoteAgent) Run(
	ctx context.Context,
	invocation *agent.Invocation,
) (<-chan *event.Event, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if chain, ok := agentchain.FromContext(ctx); ok {
		if err := chain.Validate(); err != nil {
			return nil, err
		}
		if a.resolver.maxHops > 0 && chain.MaxHops > a.resolver.maxHops {
			chain.MaxHops = a.resolver.maxHops
		}
		if chain.HopCount >= chain.MaxHops {
			adaptermetrics.ReportAutoDiscoveryHopLimit(a.resolver.namespace)
			return nil, errors.New("remote Agent hop limit reached")
		}
		chain.HopCount++
		ctx = agentchain.WithContext(ctx, chain)
	}
	remote, err := a.remoteForRun(ctx)
	if err != nil {
		return nil, err
	}
	return remote.Run(ctx, invocation)
}

func (a *dynamicRemoteAgent) remoteForRun(ctx context.Context) (agent.Agent, error) {
	_, chained := agentchain.FromContext(ctx)
	resolved, err := a.resolver.ResolveWithBinding(ctx, a.callerKey, a.protocolBinding)
	if err != nil {
		return nil, err
	}
	key, err := resolvedAgentKey(*resolved)
	if err != nil {
		return nil, adaptererrors.WrapError("serialize resolved AgentCard", err)
	}
	a.resolver.mu.RLock()
	current, err := a.resolver.resolvedKeyIsCurrentLocked(ctx, a.callerKey, a.protocolBinding, key)
	if err != nil {
		a.resolver.mu.RUnlock()
		return nil, err
	}
	a.mu.RLock()
	remote, currentKey, currentChained := a.current, a.currentKey, a.currentChained
	a.mu.RUnlock()
	a.resolver.mu.RUnlock()
	if current && remote != nil && currentKey == key && currentChained == chained {
		return remote, nil
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-a.resolver.closedCh:
		return nil, ErrClosed
	case a.build <- struct{}{}:
	}
	defer func() { <-a.build }()
	for attempt := 0; attempt < 3; attempt++ {
		// Both queued builds and factories can outlive a discovery snapshot.
		resolved, err = a.resolver.currentResolvedForBuild(ctx, a.callerKey, a.protocolBinding)
		if err != nil {
			return nil, err
		}
		key, err = resolvedAgentKey(*resolved)
		if err != nil {
			return nil, adaptererrors.WrapError("serialize resolved AgentCard", err)
		}
		a.resolver.mu.RLock()
		current, err = a.resolver.resolvedKeyIsCurrentLocked(
			ctx,
			a.callerKey,
			a.protocolBinding,
			key,
		)
		if err != nil {
			a.resolver.mu.RUnlock()
			return nil, err
		}
		a.mu.RLock()
		remote, currentKey, currentChained = a.current, a.currentKey, a.currentChained
		a.mu.RUnlock()
		a.resolver.mu.RUnlock()
		if !current {
			continue
		}
		if remote != nil && currentKey == key && currentChained == chained {
			return remote, nil
		}
		remote, err = a.resolver.buildRemoteAgentForResolved(
			ctx, resolved, a.factories, a.factoriesV0, a.legacyV1Factories,
		)
		if err != nil {
			return nil, err
		}
		a.resolver.mu.RLock()
		current, err = a.resolver.resolvedKeyIsCurrentLocked(
			ctx,
			a.callerKey,
			a.protocolBinding,
			key,
		)
		if err != nil {
			a.resolver.mu.RUnlock()
			return nil, err
		}
		if !current {
			a.resolver.mu.RUnlock()
			continue
		}
		a.mu.Lock()
		a.current, a.currentKey, a.currentChained = remote, key, chained
		a.mu.Unlock()
		a.resolver.mu.RUnlock()
		return remote, nil
	}
	return nil, fmt.Errorf("%w: client build was superseded", ErrNoAvailableInstance)
}

func (a *dynamicRemoteAgent) Tools() []tool.Tool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.current == nil {
		return []tool.Tool{}
	}
	return a.current.Tools()
}

func (a *dynamicRemoteAgent) Info() agent.Info {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.current == nil {
		return agent.Info{}
	}
	return a.current.Info()
}

func (a *dynamicRemoteAgent) SubAgents() []agent.Agent {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.current == nil {
		return []agent.Agent{}
	}
	return a.current.SubAgents()
}

func (a *dynamicRemoteAgent) FindSubAgent(name string) agent.Agent {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.current == nil {
		return nil
	}
	return a.current.FindSubAgent(name)
}

func (r *Resolver) buildRemoteAgentForResolved(
	ctx context.Context,
	resolved *ResolvedAgent,
	factories []RemoteAgentOptionsFactory,
	factoriesV0 []RemoteAgentV0OptionsFactory,
	legacyV1Factories bool,
) (agent.Agent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkOpen(ctx); err != nil {
		return nil, err
	}
	if agentcard.IsV0ProtocolVersion(resolved.ProtocolVersion) {
		if legacyV1Factories && hasNonNilV1Factories(factories) {
			return nil, fmt.Errorf(
				"%w: A2A v0.2.x interface requires RemoteAgentProtocolOptions with V0 factories",
				ErrProtocolOptionsMismatch,
			)
		}
		return r.buildV0RemoteAgentForResolved(ctx, resolved, factoriesV0)
	}
	return r.buildV2RemoteAgentForResolved(ctx, resolved, factories)
}

func hasNonNilV1Factories(factories []RemoteAgentOptionsFactory) bool {
	for _, factory := range factories {
		if factory != nil {
			return true
		}
	}
	return false
}

func (r *Resolver) buildV2RemoteAgentForResolved(
	ctx context.Context,
	resolved *ResolvedAgent,
	factories []RemoteAgentOptionsFactory,
) (*a2aagent.A2AAgent, error) {
	if err := r.checkOpen(ctx); err != nil {
		return nil, err
	}
	var buildOptions []a2aagent.Option
	for _, factory := range factories {
		if factory == nil {
			continue
		}
		options, err := factory(ctx)
		if err != nil {
			return nil, adaptererrors.WrapError("configure A2A client", err)
		}
		for _, option := range options {
			if option != nil {
				buildOptions = append(buildOptions, option)
			}
		}
	}
	if err := r.checkOpen(ctx); err != nil {
		return nil, err
	}
	clientCard, err := clientCardForResolved(*resolved)
	if err != nil {
		return nil, err
	}
	buildOptions = append(buildOptions, a2aagent.WithAgentCard(&clientCard))
	if tenant := strings.TrimSpace(resolved.Tenant); tenant != "" {
		buildOptions = append(
			buildOptions,
			a2aagent.WithA2AClientExtraOptions(a2aclient.WithTenant(tenant)),
		)
	}
	if binding := strings.TrimSpace(resolved.ProtocolBinding); binding != "" {
		buildOptions = append(
			buildOptions,
			a2aagent.WithA2AClientExtraOptions(a2aclient.WithProtocolBinding(binding)),
		)
	}
	if _, chained := agentchain.FromContext(ctx); chained {
		buildOptions = append(buildOptions, a2aagent.WithA2AClientExtraOptions(
			a2aclient.WithHTTPReqHandler(delegatedRemoteHTTPHandler{}),
		))
	}
	if reporter := r.reporter; reporter != nil {
		instance := resolved.instance
		buildOptions = append(buildOptions, a2aagent.WithA2AClientExtraOptions(
			a2aclient.WithCallCompletionCallback(func(_ context.Context, call a2aclient.CallCompletion) {
				reportA2ACall(reporter, instance, a2aCallFromV2(call))
			}),
		))
	}
	remote, err := a2aagent.New(buildOptions...)
	if err != nil {
		return nil, adaptererrors.WrapError("create A2A client", err)
	}
	if err := r.checkOpen(ctx); err != nil {
		return nil, err
	}
	return remote, nil
}

func (r *Resolver) buildV0RemoteAgentForResolved(
	ctx context.Context,
	resolved *ResolvedAgent,
	factories []RemoteAgentV0OptionsFactory,
) (*a2aagentv0.A2AAgent, error) {
	if err := r.checkOpen(ctx); err != nil {
		return nil, err
	}
	clientCard, err := v0ClientCardForResolved(*resolved)
	if err != nil {
		return nil, err
	}
	buildOptions := []a2aagentv0.Option{
		a2aagentv0.WithName(clientCard.Name),
		a2aagentv0.WithDescription(clientCard.Description),
	}
	for _, factory := range factories {
		if factory == nil {
			continue
		}
		options, err := factory(ctx)
		if err != nil {
			return nil, adaptererrors.WrapError("configure A2A v0 client", err)
		}
		for _, option := range options {
			if option != nil {
				buildOptions = append(buildOptions, option)
			}
		}
	}
	if err := r.checkOpen(ctx); err != nil {
		return nil, err
	}
	endpointPathMiddleware, err := newV0EndpointPathMiddleware(resolved.Endpoint)
	if err != nil {
		return nil, err
	}
	buildOptions = append(buildOptions, a2aagentv0.WithAgentCard(&clientCard))
	buildOptions = append(buildOptions, a2aagentv0.WithA2AClientExtraOptions(
		a2aclientv0.WithMiddleware(endpointPathMiddleware),
	))
	if _, chained := agentchain.FromContext(ctx); chained {
		buildOptions = append(buildOptions, a2aagentv0.WithA2AClientExtraOptions(
			a2aclientv0.WithHTTPReqHandler(delegatedRemoteHTTPHandler{}),
		))
	}
	if reporter := r.reporter; reporter != nil {
		instance := resolved.instance
		buildOptions = append(buildOptions, a2aagentv0.WithA2AClientExtraOptions(
			a2aclientv0.WithCallCompletionCallback(func(_ context.Context, call a2aclientv0.CallCompletion) {
				reportA2ACall(reporter, instance, a2aCallFromV0(call))
			}),
		))
	}
	remote, err := a2aagentv0.New(buildOptions...)
	if err != nil {
		return nil, adaptererrors.WrapError("create A2A v0 client", err)
	}
	if err := r.checkOpen(ctx); err != nil {
		return nil, err
	}
	return remote, nil
}

func v0ClientCardForResolved(resolved ResolvedAgent) (a2aserverv0.AgentCard, error) {
	var card a2aserverv0.AgentCard
	if err := json.Unmarshal([]byte(resolved.CardJSON), &card); err != nil {
		return a2aserverv0.AgentCard{}, adaptererrors.WrapError("decode A2A v0 AgentCard", err)
	}
	card.URL = resolved.Endpoint
	return card, nil
}

// v0EndpointPathMiddleware restores the exact advertised v0 JSON-RPC path.
// The v0 client appends a trailing slash to its base URL before sending RPCs.
type v0EndpointPathMiddleware struct {
	path    string
	rawPath string
}

func newV0EndpointPathMiddleware(endpoint string) (v0EndpointPathMiddleware, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return v0EndpointPathMiddleware{}, adaptererrors.WrapError("parse A2A endpoint", err)
	}
	return v0EndpointPathMiddleware{path: parsed.Path, rawPath: parsed.RawPath}, nil
}

func (m v0EndpointPathMiddleware) Wrap(next a2aclientv0.HTTPReqHandler) a2aclientv0.HTTPReqHandler {
	return v0EndpointPathHandler{next: next, path: m.path, rawPath: m.rawPath}
}

type v0EndpointPathHandler struct {
	next    a2aclientv0.HTTPReqHandler
	path    string
	rawPath string
}

func (h v0EndpointPathHandler) Handle(
	ctx context.Context,
	client *http.Client,
	req *http.Request,
) (*http.Response, error) {
	if req != nil && req.URL != nil && h.path != "" && h.path != "/" &&
		!strings.HasSuffix(h.path, "/") && req.URL.Path == h.path+"/" {
		cloned := req.Clone(req.Context())
		cloned.URL.Path = h.path
		cloned.URL.RawPath = h.rawPath
		req = cloned
	}
	return h.next.Handle(ctx, client, req)
}

type delegatedRemoteHTTPHandler struct{}

func (delegatedRemoteHTTPHandler) Handle(
	ctx context.Context, client *http.Client, request *http.Request,
) (*http.Response, error) {
	if client == nil {
		return nil, errors.New("A2A HTTP client is nil")
	}
	chain, ok := agentchain.FromContext(ctx)
	if !ok {
		return nil, errors.New("trusted Agent delegation chain is required")
	}
	request = request.Clone(ctx)
	agentchain.SetHeaders(request.Header, chain)
	request.GetBody = nil
	callClient := *client
	callClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	response, err := callClient.Do(request)
	if err == nil && (response.StatusCode < 200 || response.StatusCode >= 300) {
		_ = response.Body.Close()
		return response, fmt.Errorf("A2A endpoint returned HTTP status %d", response.StatusCode)
	}
	return response, err
}

func clientCardForResolved(resolved ResolvedAgent) (a2aprotocolserver.AgentCard, error) {
	card, err := agentcard.CloneAgentCard(resolved.Card)
	if err != nil {
		return a2aprotocolserver.AgentCard{}, adaptererrors.WrapError("copy AgentCard", err)
	}
	card.NormalizeInterfaces()
	selected, err := agentcard.SelectConsumableInterfaceWithProtocolVersion(
		card,
		resolved.A2AVersion,
		resolved.ProtocolBinding,
		resolved.ProtocolVersion,
	)
	if err != nil {
		return a2aprotocolserver.AgentCard{}, err
	}
	selectedURL := selected.URL
	selected.URL = resolved.Endpoint
	interfaces := make([]a2aprotocolserver.AgentInterface, 0, len(card.SupportedInterfaces))
	interfaces = append(interfaces, selected)
	removed := false
	for _, item := range card.SupportedInterfaces {
		if !removed &&
			strings.EqualFold(item.ProtocolBinding, selected.ProtocolBinding) &&
			item.URL == selectedURL {
			removed = true
			continue
		}
		interfaces = append(interfaces, item)
	}
	card.SupportedInterfaces = interfaces
	card.URL = resolved.Endpoint
	return card, nil
}

func (r *Resolver) checkOpen(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return ErrClosed
	}
	return nil
}

func (r *Resolver) currentResolvedForBuild(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
) (*ResolvedAgent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if callerKey == "" {
		callerKey = "default"
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, ErrClosed
	}
	bindingState := r.bindingStateLocked(protocolBinding)
	resolved, retry, err := r.recoverCurrentResolveLocked(bindingState, callerKey, protocolBinding)
	r.mu.Unlock()
	if retry {
		return r.ResolveWithBinding(ctx, callerKey, protocolBinding)
	}
	return resolved, err
}

func (r *Resolver) resolvedKeyIsCurrentLocked(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
	key string,
) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if r.closed {
		return false, ErrClosed
	}
	if callerKey == "" {
		callerKey = "default"
	}
	state := r.bindingStateReadOnlyLocked(protocolBinding)
	if state == nil {
		return false, nil
	}
	if state.lastCommittedError != nil {
		return false, state.lastCommittedError
	}
	caller, ok := state.callers[callerKey]
	if !ok {
		return false, nil
	}
	if r.now().Sub(caller.lastSeen) > resolverFallbackTTL {
		return false, fmt.Errorf("%w: cached AgentCard expired during client build", ErrNoAvailableInstance)
	}
	for _, candidate := range state.latestCandidates {
		if candidate.InstanceID == caller.instanceID {
			bound, err := bindResolvedAgentWithProtocolVersion(*candidate, protocolBinding, r.protocolVersion)
			if err != nil {
				return false, nil
			}
			currentKey, err := resolvedAgentKey(bound)
			return currentKey == key, err
		}
	}
	return false, nil
}

func resolvedAgentKey(resolved ResolvedAgent) (string, error) {
	return resolved.InstanceID + "\n" + resolved.Endpoint + "\n" +
		resolved.CardJSON + "\n" + resolved.ProtocolBinding + "\n" +
		resolved.ProtocolVersion + "\n" + resolved.Tenant + "\n" +
		fmt.Sprint(resolved.instance.GetPort()) + "\n" + resolved.instance.GetLogicSet(), nil
}

func resolveInstance(instance model.Instance, protocolBinding string) (*ResolvedAgent, error) {
	return resolveInstanceWithProtocolVersion(instance, protocolBinding, "")
}

func resolveInstanceWithProtocolVersion(
	instance model.Instance,
	protocolBinding string,
	protocolVersion string,
) (*ResolvedAgent, error) {
	metadata := instance.GetMetadata()
	parsedMetadata, card, err := agentcard.ParseAgentInstanceMetadata(metadata)
	if err != nil {
		return nil, adaptererrors.WrapError("parse AgentCard metadata", err)
	}
	item, err := agentcard.SelectConsumableInterfaceWithProtocolVersion(
		card, parsedMetadata.A2AVersion, protocolBinding, protocolVersion,
	)
	if err != nil {
		return nil, err
	}
	endpoint, err := agentcard.Endpoint(item)
	if err != nil {
		return nil, adaptererrors.WrapError("parse AgentCard interface", err)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, errors.New("AgentCard interface is invalid")
	}
	cardIP := net.ParseIP(parsed.Hostname())
	instanceIP := net.ParseIP(instance.GetHost())
	if cardIP == nil || instanceIP == nil || !cardIP.Equal(instanceIP) {
		return nil, fmt.Errorf(
			"AgentCard interface host %q does not match instance host %q",
			parsed.Hostname(),
			instance.GetHost(),
		)
	}

	copiedMetadata := make(map[string]string, len(metadata))
	for key, value := range metadata {
		copiedMetadata[key] = value
	}
	return &ResolvedAgent{
		InstanceID:      instance.GetId(),
		Endpoint:        endpoint,
		Card:            card,
		CardJSON:        parsedMetadata.CardJSON,
		A2AVersion:      parsedMetadata.A2AVersion,
		Metadata:        copiedMetadata,
		ProtocolBinding: item.ProtocolBinding,
		ProtocolVersion: item.ProtocolVersion,
		Tenant:          strings.TrimSpace(item.Tenant),
		instance:        instance,
	}, nil
}

func bindResolvedAgentWithProtocolVersion(
	resolved ResolvedAgent,
	protocolBinding string,
	protocolVersion string,
) (ResolvedAgent, error) {
	item, err := agentcard.SelectConsumableInterfaceWithProtocolVersion(
		resolved.Card,
		resolved.A2AVersion,
		protocolBinding,
		protocolVersion,
	)
	if err != nil {
		return ResolvedAgent{}, err
	}
	endpoint, err := agentcard.Endpoint(item)
	if err != nil {
		return ResolvedAgent{}, err
	}
	resolved.Endpoint = endpoint
	resolved.ProtocolBinding = item.ProtocolBinding
	resolved.ProtocolVersion = item.ProtocolVersion
	resolved.Tenant = strings.TrimSpace(item.Tenant)
	return resolved, nil
}

func stableIndex(key string, count int) int {
	if count <= 1 {
		return 0
	}
	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(key))
	return int(hasher.Sum64() % uint64(count))
}

func (r *Resolver) resolveFallback(
	sequence uint64,
	callerKey string,
	protocolBinding string,
	cause error,
) (*ResolvedAgent, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, ErrClosed
	}
	bindingState := r.bindingStateLocked(protocolBinding)
	if !canFallbackDiscoveryError(cause) {
		if !r.isStaleResolveLocked(sequence, bindingState) {
			bindingState.lastCommittedIteration = sequence
			bindingState.lastCommittedError = cause
			bindingState.latestCandidates = nil
			r.pruneUnavailableAgentsLocked(bindingState, nil)
		}
		r.mu.Unlock()
		return nil, cause
	}
	if bindingState.lastCommittedError != nil {
		err := fmt.Errorf("%w: discover A2A instances: %w: %w",
			ErrNoAvailableInstance, cause, bindingState.lastCommittedError)
		r.mu.Unlock()
		return nil, err
	}
	caller, ok := bindingState.callers[callerKey]
	expired := ok && r.now().Sub(caller.lastSeen) > resolverFallbackTTL
	if !ok {
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: discover A2A instances: %w", ErrNoAvailableInstance, cause)
	}
	if expired {
		delete(bindingState.callers, callerKey)
		if !bindingState.agentHasOtherCallerLocked(caller.instanceID) {
			delete(bindingState.agents, caller.instanceID)
		}
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: cached AgentCard expired: %w", ErrNoAvailableInstance, cause)
	}
	fallback, hasFallback := bindingState.agents[caller.instanceID]
	if hasFallback {
		caller.lastUsed = r.now()
		bindingState.callers[callerKey] = caller
	}
	r.mu.Unlock()
	if !hasFallback {
		return nil, fmt.Errorf("%w: discover A2A instances: %w", ErrNoAvailableInstance, cause)
	}
	bound, err := bindResolvedAgentWithProtocolVersion(fallback, protocolBinding, r.protocolVersion)
	if err != nil {
		return nil, fmt.Errorf("%w: cached AgentCard is incompatible with protocol binding: %w",
			ErrNoAvailableInstance, err)
	}
	copied, err := cloneResolvedAgent(bound)
	if err != nil {
		return nil, fmt.Errorf("copy cached AgentCard: %w", err)
	}
	adaptermetrics.ReportAgentDiscoveryFallback(r.namespace, r.service)
	log.Warnf("Polaris discovery failed for service %s, using cached AgentCard: %v", r.service, cause)
	return &copied, nil
}

func canFallbackDiscoveryError(cause error) bool {
	var sdkError model.SDKError
	if errors.As(cause, &sdkError) {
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
	return true
}

func (r *Resolver) recoverCurrentResolveLocked(
	state *resolverBindingState,
	callerKey string,
	protocolBinding string,
) (*ResolvedAgent, bool, error) {
	if r.closed {
		return nil, false, ErrClosed
	}
	if state.lastCommittedError != nil {
		return nil, false, state.lastCommittedError
	}
	if len(state.latestCandidates) == 0 || r.now().Sub(state.latestSeen) > resolverFallbackTTL {
		return nil, true, nil
	}
	selected := state.latestCandidates[stableIndex(callerKey, len(state.latestCandidates))]
	bound, err := bindResolvedAgentWithProtocolVersion(*selected, protocolBinding, r.protocolVersion)
	if err != nil {
		return nil, true, nil
	}
	selected = &bound
	if caller, ok := state.callers[callerKey]; ok {
		for _, candidate := range state.latestCandidates {
			if candidate.InstanceID == caller.instanceID {
				bound, bindErr := bindResolvedAgentWithProtocolVersion(
					*candidate, protocolBinding, r.protocolVersion,
				)
				if bindErr != nil {
					return nil, true, nil
				}
				selected = &bound
				break
			}
		}
	}
	copied, err := cloneResolvedAgent(*selected)
	if err != nil {
		return nil, false, err
	}
	now := r.now()
	r.evictCallerLocked(state, callerKey, now)
	state.callers[callerKey] = resolverCaller{
		instanceID: selected.InstanceID,
		lastSeen:   state.latestSeen,
		lastUsed:   now,
	}
	state.agents[selected.InstanceID] = *selected
	return &copied, false, nil
}

func (r *Resolver) isStaleResolveLocked(sequence uint64, state *resolverBindingState) bool {
	return sequence <= state.lastCommittedIteration
}

func (r *Resolver) commitInvalidResolve(
	sequence uint64,
	callerKey string,
	protocolBinding string,
	cause error,
) (*ResolvedAgent, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, false, ErrClosed
	}
	bindingState := r.bindingStateLocked(protocolBinding)
	if r.isStaleResolveLocked(sequence, bindingState) {
		return r.recoverCurrentResolveLocked(bindingState, callerKey, protocolBinding)
	}
	bindingState.lastCommittedIteration = sequence
	bindingState.lastCommittedError = cause
	bindingState.latestCandidates = nil
	r.pruneUnavailableAgentsLocked(bindingState, nil)
	return nil, false, cause
}

func (r *Resolver) commitSuccessfulResolveLocked(
	sequence uint64,
	state *resolverBindingState,
	callerKey string,
	selected *ResolvedAgent,
) error {
	now := r.now()
	fallback, err := cloneResolvedAgent(*selected)
	if err != nil {
		return err
	}
	state.lastCommittedIteration = sequence
	state.lastCommittedError = nil
	r.evictCallerLocked(state, callerKey, now)
	state.callers[callerKey] = resolverCaller{
		instanceID: selected.InstanceID,
		lastSeen:   now,
		lastUsed:   now,
	}
	state.agents[selected.InstanceID] = fallback
	return nil
}

func (r *Resolver) evictCallerLocked(state *resolverBindingState, callerKey string, now time.Time) {
	if _, exists := state.callers[callerKey]; exists || len(state.callers) < maxResolverCallerEntries {
		return
	}
	oldestKey := ""
	var oldestTime time.Time
	for key, caller := range state.callers {
		if oldestKey == "" || caller.lastUsed.Before(oldestTime) {
			oldestKey = key
			oldestTime = caller.lastUsed
		}
	}
	if oldestKey == "" {
		return
	}
	evicted := state.callers[oldestKey]
	delete(state.callers, oldestKey)
	if !state.agentHasOtherCallerLocked(evicted.instanceID) {
		delete(state.agents, evicted.instanceID)
	}
}

func (r *Resolver) pruneUnavailableAgentsLocked(
	state *resolverBindingState,
	candidates []*ResolvedAgent,
) {
	available := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		available[candidate.InstanceID] = struct{}{}
		if _, cached := state.agents[candidate.InstanceID]; cached {
			state.agents[candidate.InstanceID] = *candidate
		}
	}
	for id := range state.agents {
		if _, ok := available[id]; !ok {
			delete(state.agents, id)
		}
	}
	for key, caller := range state.callers {
		if _, ok := available[caller.instanceID]; !ok {
			delete(state.callers, key)
		}
	}
}

func (state *resolverBindingState) agentHasOtherCallerLocked(instanceID string) bool {
	for _, caller := range state.callers {
		if caller.instanceID == instanceID {
			return true
		}
	}
	return false
}

func cloneResolvedAgent(agent ResolvedAgent) (ResolvedAgent, error) {
	metadata := make(map[string]string, len(agent.Metadata))
	for key, value := range agent.Metadata {
		metadata[key] = value
	}
	agent.Metadata = metadata
	card, err := agentcard.CloneAgentCard(agent.Card)
	if err != nil {
		return ResolvedAgent{}, err
	}
	agent.Card = card
	return agent, nil
}
