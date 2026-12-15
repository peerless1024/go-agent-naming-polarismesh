/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main reports A2A Agent and MCP call monitoring data. It can replay a
// deterministic round of calls, or run a question-driven LLM Agent with MCP
// tools discovered through Polaris.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	polarisprom "github.com/polarismesh/polaris-go/plugin/metrics/prometheus"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/examples/internal/demo"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/calltrigger"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
	adapternaming "trpc.group/trpc-go/trpc-agent-naming-polarismesh/naming"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

const defaultQuestion = "What is the weather in Shenzhen? Also calculate 19 + 23 with the available tools."

type options struct {
	configPath, namespace, agentService, mcpService string
	triggerAddr, chatAddr                           string
	reportMode                                      string
	server                                          string
	polarisPort, consolePort, metricsPort           int
	pushgatewayAddress                              string
	apiKey, baseURL, model                          string
	question                                        string
	interactive                                     bool
	stream                                          bool
	host                                            string
	port, registrationPort                          int
	version                                         string
	timeout                                         time.Duration
}

func main() {
	var opts options
	flag.StringVar(&opts.configPath, "config", "", "Polaris SDK YAML configuration; overrides -mode when set")
	flag.StringVar(&opts.namespace, "namespace", "go-agent-naming-examples", "Polaris namespace")
	flag.StringVar(&opts.agentService, "agent-service", "trpc.polaris.examples.monitoring.agent", "Target A2A service")
	flag.StringVar(&opts.mcpService, "mcp-service", "trpc.polaris.examples.monitoring.mcp", "Target MCP service")
	flag.StringVar(&opts.triggerAddr, "trigger-addr", "",
		"Loopback address for POST /trigger that replays one round of calls, for example 127.0.0.1:18080")
	flag.DurationVar(&opts.timeout, "timeout", 15*time.Second, "Call and discovery timeout")

	flag.StringVar(&opts.reportMode, "mode", "pull", "Monitoring report mode: pull or push")
	flag.StringVar(&opts.server, "server", os.Getenv("POLARIS_SERVER"),
		"Polaris host or IP for the built-in SDK configuration")
	flag.IntVar(&opts.polarisPort, "polaris-port", envInt("POLARIS_GRPC_PORT", 8091),
		"Polaris Discovery gRPC port")
	flag.IntVar(&opts.consolePort, "console-port", envInt("POLARIS_HTTP_PORT", 8090),
		"Polaris Console HTTP port")
	flag.IntVar(&opts.metricsPort, "metrics-port", 28081, "Local Pull metrics port in pull mode")
	flag.StringVar(&opts.pushgatewayAddress, "pushgateway-address", os.Getenv("POLARIS_PUSHGATEWAY_ADDRESS"),
		"Pushgateway origin used by push mode")

	flag.StringVar(&opts.apiKey, "api-key", os.Getenv("OPENAI_API_KEY"),
		"LLM API key for question mode")
	flag.StringVar(&opts.baseURL, "base-url", os.Getenv("OPENAI_BASE_URL"),
		"OpenAI-compatible LLM base URL for question mode")
	flag.StringVar(&opts.model, "model", envOrDefault("MODEL_NAME", "deepseek-chat"),
		"LLM model name for question mode")
	flag.StringVar(&opts.question, "question", "",
		"Ask one question through the LLM Agent (enables question mode)")
	flag.BoolVar(&opts.interactive, "interactive", false,
		"Read questions from stdin in question mode")
	flag.StringVar(&opts.chatAddr, "chat-addr", "",
		"Loopback address for POST /chat in question mode, for example 127.0.0.1:18081")
	flag.BoolVar(&opts.stream, "stream", false, "Use A2A streaming calls for questions")
	flag.StringVar(&opts.host, "host", "",
		"Question-mode Agent listen and advertise host; defaults to the local IP that reaches Polaris")
	flag.IntVar(&opts.port, "port", 0, "Question-mode Agent listen port; 0 chooses a free port")
	flag.IntVar(&opts.registrationPort, "registration-port", 1,
		"Question-mode Agent Polaris registration port")
	flag.StringVar(&opts.version, "version", "v1.0.0", "Question-mode Agent instance version")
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
	for _, addr := range []string{opts.triggerAddr, opts.chatAddr} {
		if addr == "" {
			continue
		}
		if _, err := calltrigger.LoopbackHost(addr); err != nil {
			return err
		}
	}
	cfg, prom, err := loadSDKConfig(opts)
	if err != nil {
		return err
	}
	if err := validateReporter(prom); err != nil {
		return err
	}
	logPullTarget(prom)
	if isChatMode(opts) {
		return runChat(ctx, opts, cfg, prom)
	}
	return runDeterministic(ctx, opts, cfg, prom)
}

func runDeterministic(
	ctx context.Context,
	opts options,
	cfg polarisconfig.Configuration,
	prom *polarisprom.Config,
) error {
	sdk, err := api.InitContextByConfig(cfg)
	if err != nil {
		return fmt.Errorf("create Polaris SDK: %w", err)
	}
	defer sdk.Destroy()
	logPushContext(sdk, prom)

	consumer := api.NewConsumerAPIByContext(sdk)
	runner := calltrigger.NewRunner(func(ctx context.Context) error {
		return invoke(ctx, opts, consumer)
	})
	if _, err := runner.Replay(ctx); err != nil {
		return err
	}
	log.Printf("Calls completed; SDK remains running for collection. Press Ctrl+C to stop.")
	if opts.triggerAddr != "" {
		if err := calltrigger.Start(ctx, opts.triggerAddr, runner); err != nil {
			return err
		}
	}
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

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) int {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func intPointer(value int) *int {
	return &value
}

func floatPointer(value float64) *float64 {
	return &value
}
