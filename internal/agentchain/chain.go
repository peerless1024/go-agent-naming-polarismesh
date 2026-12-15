/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

// Package agentchain carries the trusted A2A Agent delegation chain.
package agentchain

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// HeaderChainID carries the stable identifier of one delegation chain.
	HeaderChainID = "X-Polaris-Agent-Chain-ID"
	// HeaderHopCount carries the number of remote Agent calls already made.
	HeaderHopCount = "X-Polaris-Agent-Hop-Count"
	// HeaderMaxHops carries the most restrictive hop limit seen so far.
	HeaderMaxHops = "X-Polaris-Agent-Max-Hops"
	// MaxHops is the largest hop limit accepted by the adapter.
	MaxHops = 5
	// MaxChainIDRunes bounds the chain identifier carried in HTTP headers.
	MaxChainIDRunes = 128
)

type contextKey struct{}

// Context describes one trusted A2A Agent delegation chain.
type Context struct {
	// ID identifies all calls in the same delegation chain.
	ID string
	// HopCount is the number of remote Agent calls already made.
	HopCount int
	// MaxHops is the most restrictive hop limit seen so far.
	MaxHops int
}

// Validate checks the chain identity and hop budget.
func (c Context) Validate() error {
	if c.ID == "" || strings.TrimSpace(c.ID) != c.ID {
		return errors.New("agent chain id must be non-empty and must not contain surrounding whitespace")
	}
	if utf8.RuneCountInString(c.ID) > MaxChainIDRunes {
		return fmt.Errorf("agent chain id exceeds %d characters", MaxChainIDRunes)
	}
	if c.MaxHops < 1 || c.MaxHops > MaxHops {
		return fmt.Errorf("agent chain max hops must be in 1..%d", MaxHops)
	}
	if c.HopCount < 0 || c.HopCount > c.MaxHops {
		return fmt.Errorf("agent chain hop count %d must be in 0..%d", c.HopCount, c.MaxHops)
	}
	return nil
}

// WithContext returns a context carrying one validated delegation chain.
func WithContext(ctx context.Context, chain Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, contextKey{}, chain)
}

// FromContext returns the delegation chain carried by ctx.
func FromContext(ctx context.Context) (Context, bool) {
	if ctx == nil {
		return Context{}, false
	}
	chain, ok := ctx.Value(contextKey{}).(Context)
	return chain, ok
}

// Headers returns the HTTP headers that propagate one delegation chain.
func Headers(chain Context) map[string]string {
	return map[string]string{
		HeaderChainID:  chain.ID,
		HeaderHopCount: strconv.Itoa(chain.HopCount),
		HeaderMaxHops:  strconv.Itoa(chain.MaxHops),
	}
}

// SetHeaders replaces all case variants of the delegation headers.
func SetHeaders(header http.Header, chain Context) {
	for name, value := range Headers(chain) {
		for key := range header {
			if strings.EqualFold(key, name) {
				delete(header, key)
			}
		}
		header.Set(name, value)
	}
}

// ParseHeaders parses a complete delegation chain from HTTP headers.
func ParseHeaders(header http.Header) (Context, bool, error) {
	values := [][]string{
		headerValues(header, HeaderChainID),
		headerValues(header, HeaderHopCount),
		headerValues(header, HeaderMaxHops),
	}
	present := false
	for _, value := range values {
		if len(value) > 0 {
			present = true
		}
	}
	if !present {
		return Context{}, false, nil
	}
	for _, value := range values {
		if len(value) != 1 || strings.TrimSpace(value[0]) == "" {
			return Context{}, true, errors.New("agent chain headers must contain exactly one non-empty value")
		}
	}
	hopCount, err := strconv.Atoi(values[1][0])
	if err != nil {
		return Context{}, true, fmt.Errorf("invalid agent chain hop count: %w", err)
	}
	maxHops, err := strconv.Atoi(values[2][0])
	if err != nil {
		return Context{}, true, fmt.Errorf("invalid agent chain max hops: %w", err)
	}
	chain := Context{ID: values[0][0], HopCount: hopCount, MaxHops: maxHops}
	if err := chain.Validate(); err != nil {
		return Context{}, true, err
	}
	return chain, true, nil
}

func headerValues(header http.Header, name string) []string {
	var values []string
	for key, current := range header {
		if strings.EqualFold(key, name) {
			values = append(values, current...)
		}
	}
	return values
}
