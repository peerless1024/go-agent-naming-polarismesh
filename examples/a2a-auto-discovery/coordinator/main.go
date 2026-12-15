//go:build polaris_agent_discovery

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main runs a coordinator that searches and invokes Polaris A2A Agents.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	frameworkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	var (
		server      = flag.String("server", os.Getenv("POLARIS_SERVER"), "Polaris host")
		polarisPort = flag.Int("polaris-port", 8091, "Polaris Discovery gRPC port")
		namespace   = flag.String("namespace", "go-agent-naming-examples", "Polaris namespace")
		service     = flag.String("service", "trpc.polaris.examples.coordinator", "Coordinator service name")
		token       = flag.String("token", os.Getenv("POLARIS_TOKEN"), "Polaris discovery token")
		modelName   = flag.String("model", envOrDefault("MODEL_NAME", "deepseek-chat"), "Model name")
		query       = flag.String("query", "Find an Agent that can answer the user's task", "Coordinator task")
		timeout     = flag.Duration("timeout", 30*time.Second, "Polaris request timeout")
	)
	flag.Parse()
	if *server == "" {
		return fmt.Errorf("--server or POLARIS_SERVER is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	polarisCfg := polarisconfig.NewDefaultConfiguration(
		[]string{net.JoinHostPort(*server, fmt.Sprint(*polarisPort))})
	if *token != "" {
		polarisCfg.GetGlobal().GetServerConnector().SetToken(*token)
	}
	polarisCfg.GetGlobal().GetAPI().SetTimeout(*timeout)
	sdkContext, err := api.InitContextByConfig(polarisCfg)
	if err != nil {
		return fmt.Errorf("create Polaris SDK context: %w", err)
	}
	defer sdkContext.Destroy()

	cfg := adapterconfig.DefaultConfig()
	cfg.Namespace = *namespace
	cfg.ServiceName = *service
	cfg.AgentName = *service
	cfg.PolarisToken = *token
	cfg.PolarisRequestTimeout = *timeout
	cfg.AutoDiscovery.Enabled = true
	runtime, err := adapteragent.New(
		adapteragent.WithConfig(cfg),
		adapteragent.WithSDKContext(sdkContext),
	)
	if err != nil {
		return fmt.Errorf("create Runtime: %w", err)
	}
	defer func() { _ = runtime.Close(context.Background()) }()
	if err := runtime.Prepare(ctx); err != nil {
		return fmt.Errorf("prepare Runtime: %w", err)
	}
	discovery, err := runtime.NewAutoDiscovery()
	if err != nil {
		return fmt.Errorf("create Agent discovery: %w", err)
	}

	coordinator := llmagent.New(
		*service,
		llmagent.WithModel(openai.New(*modelName)),
		llmagent.WithInstruction(
			"When another Agent is needed, use a service-name keyword such as refund or order "+
				"in discover_agents. Invoke only a candidate_id from the latest results. "+
				"If discovery returned a fallback, use its status and text."),
		llmagent.WithAgentCallbacks(frameworkagent.NewCallbacks().RegisterBeforeAgent(discovery.BeforeAgent)),
		llmagent.WithTools(discovery.Tools()),
		llmagent.WithToolFilter(discovery.ToolFilter()),
	)
	agentRunner := runner.NewRunner(*service, coordinator)
	defer func() { _ = agentRunner.Close() }()
	events, err := agentRunner.Run(ctx, "example-user", "example-session", model.NewUserMessage(*query))
	if err != nil {
		return fmt.Errorf("run coordinator: %w", err)
	}
	for event := range events {
		if event == nil || event.Response == nil {
			continue
		}
		if event.Error != nil {
			return fmt.Errorf("coordinator stopped: %s", event.Error.Message)
		}
		for _, choice := range event.Choices {
			if choice.Message.Content != "" {
				fmt.Println(choice.Message.Content)
			}
		}
	}
	return ctx.Err()
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
