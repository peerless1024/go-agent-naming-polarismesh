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
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarislog "github.com/polarismesh/polaris-go/pkg/log"
	"github.com/polarismesh/polaris-go/pkg/model"
	trpcregistry "trpc.group/trpc-go/trpc-go/naming/registry"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
	polarisregistry "trpc.group/trpc-go/trpc-naming-polarismesh/registry"
)

// WrapRegistry adds one contract report after a successful Polaris registration.
// Prepare the base registry with PrepareRegistryConfig for the same single
// network endpoint. localEndpoint is the address used for contract collection,
// which may differ from the advertised endpoint. The MCP handler must be ready
// before Register is called. When contract reporting is enabled, WrapRegistry
// replaces base.Provider with a validator that delegates to the original
// provider. Pass a newly created registry dedicated to this endpoint during
// setup, then call Register and Deregister through the returned registry.
func (s *PreparedServer) WrapRegistry(
	ctx context.Context, base *polarisregistry.Registry, localEndpoint string,
) (trpcregistry.Registry, error) {
	if s == nil {
		return nil, errors.New("prepared MCP server is required")
	}
	if base == nil {
		return nil, errors.New("initialized Polaris registry is required")
	}
	if err := s.Config.ValidateServer(s.Metadata); err != nil {
		return nil, err
	}
	cfg := base.Config()
	if cfg == nil {
		return nil, errors.New("initialized Polaris registry is required")
	}
	if s.Config.Transport == TransportStdio || !cfg.EnableRegister || !contractReportingEnabled(base.SDKContext()) {
		return base, nil
	}
	if err := s.validateRegistryConfig(cfg); err != nil {
		return nil, err
	}
	localURL, err := url.Parse(localEndpoint)
	if err != nil || (localURL.Scheme != "http" && localURL.Scheme != "https") ||
		localURL.Hostname() == "" || localURL.User != nil || localURL.Fragment != "" {
		return nil, errors.New("MCP contract collection requires an absolute HTTP or HTTPS endpoint")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	mcpConfig := s.Config
	mcpConfig.ClientOptions = append([]trpcmcp.ClientOption(nil), mcpConfig.ClientOptions...)
	if base.Provider == nil {
		return nil, errors.New("polaris registry provider is required")
	}
	if _, wrapped := base.Provider.(*contractRegistrationProvider); wrapped {
		return nil, errors.New("polaris registry already has an MCP contract wrapper")
	}
	// Validate the request produced by this registry after it applies its snapshot.
	base.Provider = &contractRegistrationProvider{ProviderAPI: base.Provider, config: mcpConfig}
	return &contractRegistry{base: base, ctx: ctx, config: mcpConfig, localEndpoint: localURL.String()}, nil
}

func (s *PreparedServer) validateRegistryConfig(cfg *polarisregistry.Config) error {
	if cfg.Namespace != s.Config.Namespace || cfg.ServiceName != s.Config.Service {
		return fmt.Errorf("MCP namespace and service must match registry %s/%s", cfg.Namespace, cfg.ServiceName)
	}
	if len(cfg.Endpoints) != 1 {
		return errors.New("MCP contract reporting requires one static registry endpoint from PrepareRegistryConfig")
	}
	endpoint := cfg.Endpoints[0]
	expected, err := s.RegistrationEndpoint()
	if err != nil {
		return err
	}
	if endpoint.Address != expected.Address || endpoint.Protocol != expected.Protocol ||
		endpoint.Version != expected.Version || (cfg.Version != "" && cfg.Version != expected.Version) {
		return errors.New("MCP registry endpoint address, transport and version must match the prepared server")
	}
	if err := s.Config.ValidateServer(endpoint.Metadata); err != nil {
		return fmt.Errorf("MCP registry endpoint metadata: %w", err)
	}
	return nil
}

func contractReportingEnabled(sdk api.SDKContext) bool {
	if sdk == nil {
		return false
	}
	cfg := sdk.GetConfig()
	return cfg != nil && cfg.GetProvider().IsReportServiceContractEnable()
}

// contractRegistrationProvider checks the final request, after the naming
// registry has applied its dynamic snapshot. The registry serializes Register
// and Deregister, and only those operations access rejected.
type contractRegistrationProvider struct {
	api.ProviderAPI
	config   Config
	rejected *api.InstanceRegisterRequest
}

func (p *contractRegistrationProvider) Register(req *api.InstanceRegisterRequest) (*model.InstanceRegisterResponse, error) {
	if err := p.validate(req); err != nil {
		if req.InstanceId != "" {
			p.rejected = req
		}
		return nil, err
	}
	return p.ProviderAPI.Register(req)
}

func (p *contractRegistrationProvider) Deregister(req *api.InstanceDeRegisterRequest) error {
	// The naming registry cleans up failed registrations with an explicit ID.
	// If validation stopped the request here, that ID could still belong to an
	// existing instance. Suppress only the cleanup for this rejected request.
	if rejected := p.rejected; rejected != nil && rejected.InstanceId == req.InstanceID &&
		rejected.Namespace == req.Namespace && rejected.Service == req.Service &&
		rejected.Host == req.Host && rejected.Port == req.Port {
		p.rejected = nil
		return nil
	}
	return p.ProviderAPI.Deregister(req)
}

func (p *contractRegistrationProvider) validate(req *api.InstanceRegisterRequest) error {
	cfg := p.config
	if req.Namespace != cfg.Namespace || req.Service != cfg.Service ||
		canonicalHost(req.Host) != canonicalHost(cfg.Host) || req.Port != cfg.Port ||
		req.Protocol == nil || *req.Protocol != string(cfg.Transport) ||
		req.Version == nil || *req.Version != cfg.ServerVersion {
		return errors.New("MCP registration request does not match the prepared namespace, service, address, transport or version")
	}
	if err := cfg.ValidateServer(req.Metadata); err != nil {
		return fmt.Errorf("MCP registration request metadata: %w", err)
	}
	return nil
}

type contractRegistry struct {
	base          *polarisregistry.Registry
	ctx           context.Context
	config        Config
	localEndpoint string
	mu            sync.Mutex
}

func (r *contractRegistry) Register(service string, options ...trpcregistry.Option) error {
	if service != r.config.Service {
		return fmt.Errorf("MCP contract registry for %q cannot register %q", r.config.Service, service)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	sdk := r.base.SDKContext()
	reportEnabled := contractReportingEnabled(sdk)
	// The catalog client is created by NewClient. The registry's ProviderAPI
	// only handles Polaris registration and contract writes.
	supportsRawTools := sdkSupportsRawTools()
	if reportEnabled && !supportsRawTools && r.config.ContractReportPolicy != ContractReportWarn {
		return fmt.Errorf("report MCP Service Contract %s/%s: %w", r.config.Namespace, service, errRawToolsUnsupported)
	}
	if err := r.base.Register(service, options...); err != nil {
		return err
	}
	if !reportEnabled {
		return nil
	}
	var logContext *polarislog.ContextLogger
	if values := sdk.GetValueContext(); values != nil {
		logContext = values.GetContextLogger()
	}
	logger := logContext.GetBaseLogger()
	if !supportsRawTools {
		logger.Warnf("report MCP Service Contract %s/%s: %v", r.config.Namespace, service, errRawToolsUnsupported)
		return nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, r.config.Timeout)
	defer cancel()
	if err := r.report(ctx, logger); err != nil {
		reportErr := fmt.Errorf("report MCP Service Contract %s/%s: %w", r.config.Namespace, service, err)
		if r.config.ContractReportPolicy == ContractReportWarn {
			logger.Warnf("%v", reportErr)
			return nil
		}
		if cleanupErr := r.base.Deregister(service); cleanupErr != nil {
			return errors.Join(reportErr, fmt.Errorf("roll back MCP registration: %w", cleanupErr))
		}
		return reportErr
	}
	return nil
}

func (r *contractRegistry) Deregister(service string) error {
	if service != r.config.Service {
		return fmt.Errorf("MCP contract registry for %q cannot deregister %q", r.config.Service, service)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.base.Deregister(service)
}

func (r *contractRegistry) report(ctx context.Context, logger polarislog.Logger) error {
	connector, err := NewClient(ctx, r.config, r.localEndpoint)
	if err != nil {
		return err
	}
	defer closeNetworkClient(ctx, connector, r.config, logger)
	contract, err := collectContract(ctx, connector, r.config, true)
	if err != nil {
		return err
	}
	if len(contract.ServiceFeatures) == 0 {
		logger.Infof("MCP Service Contract %s/%s skipped: empty_features", r.config.Namespace, r.config.Service)
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return context.DeadlineExceeded
	}
	contract.SetTimeout(remaining)
	contract.SetRetryCount(0)
	if _, err := ReportContract(ctx, r.base.Provider, contract); err != nil {
		return err
	}
	logger.Infof("MCP Service Contract %s/%s reported: digest=%s features=%d",
		r.config.Namespace, r.config.Service, contract.ContentDigest, len(contract.ServiceFeatures))
	return nil
}
