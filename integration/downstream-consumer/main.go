/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package main

import (
	"fmt"

	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
)

var _ adapteragent.AgentCatalog
var _ = adaptermcp.DefaultConfig

func main() {
	config := adapterconfig.DefaultConfig()
	mcpConfig := adaptermcp.DefaultConfig()
	fmt.Printf("tool=%s autoDiscovery.enabled=%t\n",
		adapteragent.DiscoverAgentsToolName, config.AutoDiscovery.Enabled)
	fmt.Printf("mcp.protocolVersion=%s\n", mcpConfig.ProtocolVersion)
}
