//go:build !polaris_agent_discovery

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main explains how to build the Agent discovery coordinator.
package main

import "fmt"

func main() {
	fmt.Println("build with -tags=polaris_agent_discovery and a polaris-go version that exposes Agent discovery")
}
