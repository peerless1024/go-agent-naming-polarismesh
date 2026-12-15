/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main drives the mixed monitoring scenario through the real A2A
// resolver and MCP pool. Expected HTTP and tool failures are part of the
// scenario and must still produce call metrics.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/calltrigger"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
	adapternaming "trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

var (
	configPath   string
	namespace    string
	agentService string
	mcpService   string
	triggerAddr  string
	timeout      time.Duration
)

func main() {
	initFlags()
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if triggerAddr != "" {
		if _, err := calltrigger.LoopbackHost(triggerAddr); err != nil {
			return err
		}
	}
	cfg, err := polarisconfig.LoadConfigurationByFile(configPath)
	if err != nil {
		return fmt.Errorf("load Polaris configuration: %w", err)
	}
	cfg.GetGlobal().GetAPI().SetTimeout(timeout)
	cfg.GetConsumer().GetLocalCache().SetPersistEnable(false)
	sdk, err := api.InitContextByConfig(cfg)
	if err != nil {
		return fmt.Errorf("create Polaris SDK: %w", err)
	}
	defer sdk.Destroy()

	consumer := api.NewConsumerAPIByContext(sdk)
	runner := calltrigger.NewRunner(func(ctx context.Context) error {
		return invokeRound(ctx, consumer)
	})
	if _, err := runner.Replay(ctx); err != nil {
		return err
	}
	log.Printf("Calls completed; SDK remains running for collection. Press Ctrl+C to stop.")
	if triggerAddr != "" {
		if err := calltrigger.Start(ctx, triggerAddr, runner); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return nil
}

// invokeRound discovers both services and runs one mixed scenario round on the
// shared Polaris SDK context.
func invokeRound(ctx context.Context, consumer api.ConsumerAPI) error {
	resolver := adapternaming.NewResolver(adapternaming.ResolverOptions{
		Namespace: namespace,
		Service:   agentService,
		Timeout:   timeout,
		Lister:    consumer,
	})
	defer func() { _ = resolver.Close() }()
	discover, cancel := context.WithTimeout(ctx, timeout)
	remote, err := resolver.NewRemoteAgent(
		discover,
		"monitoring-scenario",
		harness.ClientFactory(timeout, false),
	)
	cancel()
	if err != nil {
		return fmt.Errorf("discover A2A service: %w", err)
	}

	mcpConfig := adaptermcp.DefaultConfig()
	mcpConfig.Namespace = namespace
	mcpConfig.Service = mcpService
	mcpConfig.ProtocolVersion = trpcmcp.ProtocolVersion_2025_03_26
	mcpConfig.Timeout = timeout
	pool, err := adaptermcp.NewPool(adaptermcp.PoolConfig{
		Config:   mcpConfig,
		Consumer: consumer,
		Reporter: consumer,
	})
	if err != nil {
		return fmt.Errorf("create MCP pool: %w", err)
	}
	defer func() { _ = pool.Close() }()
	refresh, cancel := context.WithTimeout(ctx, timeout)
	_, err = pool.Refresh(refresh)
	cancel()
	if err != nil {
		return fmt.Errorf("discover MCP service: %w", err)
	}

	if err := runAgentCalls(ctx, remote); err != nil {
		return err
	}
	if err := runMCPCalls(ctx, pool); err != nil {
		return err
	}
	return nil
}

func runAgentCalls(ctx context.Context, remote agent.Agent) error {
	for _, message := range []string{"fast", "slow"} {
		reply, err := invokeAgent(ctx, remote, false, message)
		if err != nil {
			return fmt.Errorf("invoke Agent %q: %w", message, err)
		}
		if reply != "scenario reply" {
			return fmt.Errorf("unexpected Agent reply for %q: %q", message, reply)
		}
	}
	reply, err := invokeAgent(ctx, remote, true, "fast")
	if err != nil {
		return fmt.Errorf("invoke streaming Agent: %w", err)
	}
	if reply != "scenario reply" {
		return fmt.Errorf("unexpected streaming Agent reply: %q", reply)
	}
	for _, test := range []struct {
		message string
		status  string
	}{
		{message: "forbidden", status: "403"},
		{message: "unavailable", status: "503"},
	} {
		_, err := invokeAgent(ctx, remote, false, test.message)
		if err == nil || !strings.Contains(err.Error(), test.status) {
			return fmt.Errorf("agent %q error = %v, want HTTP %s", test.message, err, test.status)
		}
		log.Printf("expected Agent failure: message=%s error=%v", test.message, err)
	}
	return nil
}

func runMCPCalls(ctx context.Context, pool *adaptermcp.Pool) error {
	for _, status := range []string{"", "slow"} {
		result, err := callTool(ctx, pool, "search", status)
		if err != nil {
			return fmt.Errorf("call MCP search status %q: %w", status, err)
		}
		if result == nil || result.IsError {
			return fmt.Errorf("MCP search status %q returned an unsuccessful result", status)
		}
	}
	for _, status := range []string{"forbidden", "unavailable"} {
		_, err := callTool(ctx, pool, "search", status)
		if err == nil {
			return fmt.Errorf("MCP search status %q unexpectedly succeeded", status)
		}
		log.Printf("expected MCP failure: tool=search status=%s error=%v", status, err)
	}
	result, err := callTool(ctx, pool, "lookup", "tool-error")
	if err != nil {
		return fmt.Errorf("call MCP lookup tool-error: %w", err)
	}
	if result == nil || !result.IsError {
		return fmt.Errorf("MCP lookup tool-error did not return an error result")
	}
	log.Printf("expected MCP tool error: tool=lookup status=tool-error")
	return nil
}

func invokeAgent(
	ctx context.Context,
	remote agent.Agent,
	streaming bool,
	message string,
) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	invocation := harness.Invocation(message)
	invocation.RunOptions.Stream = &streaming
	events, err := remote.Run(callCtx, invocation)
	if err != nil {
		return "", err
	}
	reply, _, err := harness.Collect(callCtx, events)
	return reply, err
}

func callTool(
	ctx context.Context,
	pool *adaptermcp.Pool,
	toolName, status string,
) (*trpcmcp.CallToolResult, error) {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return pool.CallTool(callCtx, &trpcmcp.CallToolRequest{
		Params: trpcmcp.CallToolParams{
			Name: toolName,
			Arguments: map[string]any{
				"status": status,
			},
		},
	})
}

func initFlags() {
	flag.StringVar(&configPath, "config", "examples/monitoring/pull.yaml", "Polaris SDK configuration")
	flag.StringVar(&namespace, "namespace", "go-agent-naming-examples", "Polaris namespace")
	flag.StringVar(&agentService, "agent-service", "", "Target A2A service")
	flag.StringVar(&mcpService, "mcp-service", "", "Target MCP service")
	flag.StringVar(&triggerAddr, "trigger-addr", "",
		"Loopback address for POST /trigger that replays one round of calls, for example 127.0.0.1:18080")
	flag.DurationVar(&timeout, "timeout", 15*time.Second, "Call and discovery timeout")
}
