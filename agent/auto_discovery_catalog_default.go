//go:build !polaris_agent_discovery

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
	"fmt"

	"github.com/polarismesh/polaris-go/api"
)

type unavailableAgentCatalog struct{}

type catalogTokenKey struct{}

func withCatalogToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, catalogTokenKey{}, token)
}

func catalogToken(ctx context.Context) (string, bool) {
	token, ok := ctx.Value(catalogTokenKey{}).(string)
	return token, ok
}

var _ AgentCatalog = unavailableAgentCatalog{}

func newPolarisAgentCatalog(api.SDKContext) AgentCatalog {
	return unavailableAgentCatalog{}
}

func isAgentDiscoveryUnsupportedSDKError(error) bool {
	return false
}

func (unavailableAgentCatalog) DiscoverAgentServices(
	context.Context, string,
) (*AgentCatalogResponse, error) {
	return nil, fmt.Errorf(
		"%w: build with -tags=polaris_agent_discovery and a polaris-go version that exposes Agent discovery",
		errAgentDiscoveryUnsupported,
	)
}
