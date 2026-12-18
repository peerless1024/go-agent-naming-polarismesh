/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package trpcagentpolaris is a compatibility facade for the domain packages.
// New code can import the agent, naming, and server/a2a packages directly.
package trpcagentpolaris

import (
	"time"

	"github.com/polarismesh/polaris-go/api"
	a2a "trpc.group/trpc-go/trpc-a2a-go/v2/server"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	a2aserver "trpc.group/trpc-go/trpc-agent-go/server/a2a/v1"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentapi"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/agentcard"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/errors"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
	adapterserver "trpc.group/trpc-go/trpc-agent-naming-polarismesh/server/a2a"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/version"
)

type (
	// Config is the adapter configuration.
	Config = config.Config
	// AutoDiscoveryConfig configures dynamic A2A Agent discovery.
	AutoDiscoveryConfig = config.AutoDiscoveryConfig
	// SkillRef identifies a Polaris Skill version.
	SkillRef = config.SkillRef
	// Runtime owns the adapter lifecycle.
	Runtime = agent.Runtime
	// Option configures a Runtime.
	Option = agent.Option
	// AgentAPI provides AI Agent Service CRUD.
	AgentAPI = agentapi.AgentAPI
	// GetAgentServiceRequest identifies one AI Agent service.
	GetAgentServiceRequest = agentapi.GetServiceRequest
	// EnsureAgentServiceRequest creates or updates one AI Agent service.
	EnsureAgentServiceRequest = agentapi.EnsureServiceRequest
	// MountAgentSkillsRequest mounts service-level Skills.
	MountAgentSkillsRequest = agentapi.MountSkillsRequest
	// UnmountAgentSkillsRequest removes service-level Skills.
	UnmountAgentSkillsRequest = agentapi.UnmountSkillsRequest
	// DeleteAgentServiceRequest deletes one AI Agent service.
	DeleteAgentServiceRequest = agentapi.DeleteServiceRequest
	// AgentCardBuilder builds the immutable registration card.
	AgentCardBuilder = agent.AgentCardBuilder
	// AgentInstanceMetadata is the registration metadata view.
	AgentInstanceMetadata = agentcard.AgentInstanceMetadata
	// ResolvedAgent is a validated remote A2A instance.
	ResolvedAgent = naming.ResolvedAgent
	// Resolver discovers healthy A2A instances.
	Resolver = naming.Resolver
	// RemoteAgentOptionsFactory creates independently owned A2A v1.0 client options.
	RemoteAgentOptionsFactory = naming.RemoteAgentOptionsFactory
	// RemoteAgentV0OptionsFactory creates independently owned A2A v0.2.x client options.
	RemoteAgentV0OptionsFactory = naming.RemoteAgentV0OptionsFactory
	// RemoteAgentProtocolOptions groups protocol-specific A2A client option factories.
	RemoteAgentProtocolOptions = naming.RemoteAgentProtocolOptions
	// RegistrationSnapshot is the atomic registration metadata/host/version/port/protocol view.
	RegistrationSnapshot = naming.RegistrationSnapshot
	// MetadataProvider supplies instance metadata at registration.
	MetadataProvider = naming.MetadataProvider
	// MetadataProviderFunc adapts a function to MetadataProvider.
	MetadataProviderFunc = naming.MetadataProviderFunc
	// MetadataRegistrar installs and removes metadata providers.
	MetadataRegistrar = naming.MetadataRegistrar
	// InstanceLister is the ConsumerAPI subset used by discovery.
	InstanceLister = naming.InstanceLister
	// ContextInstanceLister receives the caller context during instance discovery.
	ContextInstanceLister = naming.ContextInstanceLister
	// AutoDiscovery owns the model-visible dynamic Agent discovery tools.
	AutoDiscovery = agent.AutoDiscovery
	// AutoDiscoveryOption configures one AutoDiscovery component.
	AutoDiscoveryOption = agent.AutoDiscoveryOption
	// DiscoveredSubAgents contains lazy Agents for one request-scoped coordinator.
	DiscoveredSubAgents = agent.DiscoveredSubAgents
	// AgentCatalog queries the AI Agent services visible to one caller.
	AgentCatalog = agent.AgentCatalog
	// AgentCatalogFunc adapts a function to AgentCatalog.
	AgentCatalogFunc = agent.AgentCatalogFunc
	// AgentCatalogService is one AI Agent service returned by the catalog.
	AgentCatalogService = agent.AgentCatalogService
	// AgentCatalogResponse is one namespace-scoped Agent catalog snapshot.
	AgentCatalogResponse = agent.AgentCatalogResponse
	// AgentCandidate is one immutable candidate stored for a coordinator run.
	AgentCandidate = agent.AgentCandidate
	// AgentSkillSummary is the bounded Skill information exposed to the model.
	AgentSkillSummary = agent.AgentSkillSummary
	// AgentInvocationRequest describes one selected remote Agent call.
	AgentInvocationRequest = agent.AgentInvocationRequest
	// AgentInvocationResult is the bounded result of one remote Agent call.
	AgentInvocationResult = agent.AgentInvocationResult
	// AgentInvoker invokes one selected candidate.
	AgentInvoker = agent.AgentInvoker
	// CatalogContextProvider attaches per-call catalog credentials.
	CatalogContextProvider = agent.CatalogContextProvider
	// A2AClientOptionsFactory creates client options for one selected candidate.
	A2AClientOptionsFactory = agent.A2AClientOptionsFactory
	// A2ARequestOptionsFactory creates request options for one selected candidate.
	A2ARequestOptionsFactory = agent.A2ARequestOptionsFactory
	// StaticAgent identifies one statically configured fallback Agent.
	StaticAgent = agent.StaticAgent
	// StaticFallback returns a fallback Agent when the catalog is unavailable.
	StaticFallback = agent.StaticFallback
	// StaticTargetMatcher reports whether a static target already matched.
	StaticTargetMatcher = agent.StaticTargetMatcher
	// ChainContext describes one trusted A2A Agent delegation chain.
	ChainContext = agent.ChainContext
	// ChainMiddlewareOptions configures trusted delegation-chain propagation.
	ChainMiddlewareOptions = adapterserver.ChainMiddlewareOptions
)

var (
	// ErrClosed indicates that a runtime or resolver is closed.
	ErrClosed = errors.ErrClosed
	// ErrNotPrepared indicates that provider resources are not ready.
	ErrNotPrepared = errors.ErrNotPrepared
	// ErrInvalidConfig indicates an invalid adapter configuration.
	ErrInvalidConfig = errors.ErrInvalidConfig
	// ErrNoAvailableInstance indicates that no usable A2A instance exists.
	ErrNoAvailableInstance = errors.ErrNoAvailableInstance
	// ErrUnsupportedProtocolBinding indicates that the fixed A2A client cannot use a binding.
	ErrUnsupportedProtocolBinding = errors.ErrUnsupportedProtocolBinding
	// ErrProtocolOptionsMismatch indicates option factories do not match the selected protocol version.
	ErrProtocolOptionsMismatch = errors.ErrProtocolOptionsMismatch
	// ErrAgentServiceAPIUnsupported indicates that AgentAPI is unavailable.
	ErrAgentServiceAPIUnsupported = errors.ErrAgentServiceAPIUnsupported
	// ErrSkillInstallerUnsupported indicates that SkillAPI is unavailable.
	ErrSkillInstallerUnsupported = errors.ErrSkillInstallerUnsupported
	// ErrMetadataRegistrarUnsupported indicates that metadata registration is unavailable.
	ErrMetadataRegistrarUnsupported = errors.ErrMetadataRegistrarUnsupported
)

const (
	// Version is the adapter version.
	Version = version.Version

	// MetadataAgentName is the instance metadata key for the Agent name.
	MetadataAgentName = agentcard.MetadataAgentName
	// MetadataAgentCard is the instance metadata key for the serialized AgentCard.
	MetadataAgentCard = agentcard.MetadataAgentCard
	// MetadataA2AVersion is the AgentCard schema version metadata key.
	MetadataA2AVersion = agentcard.MetadataA2AVersion
	// A2AVersionV03 identifies the A2A v0.3 card schema.
	A2AVersionV03 = config.A2AVersionV03
	// A2AVersionV10 identifies the A2A v1.0 card schema.
	A2AVersionV10 = config.A2AVersionV10
	// SkillModeNames installs only explicitly named Skills.
	SkillModeNames = config.SkillModeNames
	// SkillModePublished installs published Skills from paginated listing.
	SkillModePublished = config.SkillModePublished
	// SkillModeMounted installs Skills mounted on the Agent service.
	SkillModeMounted = config.SkillModeMounted

	// DiscoverAgentsToolName is the model-visible catalog search tool name.
	DiscoverAgentsToolName = agent.DiscoverAgentsToolName
	// InvokeAgentToolName is the model-visible selected Agent invocation tool name.
	InvokeAgentToolName = agent.InvokeAgentToolName
	// ChainIDHeader carries the stable delegation-chain identifier.
	ChainIDHeader = agent.ChainIDHeader
	// ChainHopCountHeader carries the number of remote Agent calls already made.
	ChainHopCountHeader = agent.ChainHopCountHeader
	// ChainMaxHopsHeader carries the most restrictive hop limit seen so far.
	ChainMaxHopsHeader = agent.ChainMaxHopsHeader
)

// New creates an adapter runtime.
func New(options ...Option) (*Runtime, error) { return agent.New(options...) }

// DefaultConfig returns the adapter defaults.
func DefaultConfig() Config { return config.DefaultConfig() }

// NewA2AServer builds an A2A v1 server with the Runtime AgentCard.
func NewA2AServer(r *Runtime, agentRunner runner.Runner, options ...a2aserver.Option) (*a2a.A2AServer, error) {
	return adapterserver.NewA2AServer(r, agentRunner, options...)
}

// NewAgentCard builds an A2A v1 AgentCard from provider configuration.
func NewAgentCard(cfg Config, tools ...tool.Tool) (a2a.AgentCard, error) {
	return agentcard.NewAgentCard(cfg, tools...)
}

// ValidateAgentCard verifies the card's required fields and endpoint.
func ValidateAgentCard(cfg Config, card *a2a.AgentCard) error {
	return agentcard.ValidateAgentCard(cfg, card)
}

// BuildAgentInstanceMetadata serializes a validated AgentCard into metadata.
func BuildAgentInstanceMetadata(cfg Config, card a2a.AgentCard) (map[string]string, error) {
	return agentcard.BuildAgentInstanceMetadata(cfg, card)
}

// ValidateAgentInstanceMetadata validates the three-key metadata contract.
func ValidateAgentInstanceMetadata(metadata map[string]string) error {
	return agentcard.ValidateAgentInstanceMetadata(metadata)
}

// ParseAgentInstanceMetadata decodes and validates AgentCard metadata.
func ParseAgentInstanceMetadata(
	metadata map[string]string,
) (AgentInstanceMetadata, a2a.AgentCard, error) {
	return agentcard.ParseAgentInstanceMetadata(metadata)
}

// SDKContextFromFramework returns the SDK context for an initialized registry.
func SDKContextFromFramework(service string) (api.SDKContext, bool) {
	return agent.SDKContextFromFramework(service)
}

// FrameworkInstanceVersion returns the framework instance version.
func FrameworkInstanceVersion(service string) (string, bool) {
	return agent.FrameworkInstanceVersion(service)
}

// WithConfig replaces the adapter configuration.
func WithConfig(cfg Config) Option { return agent.WithConfig(cfg) }

// WithSDKContext borrows a Polaris SDK context.
func WithSDKContext(sdkContext api.SDKContext) Option {
	return agent.WithSDKContext(sdkContext)
}

// WithService sets the Polaris namespace and service.
func WithService(namespace, service string) Option {
	return agent.WithService(namespace, service)
}

// WithAgentCard supplies a fully built A2A v1 AgentCard.
func WithAgentCard(card a2a.AgentCard) Option { return agent.WithAgentCard(card) }

// WithAgentCardBuilder supplies a card builder.
func WithAgentCardBuilder(builder AgentCardBuilder) Option {
	return agent.WithAgentCardBuilder(builder)
}

// WithAgentCardJSON supplies an exact serialized AgentCard.
func WithAgentCardJSON(version string, raw []byte) Option {
	return agent.WithAgentCardJSON(version, raw)
}

// WithAgentInstanceMetadata supplies canonical three-key static metadata.
func WithAgentInstanceMetadata(version string, metadata map[string]string) Option {
	return agent.WithAgentInstanceMetadata(version, metadata)
}

// WithCardTools advertises tools as AgentCard skills.
func WithCardTools(tools ...tool.Tool) Option { return agent.WithCardTools(tools...) }

// WithSkillRefs sets explicitly configured Skills.
func WithSkillRefs(refs ...SkillRef) Option { return agent.WithSkillRefs(refs...) }

// WithSkillCacheDir sets the local Skill installation root.
func WithSkillCacheDir(directory string) Option {
	return agent.WithSkillCacheDir(directory)
}

// WithMountSkills enables service-level Skill mounting.
func WithMountSkills(enabled bool) Option { return agent.WithMountSkills(enabled) }

// WithAgentAPI injects an AI Agent Service API implementation.
func WithAgentAPI(agentAPI AgentAPI) Option { return agent.WithAgentAPI(agentAPI) }

// NewAgentAPIByContext creates an adapter-owned API from a borrowed SDK context.
func NewAgentAPIByContext(sdkContext api.SDKContext, options ...agentapi.Option) AgentAPI {
	return agentapi.NewByContext(sdkContext, options...)
}

// NewAgentAPI creates an adapter-owned API; Console service writes are optional.
func NewAgentAPI(sdkContext api.SDKContext, options ...agentapi.Option) AgentAPI {
	return agentapi.New(sdkContext, options...)
}

// WithSkillAPI injects a Polaris SkillAPI implementation.
func WithSkillAPI(skillAPI api.SkillAPI) Option { return agent.WithSkillAPI(skillAPI) }

// WithMetadataRegistrar injects the dynamic metadata registrar.
func WithMetadataRegistrar(registrar MetadataRegistrar) Option {
	return agent.WithMetadataRegistrar(registrar)
}

// WithConsumerAPI injects a custom instance lister.
func WithConsumerAPI(consumerAPI InstanceLister) Option {
	return agent.WithConsumerAPI(consumerAPI)
}

// WithAgentCatalog injects the dynamic AI Agent catalog implementation.
func WithAgentCatalog(catalog AgentCatalog) Option {
	return agent.WithAgentCatalog(catalog)
}

// WithAutoDiscoveryCatalog overrides the Runtime Agent catalog.
func WithAutoDiscoveryCatalog(catalog AgentCatalog) AutoDiscoveryOption {
	return agent.WithAutoDiscoveryCatalog(catalog)
}

// WithAutoDiscoveryInvoker overrides the selected Agent invoker.
func WithAutoDiscoveryInvoker(invoker AgentInvoker) AutoDiscoveryOption {
	return agent.WithAutoDiscoveryInvoker(invoker)
}

// WithCatalogContext attaches per-call catalog credentials.
func WithCatalogContext(provider CatalogContextProvider) AutoDiscoveryOption {
	return agent.WithCatalogContext(provider)
}

// WithA2AClientOptions creates A2A client options for each selected candidate.
func WithA2AClientOptions(factory A2AClientOptionsFactory) AutoDiscoveryOption {
	return agent.WithA2AClientOptions(factory)
}

// WithA2ARequestOptions creates A2A request options for each selected candidate.
func WithA2ARequestOptions(factory A2ARequestOptionsFactory) AutoDiscoveryOption {
	return agent.WithA2ARequestOptions(factory)
}

// WithStaticFallback supplies a fallback Agent for an unavailable catalog.
func WithStaticFallback(fallback StaticFallback) AutoDiscoveryOption {
	return agent.WithStaticFallback(fallback)
}

// WithStaticTargetMatcher hides discovery tools when a static target already matched.
func WithStaticTargetMatcher(matcher StaticTargetMatcher) AutoDiscoveryOption {
	return agent.WithStaticTargetMatcher(matcher)
}

// WithAutoDiscoveryProtocolBinding selects one A2A protocol binding for candidates.
func WithAutoDiscoveryProtocolBinding(binding string) AutoDiscoveryOption {
	return agent.WithAutoDiscoveryProtocolBinding(binding)
}

// WithA2AChainContext installs trusted delegation-chain middleware on an A2A server.
func WithA2AChainContext(options ChainMiddlewareOptions) a2aserver.Option {
	return adapterserver.WithChainContext(options)
}

// WithDescription sets the generated AgentCard description.
func WithDescription(description string) Option {
	return agent.WithDescription(description)
}

// WithStreaming sets the generated AgentCard streaming capability.
func WithStreaming(enabled bool) Option { return agent.WithStreaming(enabled) }

// WithScheme sets the generated AgentCard URL scheme.
func WithScheme(scheme string) Option { return agent.WithScheme(scheme) }

// WithRegistrationPort sets the Polaris instance registration port.
func WithRegistrationPort(port int) Option { return agent.WithRegistrationPort(port) }

// WithA2AVersion sets the AgentCard schema version.
func WithA2AVersion(version string) Option { return agent.WithA2AVersion(version) }

// WithRegistryEnabled toggles provider metadata registration.
func WithRegistryEnabled(enabled bool) Option { return agent.WithRegistryEnabled(enabled) }

// WithRegistryTTL sets the registration TTL exposed to the naming layer.
func WithRegistryTTL(ttl time.Duration) Option { return agent.WithRegistryTTL(ttl) }

// WithDiscoveryEnabled toggles consumer discovery.
func WithDiscoveryEnabled(enabled bool) Option { return agent.WithDiscoveryEnabled(enabled) }

// WithSkillMode selects names, published, or mounted Skill loading.
func WithSkillMode(mode string) Option { return agent.WithSkillMode(mode) }

// WithSkillLimits sets published Skill pagination and capacity limits.
func WithSkillLimits(listLimit, maxSkills int) Option {
	return agent.WithSkillLimits(listLimit, maxSkills)
}

// WithSkillRefresh configures periodic mounted or published Skill refresh.
func WithSkillRefresh(interval time.Duration) Option {
	return agent.WithSkillRefresh(interval)
}

// WithSkillFailureThreshold sets the number of individual Skill failures allowed.
func WithSkillFailureThreshold(threshold int) Option {
	return agent.WithSkillFailureThreshold(threshold)
}

// WithSkillCacheMaxAge sets when a cached Skill must be downloaded again.
func WithSkillCacheMaxAge(maxAge time.Duration) Option {
	return agent.WithSkillCacheMaxAge(maxAge)
}
