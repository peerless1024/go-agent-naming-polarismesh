//go:build polaris_agent_discovery

/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package agent

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/config"
	"github.com/polarismesh/polaris-go/pkg/model"
	apimodel "github.com/polarismesh/specification/source/go/api/v1/model"
	apiservice "github.com/polarismesh/specification/source/go/api/v1/service_manage"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type fakePolarisAgentDiscovery struct {
	request  *model.DiscoverAgentServicesRequest
	response *model.DiscoverAgentServicesResponse
	err      error
}

func (f *fakePolarisAgentDiscovery) DiscoverAgentServices(
	_ context.Context, request *model.DiscoverAgentServicesRequest,
) (*model.DiscoverAgentServicesResponse, error) {
	f.request = request
	return f.response, f.err
}

func TestPolarisAgentCatalogConvertsSDKResponse(t *testing.T) {
	metadata := map[string]string{"key": "value"}
	discovery := &fakePolarisAgentDiscovery{response: &model.DiscoverAgentServicesResponse{
		CatalogRevision: "revision-1",
		Services: []model.AgentServiceSummary{{
			Namespace: "Production",
			Name:      "billing-refunds",
			Type:      model.ServiceTypeAIAgent,
			Metadata:  metadata,
		}},
	}}
	catalog := &polarisAgentCatalog{discovery: discovery}

	response, err := catalog.DiscoverAgentServices(context.Background(), "Production")
	require.NoError(t, err)
	require.Equal(t, "Production", discovery.request.Namespace)
	require.Equal(t, "revision-1", response.Revision)
	require.Len(t, response.Services, 1)
	require.Equal(t, "billing-refunds", response.Services[0].Name)
	metadata["key"] = "changed"
	require.Equal(t, "value", response.Services[0].Metadata["key"])
}

func TestPolarisAgentCatalogMarksUnsupportedSDK(t *testing.T) {
	catalog := &polarisAgentCatalog{discovery: &fakePolarisAgentDiscovery{
		err: model.NewSDKError(model.ErrCodeAgentDiscoveryUnsupported, nil, "unsupported"),
	}}
	_, err := catalog.DiscoverAgentServices(context.Background(), "Production")
	require.ErrorIs(t, err, errAgentDiscoveryUnsupported)
}

func TestUnsupportedSDKErrorCanUseStaticFallback(t *testing.T) {
	err := model.NewSDKError(model.ErrCodeAgentDiscoveryUnsupported, nil, "unsupported")
	require.True(t, isAgentDiscoveryUnsupportedSDKError(err))
	require.True(t, canFallbackCatalogError(err))
}

type polarisCatalogTestServer struct {
	apiservice.UnimplementedPolarisGRPCServer
}

func (*polarisCatalogTestServer) Discover(stream apiservice.PolarisGRPC_DiscoverServer) error {
	req, err := stream.Recv()
	if err != nil {
		return err
	}
	if req.GetType() != apiservice.DiscoverRequest_SERVICES {
		return status.Error(codes.Unimplemented, "fixture only serves Agent discovery")
	}
	headers, _ := metadata.FromIncomingContext(stream.Context())
	tokens := headers.Get(catalogTokenHeader)
	if len(tokens) != 1 || tokens[0] != "caller-token" {
		return status.Error(codes.Unauthenticated, "expected one caller credential")
	}
	return stream.Send(&apiservice.DiscoverResponse{
		Code: wrapperspb.UInt32(uint32(apimodel.Code_ExecuteSuccess)),
		Type: apiservice.DiscoverResponse_SERVICES,
		Service: &apiservice.Service{
			Namespace: req.GetService().GetNamespace(),
		},
	})
}

func TestPolarisAgentCatalogUsesSDKCallerToken(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	apiservice.RegisterPolarisGRPCServer(server, &polarisCatalogTestServer{})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	cfg := config.NewDefaultConfiguration([]string{listener.Addr().String()})
	cfg.GetGlobal().GetAPI().SetTimeout(2 * time.Second)
	cfg.GetGlobal().GetServerConnector().SetToken("sdk-token")
	sdk, err := api.InitContextByConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(sdk.Destroy)
	ctx := WithCatalogToken(context.Background(), "caller-token")
	catalog := newPolarisAgentCatalog(sdk)
	result, err := catalog.DiscoverAgentServices(ctx, "Production")
	require.NoError(t, err)
	require.Empty(t, result.Services)
}
