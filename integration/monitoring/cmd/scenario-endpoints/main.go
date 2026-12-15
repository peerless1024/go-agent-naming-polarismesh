/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package main runs scenario-aware Agent and MCP endpoints registered in
// Polaris. The endpoints keep the real adapter registration and call paths
// while injecting deterministic HTTP failures and response delays.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	"trpc.group/trpc-go/trpc-a2a-go/v2/taskmanager"
	"trpc.group/trpc-go/trpc-a2a-go/v2/taskmanager/stateless"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	a2aserver "trpc.group/trpc-go/trpc-agent-go/server/a2a/v1"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	adapterconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/localip"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
	trpcregistry "trpc.group/trpc-go/trpc-go/naming/registry"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
	polarisregistry "trpc.group/trpc-go/trpc-naming-polarismesh/registry"
)

const (
	fastDelay  = 20 * time.Millisecond
	slowDelay  = 120 * time.Millisecond
	errorDelay = 40 * time.Millisecond
)

var (
	server           string
	polarisPort      int
	namespace        string
	agentService     string
	mcpService       string
	mcpVersion       string
	host             string
	registrationPort int
	timeout          time.Duration
	debug            bool
)

func main() {
	initFlags()
	flag.Parse()
	if server == "" {
		log.Fatal("--server or POLARIS_SERVER is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	if host == "" {
		resolved, err := localip.LocalHost(net.JoinHostPort(server, fmt.Sprint(polarisPort)), timeout)
		if err != nil {
			return fmt.Errorf("detect local host: %w", err)
		}
		host = resolved
	}
	sdk, err := newSDK()
	if err != nil {
		return err
	}
	defer sdk.Destroy()

	agentServer, agentRegistry, agentEndpoint, err := startAgent(ctx, sdk)
	if err != nil {
		return err
	}
	defer func() { _ = agentRegistry.Deregister(agentService) }()
	defer shutdownServer(agentServer)

	mcpServer, mcpRegistry, mcpEndpoint, err := startMCP(ctx, sdk)
	if err != nil {
		return err
	}
	defer func() { _ = mcpRegistry.Deregister(mcpService) }()
	defer shutdownServer(mcpServer)

	log.Printf("scenario endpoints ready: agent=%s mcp=%s", agentEndpoint, mcpEndpoint)
	<-ctx.Done()
	return nil
}

func newSDK() (api.SDKContext, error) {
	cfg := polarisconfig.NewDefaultConfiguration(
		[]string{net.JoinHostPort(server, fmt.Sprint(polarisPort))},
	)
	cfg.GetGlobal().GetAPI().SetTimeout(timeout)
	cfg.GetGlobal().GetAPI().SetMaxRetryTimes(0)
	cfg.GetGlobal().GetAdmin().SetPort(0)
	cfg.GetGlobal().GetStatReporter().SetEnable(false)
	cfg.GetConsumer().GetLocalCache().SetPersistEnable(false)
	cfg.GetProvider().SetReportServiceContractEnable(true)
	if token := os.Getenv("POLARIS_TOKEN"); token != "" {
		cfg.GetGlobal().GetServerConnector().SetToken(token)
	}
	if debug {
		if err := api.SetLoggersLevel(api.DebugLog); err != nil {
			log.Printf("[WARN] enable Polaris debug logs: %v", err)
		}
	}
	return api.InitContextByConfig(cfg)
}

func startAgent(
	ctx context.Context,
	sdk api.SDKContext,
) (*http.Server, trpcregistry.Registry, string, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return nil, nil, "", fmt.Errorf("listen Agent: %w", err)
	}
	actualPort := listener.Addr().(*net.TCPAddr).Port

	cfg := adapterconfig.DefaultConfig()
	cfg.Namespace = namespace
	cfg.ServiceName = agentService
	cfg.AgentName = agentService
	cfg.AgentVersion = "v1.0.0"
	cfg.AdvertiseHost = host
	cfg.AdvertisePort = actualPort
	cfg.RegistrationPort = registrationPort
	cfg.A2APath = "/a2a"
	cfg.Streaming = true
	cfg.PolarisRequestTimeout = timeout

	runtime, err := adapteragent.New(
		adapteragent.WithConfig(cfg),
		adapteragent.WithSDKContext(sdk),
	)
	if err != nil {
		_ = listener.Close()
		return nil, nil, "", fmt.Errorf("create Agent Runtime: %w", err)
	}
	if err := runtime.Prepare(ctx); err != nil {
		_ = runtime.Close(context.Background())
		_ = listener.Close()
		return nil, nil, "", fmt.Errorf("prepare Agent Runtime: %w", err)
	}

	localRunner := runner.NewRunner(agentService, &scenarioAgent{name: agentService})
	var manager *stateless.TaskManager
	a2a, err := runtime.NewA2AServer(localRunner,
		a2aserver.WithTaskManagerBuilder(
			func(processor taskmanager.MessageProcessor) (taskmanager.TaskManager, error) {
				var buildErr error
				manager, buildErr = stateless.NewTaskManager(processor)
				return manager, buildErr
			},
		),
	)
	if err != nil {
		_ = localRunner.Close()
		_ = runtime.Close(context.Background())
		_ = listener.Close()
		return nil, nil, "", fmt.Errorf("create A2A server: %w", err)
	}
	if manager == nil {
		_ = localRunner.Close()
		_ = runtime.Close(context.Background())
		_ = listener.Close()
		return nil, nil, "", errors.New("A2A TaskManager was not created")
	}

	httpServer := &http.Server{
		Handler:           scenarioAgentHandler(a2a.Handler()),
		ReadHeaderTimeout: 5 * time.Second,
	}
	httpServer.RegisterOnShutdown(func() {
		_ = manager.Close()
		_ = localRunner.Close()
		_ = runtime.Close(context.Background())
	})
	go func() { _ = httpServer.Serve(listener) }()

	snapshot, err := runtime.RegistrationSnapshot()
	if err != nil {
		shutdownServer(httpServer)
		_ = manager.Close()
		_ = localRunner.Close()
		_ = runtime.Close(context.Background())
		return nil, nil, "", fmt.Errorf("read Agent registration snapshot: %w", err)
	}
	registry, err := polarisregistry.NewRegistry(
		api.NewProviderAPIByContext(sdk),
		&polarisregistry.Config{
			Namespace:      namespace,
			ServiceName:    agentService,
			Version:        "v1.0.0",
			EnableRegister: true,
			HeartBeat:      1,
			TTL:            2,
			ServiceToken:   os.Getenv("POLARIS_SERVICE_TOKEN"),
		},
	)
	if err != nil {
		shutdownServer(httpServer)
		_ = manager.Close()
		_ = localRunner.Close()
		_ = runtime.Close(context.Background())
		return nil, nil, "", fmt.Errorf("create Agent registry: %w", err)
	}
	if err := registry.Register(
		agentService,
		trpcregistry.WithAddress(net.JoinHostPort(host, fmt.Sprint(snapshot.RegistrationPort))),
	); err != nil {
		shutdownServer(httpServer)
		_ = manager.Close()
		_ = localRunner.Close()
		_ = runtime.Close(context.Background())
		return nil, nil, "", fmt.Errorf("register Agent: %w", err)
	}

	endpoint := (&url.URL{
		Scheme: "http",
		Host:   listener.Addr().String(),
		Path:   cfg.A2APath,
	}).String()
	return httpServer, registry, endpoint, nil
}

func startMCP(
	ctx context.Context,
	sdk api.SDKContext,
) (*http.Server, trpcregistry.Registry, string, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return nil, nil, "", fmt.Errorf("listen MCP: %w", err)
	}
	actualPort := listener.Addr().(*net.TCPAddr).Port

	cfg := adaptermcp.DefaultConfig()
	cfg.Namespace = namespace
	cfg.Service = mcpService
	cfg.ServerName = mcpService
	cfg.ServerVersion = mcpVersion
	cfg.ProtocolVersion = trpcmcp.ProtocolVersion_2025_03_26
	cfg.Transport = adaptermcp.TransportStreamableHTTP
	cfg.Scheme = "http"
	cfg.Host = host
	cfg.Port = actualPort
	cfg.EndpointPath = adaptermcp.DefaultStreamableHTTPPath
	cfg.Timeout = timeout
	cfg.ContractReportPolicy = adaptermcp.ContractReportFailFast
	prepared, err := adaptermcp.PrepareServer(ctx, cfg)
	if err != nil {
		_ = listener.Close()
		return nil, nil, "", fmt.Errorf("prepare MCP server: %w", err)
	}

	mcpServer := newMCPServer()
	httpServer := &http.Server{
		Handler:           scenarioMCPHandler(mcpServer.Handler()),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = httpServer.Serve(listener) }()

	registryConfig, err := adaptermcp.PrepareRegistryConfig(polarisregistry.Config{
		Namespace:      namespace,
		ServiceName:    mcpService,
		EnableRegister: true,
		HeartBeat:      1,
		TTL:            2,
		ServiceToken:   os.Getenv("POLARIS_SERVICE_TOKEN"),
	}, cfg)
	if err != nil {
		shutdownServer(httpServer)
		return nil, nil, "", fmt.Errorf("prepare MCP registry config: %w", err)
	}
	base, err := polarisregistry.NewRegistry(api.NewProviderAPIByContext(sdk), registryConfig)
	if err != nil {
		shutdownServer(httpServer)
		return nil, nil, "", fmt.Errorf("create MCP registry: %w", err)
	}
	registry, err := prepared.WrapRegistry(ctx, base, (&url.URL{
		Scheme: "http",
		Host:   listener.Addr().String(),
		Path:   cfg.EndpointPath,
	}).String())
	if err != nil {
		shutdownServer(httpServer)
		return nil, nil, "", fmt.Errorf("wrap MCP registry: %w", err)
	}
	if err := registry.Register(mcpService); err != nil {
		shutdownServer(httpServer)
		return nil, nil, "", fmt.Errorf("register MCP server: %w", err)
	}
	return httpServer, registry, prepared.Endpoint, nil
}

func newMCPServer() *trpcmcp.Server {
	server := trpcmcp.NewServer(
		mcpService,
		mcpVersion,
		trpcmcp.WithServerPath(adaptermcp.DefaultStreamableHTTPPath),
		trpcmcp.WithStatelessMode(true),
	)
	for _, name := range []string{"search", "lookup"} {
		toolName := name
		server.RegisterTool(
			trpcmcp.NewTool(
				toolName,
				trpcmcp.WithDescription("Scenario MCP tool"),
				trpcmcp.WithInputStruct[scenarioInput](),
			),
			func(_ context.Context, request *trpcmcp.CallToolRequest) (*trpcmcp.CallToolResult, error) {
				status, _ := request.Params.Arguments["status"].(string)
				if status == "tool-error" {
					return trpcmcp.NewErrorResult("tool failed"), nil
				}
				return trpcmcp.NewTextResult(toolName), nil
			},
		)
	}
	return server
}

type scenarioInput struct {
	Status string `json:"status,omitempty" description:"Scenario status"`
}

type scenarioAgent struct {
	name string
}

func (a *scenarioAgent) Info() agent.Info {
	return agent.Info{Name: a.name, Description: "Deterministic monitoring scenario Agent"}
}

func (*scenarioAgent) Tools() []tool.Tool { return nil }

func (*scenarioAgent) SubAgents() []agent.Agent { return nil }

func (*scenarioAgent) FindSubAgent(string) agent.Agent { return nil }

func (a *scenarioAgent) Run(
	ctx context.Context,
	invocation *agent.Invocation,
) (<-chan *event.Event, error) {
	if invocation == nil {
		return nil, errors.New("invocation is required")
	}
	out := make(chan *event.Event, 2)
	go func() {
		defer close(out)
		emit := func(response *model.Response) bool {
			select {
			case out <- event.NewResponseEvent(invocation.InvocationID, a.name, response):
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !emit(&model.Response{
			ID:   invocation.InvocationID,
			Done: true,
			Choices: []model.Choice{{
				Message: model.NewAssistantMessage("scenario reply"),
			}},
		}) {
			return
		}
		emit(&model.Response{Object: model.ObjectTypeRunnerCompletion, Done: true})
	}()
	return out, nil
}

func scenarioAgentHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, err := readAndRestoreBody(request)
		if err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		text := string(body)
		switch {
		case strings.Contains(text, "forbidden"):
			time.Sleep(errorDelay)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		case strings.Contains(text, "unavailable"):
			time.Sleep(errorDelay)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if strings.Contains(text, "slow") {
			time.Sleep(slowDelay)
		} else {
			time.Sleep(fastDelay)
		}
		next.ServeHTTP(w, request)
	})
}

func scenarioMCPHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, err := readAndRestoreBody(request)
		if err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		var envelope struct {
			Method string                 `json:"method"`
			Params trpcmcp.CallToolParams `json:"params"`
		}
		if json.Unmarshal(body, &envelope) == nil && envelope.Method == trpcmcp.MethodToolsCall {
			status, _ := envelope.Params.Arguments["status"].(string)
			switch status {
			case "forbidden":
				time.Sleep(errorDelay)
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			case "unavailable":
				time.Sleep(errorDelay)
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			case "slow":
				time.Sleep(slowDelay)
			case "tool-error":
				time.Sleep(errorDelay)
			default:
				time.Sleep(fastDelay)
			}
		}
		next.ServeHTTP(w, request)
	})
}

func readAndRestoreBody(request *http.Request) ([]byte, error) {
	if request.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	_ = request.Body.Close()
	request.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

func shutdownServer(server *http.Server) {
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
}

func initFlags() {
	flag.StringVar(&server, "server", os.Getenv("POLARIS_SERVER"), "Polaris host")
	flag.IntVar(&polarisPort, "polaris-port", 8091, "Polaris Discovery gRPC port")
	flag.StringVar(&namespace, "namespace", "go-agent-naming-examples", "Polaris namespace")
	flag.StringVar(&agentService, "agent-service", "", "Agent service name")
	flag.StringVar(&mcpService, "mcp-service", "", "MCP service name")
	flag.StringVar(&mcpVersion, "mcp-version", "1.0.0", "MCP server and Service Contract version")
	flag.StringVar(&host, "host", "",
		"Listen and advertise host; defaults to the local IP that reaches the Polaris server")
	flag.IntVar(&registrationPort, "registration-port", 1, "Polaris A2A registration port")
	flag.DurationVar(&timeout, "timeout", 15*time.Second, "Polaris and call timeout")
	flag.BoolVar(&debug, "debug", false, "Enable Polaris debug logs")
}
