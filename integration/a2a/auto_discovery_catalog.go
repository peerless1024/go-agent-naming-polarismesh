//go:build integration && !polaris_agent_discovery

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package a2a_test

import (
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/polarismesh/polaris-go/api"
	apimodel "github.com/polarismesh/specification/source/go/api/v1/model"
	apiservice "github.com/polarismesh/specification/source/go/api/v1/service_manage"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/wrapperspb"
	adapteragent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/integration/internal/harness"
)

type rawAgentCatalog struct {
	client apiservice.PolarisGRPCClient
	token  string
}

func newIntegrationAgentCatalog(
	t *testing.T, cfg *harness.Config, _ api.SDKContext,
) adapteragent.AgentCatalog {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cfg.RequestTimeout)
	defer cancel()
	connection, err := grpc.DialContext(
		ctx,
		cfg.DiscoverAddress(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil {
		t.Fatalf("dial Polaris discovery: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return &rawAgentCatalog{client: apiservice.NewPolarisGRPCClient(connection), token: cfg.Token}
}

func (c *rawAgentCatalog) DiscoverAgentServices(
	ctx context.Context, namespace string,
) (*adapteragent.AgentCatalogResponse, error) {
	headers := metadata.Pairs("request-id", uuid.NewString())
	if c.token != "" {
		headers.Set("x-polaris-token", c.token)
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.client.Discover(metadata.NewOutgoingContext(streamCtx, headers))
	if err != nil {
		return nil, err
	}
	request := &apiservice.DiscoverRequest{
		Type: apiservice.DiscoverRequest_SERVICES,
		Service: &apiservice.Service{
			Namespace:   wrapperspb.String(namespace),
			ServiceType: apiservice.ServiceType_SERVICE_TYPE_AI_AGENT,
		},
	}
	if err = stream.Send(request); err != nil && err != io.EOF {
		return nil, err
	}
	response, err := stream.Recv()
	if err != nil {
		return nil, err
	}
	if response.GetCode().GetValue() != uint32(apimodel.Code_ExecuteSuccess) {
		return nil, fmt.Errorf("catalog code=%d info=%s",
			response.GetCode().GetValue(), response.GetInfo().GetValue())
	}
	if response.GetType() != apiservice.DiscoverResponse_SERVICES ||
		response.GetService().GetNamespace().GetValue() != namespace {
		return nil, fmt.Errorf(
			"catalog returned an unexpected response header: type=%s namespace=%q",
			response.GetType(), response.GetService().GetNamespace().GetValue(),
		)
	}
	if len(response.GetServices()) > 0 &&
		response.GetService().GetRevision().GetValue() == "" {
		return nil, fmt.Errorf("catalog returned services without a revision")
	}
	result := &adapteragent.AgentCatalogResponse{
		Revision: response.GetService().GetRevision().GetValue(),
		Services: make([]adapteragent.AgentCatalogService, 0, len(response.GetServices())),
	}
	for _, service := range response.GetServices() {
		if service.GetServiceType() != apiservice.ServiceType_SERVICE_TYPE_AI_AGENT {
			return nil, fmt.Errorf("catalog returned service %q with type %s",
				service.GetName().GetValue(), service.GetServiceType())
		}
		metadataCopy := make(map[string]string, len(service.GetMetadata()))
		for key, value := range service.GetMetadata() {
			metadataCopy[key] = value
		}
		result.Services = append(result.Services, adapteragent.AgentCatalogService{
			Namespace: service.GetNamespace().GetValue(),
			Name:      service.GetName().GetValue(),
			Metadata:  metadataCopy,
		})
	}
	return result, nil
}
