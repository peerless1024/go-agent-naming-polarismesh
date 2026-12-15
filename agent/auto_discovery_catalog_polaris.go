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
	"errors"
	"fmt"
	"strings"

	polaris "github.com/polarismesh/polaris-go"
	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
)

type polarisAgentCatalog struct {
	discovery polaris.AgentDiscoveryAPI
}

var _ AgentCatalog = (*polarisAgentCatalog)(nil)

var (
	withCatalogToken = model.WithAgentDiscoveryToken
	catalogToken     = model.AgentDiscoveryTokenFromContext
)

func newPolarisAgentCatalog(sdkContext api.SDKContext) AgentCatalog {
	return &polarisAgentCatalog{discovery: polaris.NewAgentDiscoveryAPIByContext(sdkContext)}
}

func isAgentDiscoveryUnsupportedSDKError(err error) bool {
	var sdkError model.SDKError
	return errors.As(err, &sdkError) &&
		sdkError.ErrorCode() == model.ErrCodeAgentDiscoveryUnsupported
}

func (c *polarisAgentCatalog) DiscoverAgentServices(
	ctx context.Context, namespace string,
) (*AgentCatalogResponse, error) {
	if c == nil || c.discovery == nil {
		return nil, errors.New("polaris agent catalog is not configured")
	}
	if strings.TrimSpace(namespace) == "" {
		return nil, errors.New("agent catalog namespace must not be empty")
	}
	if token, present := CatalogTokenFromContext(ctx); present {
		ctx = model.WithAgentDiscoveryToken(ctx, token)
	}
	response, err := c.discovery.DiscoverAgentServices(
		ctx, &model.DiscoverAgentServicesRequest{Namespace: namespace})
	if err != nil {
		var sdkError model.SDKError
		if errors.As(err, &sdkError) &&
			sdkError.ErrorCode() == model.ErrCodeAgentDiscoveryUnsupported {
			return nil, fmt.Errorf("%w: %v", errAgentDiscoveryUnsupported, err)
		}
		return nil, err
	}
	if response == nil {
		return nil, errors.New("polaris agent catalog returned an empty response")
	}
	services := make([]AgentCatalogService, 0, len(response.Services))
	for _, service := range response.Services {
		metadata := make(map[string]string, len(service.Metadata))
		for key, value := range service.Metadata {
			metadata[key] = value
		}
		services = append(services, AgentCatalogService{
			Namespace: service.Namespace,
			Name:      service.Name,
			Metadata:  metadata,
		})
	}
	return &AgentCatalogResponse{Revision: response.CatalogRevision, Services: services}, nil
}
