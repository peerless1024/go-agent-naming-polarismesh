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
)

var _ adapteragent.AgentCatalog

func main() {
	config := adapterconfig.DefaultConfig()
	fmt.Printf("tool=%s autoDiscovery.enabled=%t\n",
		adapteragent.DiscoverAgentsToolName, config.AutoDiscovery.Enabled)
}
