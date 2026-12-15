/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package agentchain

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContextRoundTrip(t *testing.T) {
	chain := Context{ID: "chain-1", HopCount: 1, MaxHops: 3}
	require.NoError(t, chain.Validate())

	ctx := WithContext(context.Background(), chain)
	actual, ok := FromContext(ctx)
	require.True(t, ok)
	require.Equal(t, chain, actual)

	header := http.Header{}
	for key, value := range Headers(chain) {
		header.Set(key, value)
	}
	parsed, found, err := ParseHeaders(header)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, chain, parsed)
}

func TestParseHeaders(t *testing.T) {
	_, found, err := ParseHeaders(http.Header{})
	require.NoError(t, err)
	require.False(t, found)

	tests := []http.Header{
		{HeaderChainID: []string{"chain-1"}},
		{HeaderChainID: []string{"chain-1", "chain-2"}, HeaderHopCount: []string{"0"}, HeaderMaxHops: []string{"3"}},
		{HeaderChainID: []string{"chain-1"}, HeaderHopCount: []string{"x"}, HeaderMaxHops: []string{"3"}},
		{HeaderChainID: []string{"chain-1"}, HeaderHopCount: []string{"4"}, HeaderMaxHops: []string{"3"}},
		{HeaderChainID: []string{"chain-1"}, HeaderHopCount: []string{"0"}, HeaderMaxHops: []string{"6"}},
		{HeaderChainID: []string{" chain-1"}, HeaderHopCount: []string{"0"}, HeaderMaxHops: []string{"3"}},
	}
	for _, header := range tests {
		_, found, err = ParseHeaders(header)
		require.Error(t, err)
		require.True(t, found)
	}
}
