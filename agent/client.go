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

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
)

// NewRemoteAgent discovers one A2A Agent for the runtime service.
func (r *Runtime) NewRemoteAgent(
	ctx context.Context,
	callerKey string,
	factories ...naming.RemoteAgentOptionsFactory,
) (agent.Agent, error) {
	resolver, err := r.Resolver()
	if err != nil {
		return nil, err
	}
	return resolver.NewRemoteAgent(ctx, callerKey, factories...)
}

// NewRemoteAgentWithBinding discovers one A2A Agent and selects an interface by
// protocol binding.
func (r *Runtime) NewRemoteAgentWithBinding(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
	factories ...naming.RemoteAgentOptionsFactory,
) (agent.Agent, error) {
	resolver, err := r.Resolver()
	if err != nil {
		return nil, err
	}
	return resolver.NewRemoteAgentWithBinding(ctx, callerKey, protocolBinding, factories...)
}

// NewRemoteAgentWithBindingAndProtocolOptions discovers one A2A Agent and uses
// the option factories matching the selected interface protocol version.
func (r *Runtime) NewRemoteAgentWithBindingAndProtocolOptions(
	ctx context.Context,
	callerKey string,
	protocolBinding string,
	options naming.RemoteAgentProtocolOptions,
) (agent.Agent, error) {
	resolver, err := r.Resolver()
	if err != nil {
		return nil, err
	}
	return resolver.NewRemoteAgentWithBindingAndProtocolOptions(
		ctx, callerKey, protocolBinding, options,
	)
}
