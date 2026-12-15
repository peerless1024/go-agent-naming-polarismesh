//go:build integration && polaris_agent_discovery

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package a2a_test

import (
	"testing"

	"github.com/polarismesh/polaris-go/api"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
)

func newIntegrationAgentCatalog(
	*testing.T, *harness.Config, api.SDKContext,
) adapteragent.AgentCatalog {
	// A nil catalog lets the Runtime use its build-tagged polaris-go adapter.
	return nil
}
