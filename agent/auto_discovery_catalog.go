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
)

var errAgentDiscoveryUnsupported = errors.New("polaris Agent discovery API is unavailable")

// AgentCatalogService is one AI Agent service returned by the catalog.
type AgentCatalogService struct {
	Namespace string
	Name      string
	Metadata  map[string]string
}

// AgentCatalogResponse is one namespace-scoped Agent catalog snapshot.
type AgentCatalogResponse struct {
	Revision string
	Services []AgentCatalogService
}

// AgentCatalog queries the AI Agent services visible to one caller.
type AgentCatalog interface {
	DiscoverAgentServices(ctx context.Context, namespace string) (*AgentCatalogResponse, error)
}

// AgentCatalogFunc adapts a function to AgentCatalog.
type AgentCatalogFunc func(ctx context.Context, namespace string) (*AgentCatalogResponse, error)

// DiscoverAgentServices implements AgentCatalog.
func (f AgentCatalogFunc) DiscoverAgentServices(
	ctx context.Context, namespace string,
) (*AgentCatalogResponse, error) {
	if f == nil {
		return nil, errors.New("agent catalog func is nil")
	}
	return f(ctx, namespace)
}

func (r *Runtime) ensureAgentCatalog() (AgentCatalog, error) {
	r.stateMu.RLock()
	state := r.state
	catalog := r.agentCatalog
	r.stateMu.RUnlock()
	if state == runtimeStateClosed {
		return nil, ErrClosed
	}
	if state != runtimeStatePrepared {
		return nil, ErrNotPrepared
	}
	if catalog != nil {
		return catalog, nil
	}
	sdkContext, err := r.ensureSDKContext()
	if err != nil {
		return nil, err
	}
	created := newPolarisAgentCatalog(sdkContext)
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	if r.state == runtimeStateClosed {
		return nil, ErrClosed
	}
	if r.agentCatalog == nil {
		r.agentCatalog = created
	}
	return r.agentCatalog, nil
}
