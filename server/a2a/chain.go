/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package a2a

import (
	"net/http"

	a2aprotocolserver "trpc.group/trpc-go/trpc-a2a-go/v2/server"
	a2aserver "trpc.group/trpc-go/trpc-agent-go/server/a2a/v1"
	"trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/agentchain"
)

// ChainRequestVerifier authenticates the upstream request before chain headers are trusted.
type ChainRequestVerifier func(request *http.Request) error

// ChainMiddlewareOptions configures trusted A2A delegation-chain propagation.
type ChainMiddlewareOptions struct {
	// Require rejects requests that do not carry a complete delegation chain.
	Require bool
	// Verify authenticates the upstream caller before its chain headers are trusted.
	Verify ChainRequestVerifier
}

type chainMiddleware struct {
	options ChainMiddlewareOptions
}

var _ a2aprotocolserver.Middleware = (*chainMiddleware)(nil)

// NewChainMiddleware creates middleware that validates and propagates delegation-chain headers.
func NewChainMiddleware(options ChainMiddlewareOptions) a2aprotocolserver.Middleware {
	return &chainMiddleware{options: options}
}

// WithChainContext installs trusted delegation-chain middleware on an A2A server.
func WithChainContext(options ChainMiddlewareOptions) a2aserver.Option {
	return a2aserver.WithExtraA2AOptions(
		a2aprotocolserver.WithMiddleware(NewChainMiddleware(options)),
	)
}

func (m *chainMiddleware) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if m.options.Require && m.options.Verify == nil {
			http.Error(writer, "Agent delegation chain verifier is not configured",
				http.StatusInternalServerError)
			return
		}
		if m.options.Verify != nil {
			if err := m.options.Verify(request); err != nil {
				http.Error(writer, "unauthorized Agent delegation chain", http.StatusUnauthorized)
				return
			}
		}
		chain, found, err := agentchain.ParseHeaders(request.Header)
		if m.options.Verify == nil && found {
			http.Error(writer, "unverified Agent delegation chain", http.StatusUnauthorized)
			return
		}
		if err != nil {
			http.Error(writer, "invalid Agent delegation chain", http.StatusBadRequest)
			return
		}
		if !found {
			if m.options.Require {
				http.Error(writer, "missing Agent delegation chain", http.StatusBadRequest)
				return
			}
			next.ServeHTTP(writer, request)
			return
		}
		next.ServeHTTP(writer, request.WithContext(agentchain.WithContext(request.Context(), chain)))
	})
}
