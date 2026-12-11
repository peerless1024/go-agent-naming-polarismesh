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

	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
)

const (
	// ChainIDHeader carries the stable identifier of one delegation chain.
	ChainIDHeader = agentchain.HeaderChainID
	// ChainHopCountHeader carries the number of remote Agent calls already made.
	ChainHopCountHeader = agentchain.HeaderHopCount
	// ChainMaxHopsHeader carries the most restrictive hop limit seen so far.
	ChainMaxHopsHeader = agentchain.HeaderMaxHops
	// MaxChainHops is the largest hop limit accepted by the adapter.
	MaxChainHops = agentchain.MaxHops
)

// ChainContext describes one trusted A2A Agent delegation chain.
type ChainContext = agentchain.Context

// WithChainContext returns a context carrying one delegation chain.
func WithChainContext(ctx context.Context, chain ChainContext) context.Context {
	return agentchain.WithContext(ctx, chain)
}

// ChainContextFromContext returns the delegation chain carried by ctx.
func ChainContextFromContext(ctx context.Context) (ChainContext, bool) {
	return agentchain.FromContext(ctx)
}

// ChainHeaders returns the HTTP headers that propagate one delegation chain.
func ChainHeaders(chain ChainContext) map[string]string {
	return agentchain.Headers(chain)
}
