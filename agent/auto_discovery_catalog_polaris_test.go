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
	"testing"

	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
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
