/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package mcp

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"trpc.group/trpc-go/trpc-go/log"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

const (
	mcpContractType  = "mcp"
	resourceIDPrefix = "resource:"

	// Polaris stores interface methods in VARCHAR(32). MCP notification method
	// names can exceed that limit, so they are preserved in contract content.
	maxContractInterfaceMethodRunes    = 32
	maxContractInterfacePathRunes      = 128
	maxContractFeatureDescriptionRunes = 1024
	maxContractFeatureContentBytes     = 65535
)

// CollectContract reads Tools, Resources, and Prompts from an initialized MCP
// connector and converts them to a protocol-independent Service Contract.
func CollectContract(
	ctx context.Context,
	connector trpcmcp.Connector,
	config Config,
) (*model.ServiceContract, error) {
	return collectContract(ctx, connector, config, false)
}

func collectContract(
	ctx context.Context,
	connector trpcmcp.Connector,
	config Config,
	automatic bool,
) (*model.ServiceContract, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if connector == nil {
		return nil, errors.New("MCP connector is required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	capabilities, err := contractCapabilities(connector, config)
	if err != nil {
		return nil, err
	}
	rawTools := contractRawTools(connector)
	if automatic && capabilities.Tools != nil && rawTools == nil {
		return nil, errRawToolsUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, config.Timeout)
	defer cancel()
	features, err := collectFeatures(ctx, connector, capabilities, rawTools, automatic)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	interfaces, notifications := contractInterfaces(config, capabilities)
	for _, descriptor := range interfaces {
		if utf8.RuneCountInString(descriptor.Path) > maxContractInterfacePathRunes {
			return nil, fmt.Errorf("MCP contract endpoint path exceeds %d characters", maxContractInterfacePathRunes)
		}
	}
	contract := &model.ServiceContract{
		GetServiceContractRequest: model.GetServiceContractRequest{
			Name:      mcpContractType,
			Namespace: config.Namespace,
			Service:   config.Service,
			Protocol:  string(config.Transport),
			Version:   config.ServerVersion,
			Type:      mcpContractType,
		},
		ServiceFeatures: features,
		Interfaces:      interfaces,
		Metadata: map[string]string{
			model.MCPMetadataKeyServerName:      config.Service,
			model.MCPMetadataKeyProtocolVersion: config.ProtocolVersion,
			"mcp-server-version":                config.ServerVersion,
		},
	}
	encoded, err := json.Marshal(struct {
		Features      []*model.ServiceFeature      `json:"features"`
		Interfaces    []*model.InterfaceDescriptor `json:"interfaces"`
		Notifications []string                     `json:"notifications,omitempty"`
	}{Features: features, Interfaces: interfaces, Notifications: notifications})
	if err != nil {
		return nil, err
	}
	contract.Content = string(encoded)
	contract.ContentDigest = contentDigest(encoded)
	if err := contract.Validate(); err != nil {
		return nil, err
	}
	return contract, nil
}

// ReportContract creates or updates the MCP Service Contract.
func ReportContract(
	ctx context.Context,
	provider api.ProviderAPI,
	contract *model.ServiceContract,
) (*model.ServiceContract, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, errors.New("polaris ProviderAPI is required")
	}
	if contract == nil {
		return nil, errors.New("MCP Service Contract is required")
	}
	if _, err := provider.ReportServiceContract(&api.ReportServiceContractRequest{
		ServiceContract: contract,
	}); err != nil {
		return nil, err
	}
	return model.CloneServiceContract(contract), nil
}

// ReportContractWithConfig applies the configured fail-fast or best-effort
// Service Contract reporting policy.
func ReportContractWithConfig(
	ctx context.Context,
	provider api.ProviderAPI,
	contract *model.ServiceContract,
	config Config,
) (*model.ServiceContract, error) {
	if contract == nil {
		return nil, errors.New("MCP Service Contract is required")
	}
	policy := config.ContractReportPolicy
	if policy == "" {
		policy = ContractReportFailFast
	}
	if policy != ContractReportFailFast && policy != ContractReportWarn {
		return nil, fmt.Errorf("MCP contract report policy %q is not supported", policy)
	}
	reported, err := ReportContract(ctx, provider, contract)
	if err == nil || policy == ContractReportFailFast {
		return reported, err
	}
	log.Warnf("Report MCP Service Contract %s/%s failed; continuing in best-effort mode: %v",
		contract.Namespace, contract.Service, err)
	fallback := model.CloneServiceContract(contract)
	fallback.ID = ""
	return fallback, nil
}

// GetContract queries one MCP Service Contract through ConsumerAPI.
func GetContract(
	ctx context.Context,
	consumer api.ConsumerAPI,
	req *api.GetServiceContractRequest,
) (*model.ServiceRuleResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if consumer == nil {
		return nil, errors.New("polaris ConsumerAPI is required")
	}
	if req == nil {
		return nil, errors.New("service contract query is required")
	}
	response, err := consumer.GetServiceContract(req)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, errors.New("GetServiceContract returned an empty response")
	}
	return response, nil
}

// GetContractWithConfig builds an MCP Service Contract query from Config.
func GetContractWithConfig(
	ctx context.Context,
	consumer api.ConsumerAPI,
	config Config,
) (*model.ServiceRuleResponse, error) {
	if err := config.ValidateClient(); err != nil {
		return nil, err
	}
	req := &api.GetServiceContractRequest{
		GetServiceContractRequest: model.GetServiceContractRequest{
			Namespace: config.Namespace,
			Service:   config.Service,
			Name:      mcpContractType,
			Type:      mcpContractType,
			Protocol:  string(config.Transport),
			Version:   config.ServerVersion,
		},
	}
	req.SetTimeout(config.Timeout)
	req.SetRetryCount(0)
	return GetContract(ctx, consumer, req)
}

func contractCapabilities(connector trpcmcp.Connector, config Config) (trpcmcp.ServerCapabilities, error) {
	if provider, ok := connector.(ServerCapabilitiesProvider); ok {
		if capabilities, initialized := provider.ServerCapabilities(); initialized {
			return capabilities, nil
		}
		return trpcmcp.ServerCapabilities{}, errors.New("MCP initialization capabilities are unavailable: connector is not initialized or is closed")
	}
	if config.ServerCapabilities != nil {
		return cloneServerCapabilities(*config.ServerCapabilities), nil
	}
	return trpcmcp.ServerCapabilities{}, errors.New("MCP initialization capabilities are unavailable; use an initialized adapter client or set Config.ServerCapabilities for an external connector")
}

func collectFeatures(
	ctx context.Context,
	connector trpcmcp.Connector,
	capabilities trpcmcp.ServerCapabilities,
	rawTools rawToolsLister,
	requireCompleteLists bool,
) ([]*model.ServiceFeature, error) {
	var features []*model.ServiceFeature
	seen := make(map[string]struct{})
	addFeature := func(feature *model.ServiceFeature) error {
		if len(features) == model.MaxServiceContractFeatures {
			return fmt.Errorf("MCP server exposes more than %d contract features", model.MaxServiceContractFeatures)
		}
		if err := validateContractFeature(feature); err != nil {
			return err
		}
		if _, exists := seen[feature.ID]; exists {
			return fmt.Errorf("duplicate MCP contract feature ID %q", feature.ID)
		}
		seen[feature.ID] = struct{}{}
		features = append(features, feature)
		return nil
	}
	var toolsCursor trpcmcp.Cursor
	toolsCursors := make(map[trpcmcp.Cursor]struct{})
	for capabilities.Tools != nil {
		request := &trpcmcp.ListToolsRequest{}
		request.Params.Cursor = toolsCursor
		tools, nextCursor, err := listContractTools(ctx, connector, rawTools, request)
		if err != nil {
			return nil, fmt.Errorf("list MCP tools: %w", err)
		}
		for _, declaration := range tools {
			feature, err := toolContractFeature(declaration, requireCompleteLists)
			if err != nil {
				return nil, err
			}
			if err := addFeature(feature); err != nil {
				return nil, err
			}
		}
		next, done, err := nextPageCursor("tools", toolsCursor, nextCursor, toolsCursors)
		if err != nil {
			return nil, err
		}
		if done {
			break
		}
		toolsCursor = next
	}
	var resourcesCursor trpcmcp.Cursor
	resourcesCursors := make(map[trpcmcp.Cursor]struct{})
	for capabilities.Resources != nil {
		request := &trpcmcp.ListResourcesRequest{}
		request.Params.Cursor = resourcesCursor
		result, err := connector.ListResources(ctx, request)
		if err != nil {
			return nil, fmt.Errorf("list MCP resources: %w", err)
		}
		if result == nil {
			return nil, errors.New("list MCP resources returned an empty result")
		}
		if requireCompleteLists && result.Resources == nil {
			return nil, errors.New("MCP resource catalog is missing its resources array")
		}
		for _, resource := range result.Resources {
			if strings.TrimSpace(resource.URI) == "" {
				return nil, fmt.Errorf("MCP resource %q is missing its URI", resource.Name)
			}
			content, err := json.Marshal(resource)
			if err != nil {
				return nil, err
			}
			if err := addFeature(&model.ServiceFeature{
				ID:          resourceIDPrefix + resource.URI,
				Type:        model.ServiceFeatureTypeMCPResource,
				Name:        resource.Name,
				Description: resource.Description,
				Content:     string(content),
				Status:      model.ServiceFeatureEnabled,
			}); err != nil {
				return nil, err
			}
		}
		next, done, err := nextPageCursor(
			"resources",
			resourcesCursor,
			result.NextCursor,
			resourcesCursors,
		)
		if err != nil {
			return nil, err
		}
		if done {
			break
		}
		resourcesCursor = next
	}
	var promptsCursor trpcmcp.Cursor
	promptsCursors := make(map[trpcmcp.Cursor]struct{})
	for capabilities.Prompts != nil {
		request := &trpcmcp.ListPromptsRequest{}
		request.Params.Cursor = promptsCursor
		result, err := connector.ListPrompts(ctx, request)
		if err != nil {
			return nil, fmt.Errorf("list MCP prompts: %w", err)
		}
		if result == nil {
			return nil, errors.New("list MCP prompts returned an empty result")
		}
		if requireCompleteLists && result.Prompts == nil {
			return nil, errors.New("MCP prompt catalog is missing its prompts array")
		}
		for index := range result.Prompts {
			content, err := json.Marshal(result.Prompts[index])
			if err != nil {
				return nil, err
			}
			if err := addFeature(&model.ServiceFeature{
				ID:          "prompt:" + result.Prompts[index].Name,
				Type:        model.ServiceFeatureTypeMCPPrompt,
				Name:        result.Prompts[index].Name,
				Description: result.Prompts[index].Description,
				Content:     string(content),
				Status:      model.ServiceFeatureEnabled,
			}); err != nil {
				return nil, err
			}
		}
		next, done, err := nextPageCursor(
			"prompts",
			promptsCursor,
			result.NextCursor,
			promptsCursors,
		)
		if err != nil {
			return nil, err
		}
		if done {
			break
		}
		promptsCursor = next
	}
	sort.Slice(features, func(i, j int) bool {
		if features[i].Type != features[j].Type {
			return features[i].Type < features[j].Type
		}
		return features[i].ID < features[j].ID
	})
	setResourceFeatureNames(features)
	return features, nil
}

// Polaris stores features by type and name. Use the URI as the stored name
// when resources share a display name, which remains available in Content.
func setResourceFeatureNames(features []*model.ServiceFeature) {
	names := make(map[string]int)
	for _, feature := range features {
		if feature.Type == model.ServiceFeatureTypeMCPResource {
			names[strings.TrimRight(feature.Name, " ")]++
		}
	}
	for _, feature := range features {
		if feature.Type != model.ServiceFeatureTypeMCPResource || names[strings.TrimRight(feature.Name, " ")] < 2 {
			continue
		}
		uri := strings.TrimPrefix(feature.ID, resourceIDPrefix)
		name := uri
		if utf8.RuneCountInString(name) > model.MaxMetadataKeyRunes || names[strings.TrimRight(name, " ")] > 0 {
			prefix := fmt.Sprintf("resource:sha256:%x", sha256.Sum256([]byte(uri)))
			name = prefix
			for suffix := 2; names[name] > 0; suffix++ {
				name = fmt.Sprintf("%s-%d", prefix, suffix)
			}
		}
		feature.Name = name
		names[strings.TrimRight(name, " ")] = 1
	}
}

func listContractTools(
	ctx context.Context,
	connector trpcmcp.Connector,
	rawTools rawToolsLister,
	request *trpcmcp.ListToolsRequest,
) ([]json.RawMessage, trpcmcp.Cursor, error) {
	if rawTools != nil {
		response, err := rawTools.ListToolsRaw(ctx, request)
		if err != nil {
			return nil, "", err
		}
		var page struct {
			Tools      []json.RawMessage `json:"tools"`
			NextCursor trpcmcp.Cursor    `json:"nextCursor"`
		}
		if err := json.Unmarshal(response, &page); err != nil {
			return nil, "", fmt.Errorf("decode MCP tool catalog: %w", err)
		}
		if page.Tools == nil {
			return nil, "", errors.New("MCP tool catalog is missing its tools array")
		}
		return page.Tools, page.NextCursor, nil
	}

	result, err := connector.ListTools(ctx, request)
	if err != nil {
		return nil, "", err
	}
	if result == nil {
		return nil, "", errors.New("MCP tool catalog returned an empty result")
	}
	tools := make([]json.RawMessage, 0, len(result.Tools))
	for _, tool := range result.Tools {
		// External connectors can provide the original schemas alongside a typed tool.
		encoded, err := json.Marshal(tool)
		if err != nil {
			return nil, "", err
		}
		if len(tool.RawInputSchema) > 0 || len(tool.RawOutputSchema) > 0 {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &fields); err != nil {
				return nil, "", err
			}
			if len(tool.RawInputSchema) > 0 {
				fields["inputSchema"] = tool.RawInputSchema
			}
			if len(tool.RawOutputSchema) > 0 {
				fields["outputSchema"] = tool.RawOutputSchema
			}
			encoded, err = json.Marshal(fields)
			if err != nil {
				return nil, "", err
			}
		}
		tools = append(tools, encoded)
	}
	return tools, result.NextCursor, nil
}

func toolContractFeature(declaration json.RawMessage, validateSchema bool) (*model.ServiceFeature, error) {
	decoder := json.NewDecoder(bytes.NewReader(declaration))
	decoder.UseNumber()
	var fields map[string]interface{}
	if err := decoder.Decode(&fields); err != nil {
		return nil, fmt.Errorf("decode MCP tool declaration: %w", err)
	}
	name, ok := fields["name"].(string)
	if !ok || strings.TrimSpace(name) == "" {
		return nil, errors.New("MCP tool declaration is missing its name")
	}
	var description string
	if value, exists := fields["description"]; exists {
		description, ok = value.(string)
		if !ok {
			return nil, fmt.Errorf("MCP tool %q description must be a string", name)
		}
	}
	if validateSchema {
		if err := validateToolSchema(name, "inputSchema", fields["inputSchema"]); err != nil {
			return nil, err
		}
		if schema, exists := fields["outputSchema"]; exists {
			if err := validateToolSchema(name, "outputSchema", schema); err != nil {
				return nil, err
			}
		}
	}
	content, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("encode MCP tool %q: %w", name, err)
	}
	return &model.ServiceFeature{
		ID:          "tool:" + name,
		Type:        model.ServiceFeatureTypeMCPTool,
		Name:        name,
		Description: description,
		Content:     string(content),
		Status:      model.ServiceFeatureEnabled,
	}, nil
}

// MCP requires object-typed root schemas. Keep nested JSON Schema values intact.
func validateToolSchema(tool, field string, value interface{}) error {
	schema, ok := value.(map[string]interface{})
	if !ok || schema["type"] != "object" {
		return fmt.Errorf("MCP tool %q %s must be a JSON object with type object", tool, field)
	}
	return nil
}

func validateContractFeature(feature *model.ServiceFeature) error {
	if strings.TrimSpace(feature.Name) == "" {
		return fmt.Errorf("MCP contract feature of type %d is missing its name", feature.Type)
	}
	if utf8.RuneCountInString(feature.Name) > model.MaxMetadataKeyRunes {
		return fmt.Errorf("MCP contract feature name exceeds %d characters", model.MaxMetadataKeyRunes)
	}
	if utf8.RuneCountInString(feature.Description) > maxContractFeatureDescriptionRunes {
		return fmt.Errorf("MCP contract feature %q description exceeds %d characters",
			feature.Name, maxContractFeatureDescriptionRunes)
	}
	if len(feature.Content) > maxContractFeatureContentBytes {
		return fmt.Errorf("MCP contract feature %q content exceeds %d bytes",
			feature.Name, maxContractFeatureContentBytes)
	}
	return nil
}

func nextPageCursor(
	kind string,
	current, next trpcmcp.Cursor,
	seen map[trpcmcp.Cursor]struct{},
) (trpcmcp.Cursor, bool, error) {
	if next == "" {
		return "", true, nil
	}
	if next == current {
		return "", false, fmt.Errorf("list MCP %s returned the current cursor repeatedly", kind)
	}
	if _, exists := seen[next]; exists {
		return "", false, fmt.Errorf("list MCP %s returned a cursor cycle", kind)
	}
	seen[next] = struct{}{}
	return next, false, nil
}

func contractInterfaces(config Config, capabilities trpcmcp.ServerCapabilities) ([]*model.InterfaceDescriptor, []string) {
	var methods []string
	if capabilities.Tools != nil {
		methods = append(methods, trpcmcp.MethodToolsList, trpcmcp.MethodToolsCall)
		if capabilities.Tools.ListChanged {
			methods = append(methods, "notifications/tools/list_changed")
		}
	}
	if capabilities.Resources != nil {
		methods = append(methods, trpcmcp.MethodResourcesList, trpcmcp.MethodResourcesRead, trpcmcp.MethodResourcesTemplatesList)
		if capabilities.Resources.ListChanged {
			methods = append(methods, "notifications/resources/list_changed")
		}
	}
	if capabilities.Prompts != nil {
		methods = append(methods, trpcmcp.MethodPromptsList, trpcmcp.MethodPromptsGet)
		if capabilities.Prompts.ListChanged {
			methods = append(methods, "notifications/prompts/list_changed")
		}
	}
	descriptors := make([]*model.InterfaceDescriptor, 0, len(methods))
	notifications := make([]string, 0, len(methods))
	for _, method := range methods {
		if utf8.RuneCountInString(method) > maxContractInterfaceMethodRunes {
			notifications = append(notifications, method)
			continue
		}
		descriptors = append(descriptors, &model.InterfaceDescriptor{
			Name:      method,
			Method:    method,
			Path:      config.effectiveEndpointPath(),
			Namespace: config.Namespace,
			Service:   config.Service,
			Protocol:  string(config.Transport),
			Version:   config.ServerVersion,
			Type:      mcpContractType,
			Source:    0,
		})
	}
	return descriptors, notifications
}

func contentDigest(content []byte) string {
	digest := sha1.Sum(content)
	return hex.EncodeToString(digest[:])
}
