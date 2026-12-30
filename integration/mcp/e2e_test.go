//go:build integration

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package mcp_test

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	"github.com/polarismesh/polaris-go/pkg/model"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
	adaptermcp "trpc.group/trpc-go/trpc-agent-naming-polarismesh/mcp"
	trpcregistry "trpc.group/trpc-go/trpc-go/naming/registry"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
	polarisregistry "trpc.group/trpc-go/trpc-naming-polarismesh/registry"
)

func TestMCPMetadataContractDiscoveryAndPool(t *testing.T) {
	cfg := harness.Load(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	service := cfg.Unique("mcp")
	sdk := setupMCPService(t, cfg, service, "1.0.0")
	prepared, _ := startMCP(t, ctx, cfg, sdk, service, "1.0.0", func(server *trpcmcp.Server) {
		server.RegisterTool(
			trpcmcp.NewTool(
				"echo",
				trpcmcp.WithDescription("Echo a value"),
				trpcmcp.WithInputStruct[echoInput](),
				trpcmcp.WithOutputStruct[echoOutput](),
			),
			func(_ context.Context, request *trpcmcp.CallToolRequest) (*trpcmcp.CallToolResult, error) {
				value := "hello"
				if candidate, ok := request.Params.Arguments["value"].(string); ok && candidate != "" {
					value = candidate
				}
				result := trpcmcp.NewTextResult("mcp|" + service + "|" + value)
				result.StructuredContent = map[string]any{"value": value}
				return result, nil
			},
		)
		server.RegisterTool(
			trpcmcp.NewTool(
				"add",
				trpcmcp.WithDescription("Add two numbers"),
				trpcmcp.WithInputStruct[addInput](),
				trpcmcp.WithOutputStruct[addOutput](),
			),
			func(_ context.Context, request *trpcmcp.CallToolRequest) (*trpcmcp.CallToolResult, error) {
				left, _ := request.Params.Arguments["left"].(float64)
				right, _ := request.Params.Arguments["right"].(float64)
				sum := left + right
				result := trpcmcp.NewTextResult(fmt.Sprintf("sum=%g", sum))
				result.StructuredContent = map[string]any{"sum": sum}
				return result, nil
			},
		)
		server.RegisterResource(&trpcmcp.Resource{
			Name:        "guide",
			URI:         "file:///guide.txt",
			Description: "Read the integration guide",
			MimeType:    "text/plain",
			Size:        42,
		}, nil)
		server.RegisterResource(&trpcmcp.Resource{
			Name:        "guide",
			URI:         "file:///more/guide.txt",
			Description: "Read the extended integration guide",
			MimeType:    "text/plain",
		}, nil)
		server.RegisterPrompt(&trpcmcp.Prompt{
			Name:        "summary",
			Description: "Summarize a value",
			Arguments: []trpcmcp.PromptArgument{{
				Name:        "value",
				Description: "Value to summarize",
				Required:    true,
			}},
		}, nil)
	})
	mcpConfig := prepared.Config

	consumer := api.NewConsumerAPIByContext(sdk)
	var instance model.Instance
	err := harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		timeout := 2 * time.Second
		get := &api.GetInstancesRequest{GetInstancesRequest: model.GetInstancesRequest{
			Namespace:       cfg.Namespace,
			Service:         service,
			SkipRouteFilter: true,
			Timeout:         &timeout,
		}}
		get.SetRetryCount(0)
		response, err := consumer.GetInstances(get)
		if err != nil {
			return err
		}
		var healthy []model.Instance
		for _, item := range response.GetInstances() {
			if item != nil && item.IsHealthy() && !item.IsIsolated() {
				healthy = append(healthy, item)
			}
		}
		if len(healthy) != 1 {
			return fmt.Errorf("healthy MCP instances=%d, want 1", len(healthy))
		}
		instance = healthy[0]
		return nil
	})
	if err != nil {
		t.Fatalf("wait for MCP instance: %v", err)
	}
	metadata := instance.GetMetadata()
	if metadata[model.MCPMetadataKeyServerName] != service {
		t.Errorf("mcp-server-name=%q, want %q", metadata[model.MCPMetadataKeyServerName], service)
	}
	if metadata[model.MCPMetadataKeyProtocolVersion] != mcpConfig.ProtocolVersion {
		t.Errorf("mcp-protocol-version=%q, want %q", metadata[model.MCPMetadataKeyProtocolVersion], mcpConfig.ProtocolVersion)
	}
	if metadata[model.MCPMetadataKeyEndpointPath] != adaptermcp.DefaultStreamableHTTPPath {
		t.Errorf("mcp-endpoint-path=%q", metadata[model.MCPMetadataKeyEndpointPath])
	}

	if instance.GetProtocol() != string(mcpConfig.Transport) || instance.GetVersion() != mcpConfig.ServerVersion {
		t.Errorf("instance protocol=%q version=%q", instance.GetProtocol(), instance.GetVersion())
	}

	connector, err := adaptermcp.NewClient(ctx, mcpConfig, prepared.Endpoint)
	if err != nil {
		t.Fatalf("connect to registered MCP endpoint: %v", err)
	}
	list, err := connector.ListTools(ctx, &trpcmcp.ListToolsRequest{})
	_ = connector.Close()
	if err != nil || list == nil || len(list.Tools) != 2 {
		t.Fatalf("unexpected tools/list reply: result=%+v error=%v", list, err)
	}
	toolNames := make(map[string]struct{}, len(list.Tools))
	for _, tool := range list.Tools {
		toolNames[tool.Name] = struct{}{}
	}
	for _, name := range []string{"echo", "add"} {
		if _, ok := toolNames[name]; !ok {
			t.Fatalf("tools/list missing %q: result=%+v", name, list)
		}
	}

	pool, err := adaptermcp.NewPool(adaptermcp.PoolConfig{
		Config:   mcpConfig,
		Consumer: consumer,
	})
	if err != nil {
		t.Fatalf("create MCP pool: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		_, err := pool.Refresh(ctx)
		return err
	})
	if err != nil {
		t.Fatalf("refresh MCP pool: %v", err)
	}
	request := &trpcmcp.CallToolRequest{}
	request.Params.Name = "echo"
	request.Params.Arguments = map[string]any{"value": "integration"}
	var result *trpcmcp.CallToolResult
	err = harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
		response, err := pool.CallTool(ctx, request)
		if err != nil {
			return err
		}
		result = response
		return nil
	})
	if err != nil {
		t.Fatalf("call MCP tool: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("MCP tool returned no content")
	}
	text, ok := result.Content[0].(trpcmcp.TextContent)
	if !ok || !strings.Contains(text.Text, "mcp|"+service+"|integration") {
		t.Fatalf("unexpected MCP tool result: %#v", result.Content)
	}

	t.Run("contract", func(t *testing.T) {
		readMCPContract(t, ctx, cfg, consumer, mcpConfig,
			feature{
				kind: model.ServiceFeatureTypeMCPTool,
				name: "add",
				details: &featureDetails{
					id:          "tool:add",
					description: "Add two numbers",
					content: `{
						"name":"add",
						"description":"Add two numbers",
						"inputSchema":{
							"type":"object",
							"properties":{
								"left":{
									"type":"number",
									"description":"Left operand"
								},
								"right":{
									"type":"number",
									"description":"Right operand"
								}
							},
							"required":["left","right"],
							"additionalProperties":false
						},
						"outputSchema":{
							"type":"object",
							"properties":{
								"sum":{
									"type":"number",
									"description":"Sum of the operands"
								}
							},
							"required":["sum"],
							"additionalProperties":false
						}
					}`,
				},
			},
			feature{
				kind: model.ServiceFeatureTypeMCPTool,
				name: "echo",
				details: &featureDetails{
					id:          "tool:echo",
					description: "Echo a value",
					content: `{
						"name":"echo",
						"description":"Echo a value",
						"inputSchema":{
							"type":"object",
							"properties":{
								"value":{
									"type":"string",
									"description":"Value to echo"
								}
							},
							"required":["value"],
							"additionalProperties":false
						},
						"outputSchema":{
							"type":"object",
							"properties":{
								"value":{
									"type":"string",
									"description":"Echoed value"
								}
							},
							"required":["value"],
							"additionalProperties":false
						}
					}`,
				},
			},
			feature{
				kind: model.ServiceFeatureTypeMCPResource,
				name: "file:///guide.txt",
				details: &featureDetails{
					id:          "resource:file:///guide.txt",
					description: "Read the integration guide",
					content: `{
						"name":"guide",
						"uri":"file:///guide.txt",
						"description":"Read the integration guide",
						"mimeType":"text/plain",
						"size":42
					}`,
				},
			},
			feature{
				kind: model.ServiceFeatureTypeMCPResource,
				name: "file:///more/guide.txt",
				details: &featureDetails{
					id:          "resource:file:///more/guide.txt",
					description: "Read the extended integration guide",
					content: `{
						"name":"guide",
						"uri":"file:///more/guide.txt",
						"description":"Read the extended integration guide",
						"mimeType":"text/plain"
					}`,
				},
			},
			feature{
				kind: model.ServiceFeatureTypeMCPPrompt,
				name: "summary",
				details: &featureDetails{
					id:          "prompt:summary",
					description: "Summarize a value",
					content: `{
						"name":"summary",
						"description":"Summarize a value",
						"arguments":[{
							"name":"value",
							"description":"Value to summarize",
							"required":true
						}]
					}`,
				},
			})
	})
	if t.Failed() {
		return
	}
	harness.KeepIfRequested(t)
}

func TestMCPContractLifecycle(t *testing.T) {
	cfg := harness.Load(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	service := cfg.Unique("mcp-lifecycle")
	sdk := setupMCPService(t, cfg, service, "1.0.0", "2.0.0")
	consumer := api.NewConsumerAPIByContext(sdk)
	start := func(version, tool string) (*adaptermcp.PreparedServer, trpcregistry.Registry) {
		return startMCP(t, ctx, cfg, sdk, service, version, func(server *trpcmcp.Server) {
			if tool != "" {
				server.RegisterTool(trpcmcp.NewTool(tool), nil)
			}
		})
	}
	stop := func(registry trpcregistry.Registry) {
		if err := registry.Deregister(service); err != nil {
			t.Fatalf("deregister MCP instance: %v", err)
		}
	}

	oldTool := feature{kind: model.ServiceFeatureTypeMCPTool, name: "old"}
	first, registry := start("1.0.0", oldTool.name)
	original := readMCPContract(t, ctx, cfg, consumer, first.Config, oldTool)
	instances := &api.GetAllInstancesRequest{GetAllInstancesRequest: model.GetAllInstancesRequest{
		Namespace: cfg.Namespace,
		Service:   service,
	}}
	instances.SetTimeout(cfg.RequestTimeout)
	instances.SetRetryCount(0)
	waitInstances := func(want int) {
		t.Helper()
		err := harness.Eventually(ctx, cfg.RequestTimeout, 250*time.Millisecond, func() error {
			response, err := consumer.GetAllInstances(instances)
			if err != nil {
				return err
			}
			if got := len(response.GetInstances()); got != want {
				return fmt.Errorf("instances=%d, want %d", got, want)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("wait for MCP instance count: %v", err)
		}
	}
	waitInstances(1)
	stop(registry)
	waitInstances(0)
	if err := verifyConsoleFeatures(ctx, cfg, first.Config, original); err != nil {
		t.Fatalf("read contract after deregistration: %v", err)
	}

	newTool := feature{kind: model.ServiceFeatureTypeMCPTool, name: "updated"}
	updated, registry := start(first.Config.ServerVersion, newTool.name)
	latest := readMCPContract(t, ctx, cfg, consumer, updated.Config, newTool)
	if latest.ID != original.ID || latest.ContentDigest == original.ContentDigest {
		t.Fatalf("same-key report did not replace the original contract: id=%q digest=%q", latest.ID, latest.ContentDigest)
	}
	stop(registry)

	empty, _ := start(first.Config.ServerVersion, "")
	afterEmpty := readMCPContract(t, ctx, cfg, consumer, empty.Config, newTool)
	if afterEmpty.ID != latest.ID || afterEmpty.ContentDigest != latest.ContentDigest || afterEmpty.Revision != latest.Revision {
		t.Fatal("reporting an empty catalog changed the stored contract")
	}

	v2Tool := feature{kind: model.ServiceFeatureTypeMCPTool, name: "v2"}
	v2, _ := start("2.0.0", v2Tool.name)
	otherVersion := readMCPContract(t, ctx, cfg, consumer, v2.Config, v2Tool)
	v1 := readMCPContract(t, ctx, cfg, consumer, empty.Config, newTool)
	if otherVersion.ID == v1.ID || v1.ID != latest.ID || v1.ContentDigest != latest.ContentDigest {
		t.Fatalf("reporting version %s changed version %s", v2.Config.ServerVersion, empty.Config.ServerVersion)
	}
	harness.KeepIfRequested(t)
}

type echoInput struct {
	Value string `json:"value" description:"Value to echo"`
}

type echoOutput struct {
	Value string `json:"value" description:"Echoed value"`
}

type addInput struct {
	Left  float64 `json:"left" description:"Left operand"`
	Right float64 `json:"right" description:"Right operand"`
}

type addOutput struct {
	Sum float64 `json:"sum" description:"Sum of the operands"`
}

type featureDetails struct {
	id          string
	description string
	content     string
}

type feature struct {
	kind    model.ServiceFeatureType
	name    string
	details *featureDetails
}

type consoleServiceFeature struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Status      string `json:"status"`
}

func setupMCPService(t *testing.T, endpoint *harness.Config, service string, versions ...string) api.SDKContext {
	t.Helper()
	if err := endpoint.EnsureService(service, model.ServiceTypeMCPServer); err != nil {
		t.Fatalf("ensure MCP service: %v", err)
	}
	t.Cleanup(func() {
		if err := endpoint.DeleteMCPContracts(service, string(adaptermcp.TransportStreamableHTTP), versions...); err != nil {
			t.Errorf("delete MCP contracts for %s: %v", service, err)
		}
		if err := endpoint.DeleteService(service, model.ServiceTypeMCPServer); err != nil {
			t.Logf("delete MCP service %s: %v", service, err)
		}
	})
	sdk, err := endpoint.SDK(false, func(cfg polarisconfig.Configuration) {
		cfg.GetProvider().SetReportServiceContractEnable(true)
	})
	if err != nil {
		t.Fatalf("create Polaris SDK: %v", err)
	}
	t.Cleanup(sdk.Destroy)
	return sdk
}

func startMCP(
	t *testing.T, ctx context.Context, endpoint *harness.Config, sdk api.SDKContext,
	service, version string, configure func(*trpcmcp.Server),
) (*adaptermcp.PreparedServer, trpcregistry.Registry) {
	t.Helper()
	host := endpoint.LocalHost(t)
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	cfg := adaptermcp.DefaultConfig()
	cfg.Namespace = endpoint.Namespace
	cfg.Service = service
	cfg.ServerName = service
	cfg.ServerVersion = version
	cfg.ProtocolVersion = trpcmcp.ProtocolVersion_2025_03_26
	cfg.Host = host
	cfg.Port = listener.Addr().(*net.TCPAddr).Port
	cfg.Timeout = endpoint.RequestTimeout
	prepared, err := adaptermcp.PrepareServer(ctx, cfg)
	if err != nil {
		t.Fatalf("prepare MCP server metadata: %v", err)
	}
	server := trpcmcp.NewServer(service, version,
		trpcmcp.WithServerPath(adaptermcp.DefaultStreamableHTTPPath),
		trpcmcp.WithStatelessMode(true))
	configure(server)
	httpServer := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = httpServer.Serve(listener) }()
	t.Cleanup(func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
	})
	registryConfig, err := adaptermcp.PrepareRegistryConfig(polarisregistry.Config{
		Namespace:      endpoint.Namespace,
		ServiceName:    service,
		EnableRegister: true,
		HeartBeat:      1,
		TTL:            2,
		ServiceToken:   endpoint.ServiceToken,
	}, cfg)
	if err != nil {
		t.Fatalf("prepare MCP registry: %v", err)
	}
	base, err := polarisregistry.NewRegistry(api.NewProviderAPIByContext(sdk), registryConfig)
	if err != nil {
		t.Fatalf("create MCP registry: %v", err)
	}
	registry, err := prepared.WrapRegistry(ctx, base, prepared.Endpoint)
	if err != nil {
		t.Fatalf("wrap MCP registry: %v", err)
	}
	t.Cleanup(func() { _ = registry.Deregister(service) })
	if err := registry.Register(service); err != nil {
		t.Fatalf("register MCP instance: %v", err)
	}
	return prepared, registry
}

func readMCPContract(
	t *testing.T, ctx context.Context, endpoint *harness.Config, consumer api.ConsumerAPI,
	cfg adaptermcp.Config, want ...feature,
) *model.ServiceContract {
	t.Helper()
	var queried *model.ServiceContract
	err := harness.Eventually(ctx, endpoint.RequestTimeout, 250*time.Millisecond, func() error {
		rule, err := adaptermcp.GetContractWithConfig(ctx, consumer, cfg)
		if err != nil {
			return err
		}
		contract, ok := rule.Value.(*model.ServiceContract)
		if !ok || contract == nil {
			return fmt.Errorf("Service Contract query returned %T", rule.Value)
		}
		if contract.ID == "" || contract.Type != "mcp" || len(contract.Interfaces) == 0 {
			return fmt.Errorf("incomplete MCP contract: type=%q interfaces=%d", contract.Type, len(contract.Interfaces))
		}
		digest := sha1.Sum([]byte(contract.Content))
		if got := hex.EncodeToString(digest[:]); got != contract.ContentDigest {
			return fmt.Errorf("MCP contract digest %q, want %q", contract.ContentDigest, got)
		}
		var content struct {
			Features []model.ServiceFeature `json:"features"`
		}
		if err := json.Unmarshal([]byte(contract.Content), &content); err != nil {
			return fmt.Errorf("decode MCP contract content: %w", err)
		}
		if len(content.Features) != len(want) {
			return fmt.Errorf("MCP contract feature count=%d, want %d", len(content.Features), len(want))
		}
		for index := range want {
			if err := validateExpectedFeature(content.Features[index], want[index]); err != nil {
				return err
			}
		}
		queried = contract
		return nil
	})
	if err != nil {
		t.Fatalf("query MCP Service Contract: %v", err)
	}
	if err := verifyConsoleFeatures(ctx, endpoint, cfg, queried); err != nil {
		t.Fatalf("read back MCP Service Contract through Console: %v", err)
	}
	names := make([]string, 0, len(want))
	for _, item := range want {
		names = append(names, item.name)
	}
	t.Logf("queried MCP Service Contract: version=%s digest=%s features=%v", cfg.ServerVersion, queried.ContentDigest, names)
	return queried
}

func validateExpectedFeature(got model.ServiceFeature, expected feature) error {
	if got.Type != expected.kind || got.Name != expected.name {
		return fmt.Errorf("MCP contract feature=%d/%s, want %d/%s",
			got.Type, got.Name, expected.kind, expected.name)
	}
	if got.Status != model.ServiceFeatureEnabled {
		return fmt.Errorf("MCP contract feature %d/%s status=%d, want enabled",
			got.Type, got.Name, got.Status)
	}
	if expected.details == nil {
		return nil
	}
	if got.ID != expected.details.id {
		return fmt.Errorf("MCP contract feature %d/%s id=%q, want %q",
			got.Type, got.Name, got.ID, expected.details.id)
	}
	if got.Description != expected.details.description {
		return fmt.Errorf("MCP contract feature %d/%s description=%q, want %q",
			got.Type, got.Name, got.Description, expected.details.description)
	}
	if !jsonEqual(got.Content, expected.details.content) {
		return fmt.Errorf("MCP contract feature %d/%s content=%s, want %s",
			got.Type, got.Name, got.Content, expected.details.content)
	}
	return nil
}

func jsonEqual(left, right string) bool {
	var leftValue, rightValue any
	if json.Unmarshal([]byte(left), &leftValue) != nil {
		return false
	}
	if json.Unmarshal([]byte(right), &rightValue) != nil {
		return false
	}
	return reflect.DeepEqual(leftValue, rightValue)
}

func consoleFeatureType(featureType model.ServiceFeatureType) (string, error) {
	switch featureType {
	case model.ServiceFeatureTypeMCPTool:
		return "Service_Feature_Type_MCP_Tool", nil
	case model.ServiceFeatureTypeMCPResource:
		return "Service_Feature_Type_MCP_Resource", nil
	case model.ServiceFeatureTypeMCPPrompt:
		return "Service_Feature_Type_MCP_Prompt", nil
	default:
		return "", fmt.Errorf("unsupported MCP feature type %d", featureType)
	}
}

func verifyConsoleFeatures(
	ctx context.Context, endpoint *harness.Config, config adaptermcp.Config,
	contract *model.ServiceContract,
) error {
	var content struct {
		Features []model.ServiceFeature `json:"features"`
	}
	if err := json.Unmarshal([]byte(contract.Content), &content); err != nil {
		return fmt.Errorf("decode MCP contract content for Console verification: %w", err)
	}
	query := url.Values{
		"namespace": {config.Namespace}, "service": {config.Service}, "type": {"mcp"},
		"protocol": {string(config.Transport)}, "version": {config.ServerVersion},
	}
	var contracts []struct {
		ID            string `json:"id"`
		ContentDigest string `json:"content_digest"`
	}
	if err := endpoint.ReadConsoleData(ctx, "/naming/v1/service/contracts", query, &contracts); err != nil {
		return err
	}
	if len(contracts) != 1 || contracts[0].ID != contract.ID || contracts[0].ContentDigest != contract.ContentDigest {
		return fmt.Errorf("unexpected Console contracts: %+v", contracts)
	}
	query = url.Values{"id": {contracts[0].ID}}
	var features []consoleServiceFeature
	if err := endpoint.ReadConsoleData(ctx, "/naming/v1/service/contract/features", query, &features); err != nil {
		return err
	}
	if len(features) != len(content.Features) {
		return fmt.Errorf("Console feature count=%d, want %d", len(features), len(content.Features))
	}
	gotByKey := make(map[string]consoleServiceFeature, len(features))
	for _, feature := range features {
		key := feature.Type + "\x00" + feature.Name
		if _, exists := gotByKey[key]; exists {
			return fmt.Errorf("duplicate Console feature %s/%s", feature.Type, feature.Name)
		}
		gotByKey[key] = feature
	}
	for _, expected := range content.Features {
		expectedType, err := consoleFeatureType(expected.Type)
		if err != nil {
			return err
		}
		got, exists := gotByKey[expectedType+"\x00"+expected.Name]
		if !exists {
			return fmt.Errorf("Console feature %s/%s is missing", expectedType, expected.Name)
		}
		if got.Type != expectedType || got.Name != expected.Name {
			return fmt.Errorf("Console feature=%s/%s, want %s/%s",
				got.Type, got.Name, expectedType, expected.Name)
		}
		if got.Description != expected.Description {
			return fmt.Errorf("Console feature %s/%s description=%q, want %q",
				got.Type, got.Name, got.Description, expected.Description)
		}
		if !jsonEqual(got.Content, expected.Content) {
			return fmt.Errorf("Console feature %s/%s content=%s, want %s",
				got.Type, got.Name, got.Content, expected.Content)
		}
		if got.Status != "Service_Feature_Status_Enabled" {
			return fmt.Errorf("Console feature %s/%s status=%s", got.Type, got.Name, got.Status)
		}
	}
	return nil
}
