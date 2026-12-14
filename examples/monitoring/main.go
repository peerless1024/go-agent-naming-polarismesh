/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main calls an A2A agent and two MCP tools with Polaris reporting enabled.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/examples/internal/demo"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
	adapternaming "trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

type options struct {
	configPath, namespace, agentService, mcpService string
	timeout                                         time.Duration
}

func main() {
	var opts options
	flag.StringVar(&opts.configPath, "config", "examples/monitoring/pull.yaml", "Polaris SDK configuration")
	flag.StringVar(&opts.namespace, "namespace", "go-agent-naming-examples", "Polaris namespace")
	flag.StringVar(&opts.agentService, "agent-service", "trpc.polaris.examples.monitoring.agent", "Target A2A service")
	flag.StringVar(&opts.mcpService, "mcp-service", "trpc.polaris.examples.monitoring.mcp", "Target MCP service")
	flag.DurationVar(&opts.timeout, "timeout", 15*time.Second, "Call and discovery timeout")
	flag.Parse()

	demo.ConfigureLogging(false)
	ctx, stop := demo.SignalContext()
	defer stop()
	if err := run(ctx, opts); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, opts options) error {
	cfg, err := polarisconfig.LoadConfigurationByFile(opts.configPath)
	if err != nil {
		return fmt.Errorf("load Polaris configuration: %w", err)
	}
	reporter := cfg.GetGlobal().GetStatReporter()
	prom, ok := reporter.GetPluginConfig(polarisprom.PluginName).(*polarisprom.Config)
	if !reporter.IsEnable() || !ok {
		return errors.New("enable global.statReporter with the prometheus plugin")
	}
	if prom.ReportVersion != 2 {
		return errors.New("set the prometheus reportVersion to 2")
	}
	switch prom.Type {
	case "pull":
		log.Printf("Pull v2: scrape http://%s:%s/metrics after the first %s collection interval; upstream_rq_timeout is total duration",
			prom.IP, prom.PortStr, prom.Interval)
	case "push":
		if prom.Address == "" {
			return errors.New("set POLARIS_PUSHGATEWAY_ADDRESS to the Pushgateway origin")
		}
	default:
		return fmt.Errorf("unsupported monitoring mode %q", prom.Type)
	}
	cfg.GetGlobal().GetAPI().SetTimeout(opts.timeout)
	cfg.GetConsumer().GetLocalCache().SetPersistEnable(false)
	sdk, err := api.InitContextByConfig(cfg)
	if err != nil {
		return fmt.Errorf("create Polaris SDK: %w", err)
	}
	defer sdk.Destroy()
	if prom.Type == "push" {
		log.Printf("Push v2: check MCP and Agent PUTs under /metrics/v2/job/polaris-client/callee_instance_type/{mcp,agent}; SDK context=%s",
			sdk.GetValueContext().GetClientId())
	}

	if err := invoke(ctx, opts, api.NewConsumerAPIByContext(sdk)); err != nil {
		return err
	}
	log.Printf("Calls completed; SDK remains running for collection. Press Ctrl+C to stop.")
	<-ctx.Done()
	return nil
}

func invoke(ctx context.Context, opts options, consumer api.ConsumerAPI) error {
	resolver := adapternaming.NewResolver(adapternaming.ResolverOptions{
		Namespace: opts.namespace, Service: opts.agentService, Timeout: opts.timeout, Lister: consumer,
	})
	defer func() { _ = resolver.Close() }()
	discover, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	remote, err := resolver.NewRemoteAgent(discover, "monitoring-example", demo.ClientFactory(opts.timeout, false))
	if err != nil {
		return fmt.Errorf("discover A2A service: %w", err)
	}
	cfg := adaptermcp.DefaultConfig()
	cfg.Namespace, cfg.Service = opts.namespace, opts.mcpService
	cfg.Timeout = opts.timeout
	cfg.ProtocolVersion = trpcmcp.ProtocolVersion_2025_03_26
	pool, err := adaptermcp.NewPool(adaptermcp.PoolConfig{
		Config: cfg, Consumer: consumer, Reporter: consumer,
	})
	if err != nil {
		return fmt.Errorf("create MCP pool: %w", err)
	}
	defer func() { _ = pool.Close() }()
	if _, err := pool.Refresh(discover); err != nil {
		return fmt.Errorf("discover MCP service: %w", err)
	}

	for _, streaming := range []bool{false, true} {
		callCtx, cancel := context.WithTimeout(ctx, opts.timeout)
		invocation := demo.Invocation("hello from the monitoring example")
		invocation.RunOptions.Stream = &streaming
		events, err := remote.Run(callCtx, invocation)
		if err == nil {
			var reply string
			reply, _, err = demo.Collect(callCtx, events)
			if err == nil {
				log.Printf("A2A streaming=%t: %s", streaming, reply)
			}
		}
		cancel()
		if err != nil {
			return fmt.Errorf("invoke A2A streaming=%t: %w", streaming, err)
		}
	}
	for _, tool := range []trpcmcp.CallToolParams{
		{Name: "get_weather", Arguments: map[string]any{"city": "Shenzhen"}},
		{Name: "add", Arguments: map[string]any{"a": 19, "b": 23}},
	} {
		result, err := pool.CallTool(ctx, &trpcmcp.CallToolRequest{Params: tool})
		if err != nil {
			return fmt.Errorf("call MCP tool %q: %w", tool.Name, err)
		}
		if result == nil || result.IsError {
			return fmt.Errorf("MCP tool %q returned an unsuccessful result", tool.Name)
		}
		log.Printf("MCP tool %s: OK", tool.Name)
	}
	return nil
}
