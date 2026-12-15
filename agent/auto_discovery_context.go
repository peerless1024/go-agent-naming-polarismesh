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
	"crypto/sha256"
	"errors"
	"strings"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"google.golang.org/grpc/metadata"
)

const catalogTokenHeader = "x-polaris-token"

type catalogCredential struct {
	tokenHash [sha256.Size]byte
	perCall   bool
}

func credentialForCatalog(ctx context.Context) catalogCredential {
	_, perCall := catalogToken(ctx)
	token, _ := CatalogTokenFromContext(ctx)
	return catalogCredential{tokenHash: sha256.Sum256([]byte(token)), perCall: perCall}
}

// WithCatalogToken attaches a Polaris catalog credential from a trusted caller
// to a run context. Supply a single token and leave x-polaris-token out of
// outgoing gRPC metadata. The default invoker requires a ContextInstanceLister
// for caller-specific credentials.
func WithCatalogToken(ctx context.Context, token string) context.Context {
	return withCatalogToken(ctx, token)
}

func callerCatalogToken(ctx context.Context, outgoing metadata.MD) (string, bool, error) {
	if _, found := outgoing[catalogTokenHeader]; found {
		return "", false, model.NewSDKError(model.ErrCodeAPIInvalidArgument, nil,
			"set the Polaris catalog credential with agent.WithCatalogToken")
	}
	token, present := catalogToken(ctx)
	if present && !validCatalogToken(token) {
		return "", false, model.NewSDKError(model.ErrCodeAPIInvalidArgument, nil,
			"Polaris catalog token must contain only visible ASCII characters")
	}
	return token, present, nil
}

func validCatalogToken(token string) bool {
	for i := 0; i < len(token); i++ {
		if token[i] <= ' ' || token[i] >= 0x7f {
			return false
		}
	}
	return token != ""
}

func (d *AutoDiscovery) boundedCatalogContext(
	ctx context.Context,
) (context.Context, context.CancelFunc, error) {
	bounded, cancel := d.withRequestTimeout(ctx)
	if err := bounded.Err(); err != nil {
		cancel()
		return nil, nil, err
	}
	outgoing, _ := metadata.FromOutgoingContext(bounded)
	token, present, err := callerCatalogToken(bounded, outgoing)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	if d.catalogContext != nil {
		provided, err := d.catalogContext(bounded)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		if provided == nil {
			cancel()
			return nil, nil, errors.New("catalog context provider returned a nil context")
		}
		providedMD, hasMetadata := metadata.FromOutgoingContext(provided)
		providedToken, providedPresent, err := callerCatalogToken(provided, providedMD)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		if present && providedPresent && token != providedToken {
			cancel()
			return nil, nil, model.NewSDKError(model.ErrCodeAPIInvalidArgument, nil,
				"conflicting Polaris catalog credentials")
		}
		if providedPresent {
			token, present = providedToken, true
		}
		if hasMetadata {
			bounded = metadata.NewOutgoingContext(bounded, providedMD)
		}
		if err := provided.Err(); err != nil {
			cancel()
			return nil, nil, err
		}
		if deadline, ok := provided.Deadline(); ok {
			nextCtx, nextCancel := context.WithDeadline(bounded, deadline)
			parentCancel := cancel
			cancel = func() {
				nextCancel()
				parentCancel()
			}
			bounded = nextCtx
		}
	}
	if err := bounded.Err(); err != nil {
		cancel()
		return nil, nil, err
	}
	if present {
		bounded = WithCatalogToken(bounded, token)
	}
	bounded, err = d.withConfiguredCatalogToken(bounded)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return bounded, cancel, nil
}

type configuredCatalogTokenKey struct{}

func (d *AutoDiscovery) withConfiguredCatalogToken(ctx context.Context) (context.Context, error) {
	if _, present := catalogToken(ctx); present {
		return ctx, nil
	}
	token := strings.TrimSpace(d.runtime.Config().PolarisToken)
	if token == "" {
		return ctx, nil
	}
	if !validCatalogToken(token) {
		return nil, model.NewSDKError(model.ErrCodeAPIInvalidArgument, nil,
			"Polaris catalog token must contain only visible ASCII characters")
	}
	return context.WithValue(ctx, configuredCatalogTokenKey{}, token), nil
}

// CatalogTokenFromContext returns the effective Polaris catalog token for a
// custom catalog or context-aware instance lister.
func CatalogTokenFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	if token, present := catalogToken(ctx); present {
		return token, true
	}
	token, present := ctx.Value(configuredCatalogTokenKey{}).(string)
	return token, present
}

// requiresContextLister ensures that we pass a catalog credential only to an
// instance lister that can use it. The built-in consumer uses the same SDK
// configuration as its catalog, unless the runtime supplies a different token.
func (r *Runtime) requiresContextLister(ctx context.Context, lister api.SDKOwner) bool {
	if _, callerToken := catalogToken(ctx); callerToken {
		return true
	}
	token, ok := CatalogTokenFromContext(ctx)
	if !ok {
		return false
	}
	if lister == nil {
		return true
	}
	sdkCtx := lister.SDKContext()
	if sdkCtx == nil {
		return true
	}
	r.stateMu.RLock()
	catalogSDK := r.sdkContext
	r.stateMu.RUnlock()
	cfg := sdkCtx.GetConfig()
	return sdkCtx != catalogSDK || cfg == nil || cfg.GetGlobal().GetServerConnector().GetToken() != token
}
