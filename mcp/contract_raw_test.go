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
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	trpcmcp "trpc.group/trpc-go/trpc-mcp-go"
)

type rawCatalogConnector struct {
	fakeConnector
	pages map[trpcmcp.Cursor]json.RawMessage
}

func (*rawCatalogConnector) ServerCapabilities() (trpcmcp.ServerCapabilities, bool) {
	return trpcmcp.ServerCapabilities{Tools: &trpcmcp.ToolsCapability{}}, true
}

func (c *rawCatalogConnector) ListToolsRaw(_ context.Context, req *trpcmcp.ListToolsRequest) (json.RawMessage, error) {
	return c.pages[req.Params.Cursor], nil
}

func TestCollectContractRawToolCatalog(t *testing.T) {
	cfg := testConfig()
	catalog := &rawCatalogConnector{pages: map[trpcmcp.Cursor]json.RawMessage{
		"":     json.RawMessage(`{"tools":[{"name":"numbers","annotations":{"readOnlyHint":true},"inputSchema":{"type":"object","properties":{"number":{"type":"number","exclusiveMinimum":9007199254740993}}},"outputSchema":{"type":"object","properties":{"number":{"exclusiveMaximum":7}}}}],"nextCursor":"next"}`),
		"next": json.RawMessage(`{"tools":[{"name":"array","inputSchema":{"type":"object","properties":{"array":{"type":"array","items":false},"optional":{"type":["string","null"]}},"required":["array","optional"]}}]}`),
	}}
	connector := manageConnector(catalog, cfg.Timeout)
	t.Cleanup(func() { require.NoError(t, connector.Close()) })
	contract, err := collectContract(context.Background(), connector, cfg, true)
	require.NoError(t, err)
	require.Len(t, contract.ServiceFeatures, 2)
	require.Equal(t, "array", contract.ServiceFeatures[0].Name)
	require.Contains(t, contract.ServiceFeatures[0].Content, `"items":false`)
	require.Contains(t, contract.ServiceFeatures[0].Content, `"type":["string","null"]`)
	require.Equal(t, "numbers", contract.ServiceFeatures[1].Name)
	require.Contains(t, contract.ServiceFeatures[1].Content, `"exclusiveMinimum":9007199254740993`)
	require.Contains(t, contract.ServiceFeatures[1].Content, `"exclusiveMaximum":7`)
	require.Contains(t, contract.ServiceFeatures[1].Content, `"readOnlyHint":true`)

	catalog.pages["next"] = json.RawMessage(`{"tools":[{"inputSchema":{"required":["array","optional"],"properties":{"optional":{"type":["string","null"]},"array":{"items":false,"type":"array"}},"type":"object"},"name":"array"}]}`)
	reordered, err := collectContract(context.Background(), connector, cfg, true)
	require.NoError(t, err)
	require.Equal(t, contract.ContentDigest, reordered.ContentDigest, "object key order does not affect the digest")

	catalog.pages["next"] = json.RawMessage(`{"tools":[{"name":"array","inputSchema":{"type":"object","properties":{"array":{"type":"array","items":false},"optional":{"type":["string","null"]}},"required":["optional","array"]}}]}`)
	reordered, err = collectContract(context.Background(), connector, cfg, true)
	require.NoError(t, err)
	require.NotEqual(t, contract.ContentDigest, reordered.ContentDigest, "array element order is preserved in the digest")
}

func TestCollectContractRejectsIncompleteRawToolCatalog(t *testing.T) {
	for _, test := range []struct {
		name, page, nextPage, errorText string
	}{
		{name: "missing array", page: `{}`, errorText: "missing its tools array"},
		{name: "bad declaration", page: `{"tools":[{"name":"first","inputSchema":{"type":"object"}},null]}`, errorText: "missing its name"},
		{name: "missing input schema", page: `{"tools":[{"name":"tool"}]}`, errorText: "inputSchema"},
		{name: "null input schema", page: `{"tools":[{"name":"tool","inputSchema":null}]}`, errorText: "inputSchema"},
		{name: "boolean input schema", page: `{"tools":[{"name":"tool","inputSchema":false}]}`, errorText: "inputSchema"},
		{name: "missing schema type", page: `{"tools":[{"name":"tool","inputSchema":{}}]}`, errorText: "inputSchema"},
		{name: "array schema type", page: `{"tools":[{"name":"tool","inputSchema":{"type":["object"]}}]}`, errorText: "inputSchema"},
		{name: "wrong schema type", page: `{"tools":[{"name":"tool","inputSchema":{"type":"string"}}]}`, errorText: "inputSchema"},
		{name: "null output schema", page: `{"tools":[{"name":"tool","inputSchema":{"type":"object"},"outputSchema":null}]}`, errorText: "outputSchema"},
		{name: "non-object output schema", page: `{"tools":[{"name":"tool","inputSchema":{"type":"object"},"outputSchema":{"type":"array"}}]}`, errorText: "outputSchema"},
		{name: "duplicate name", page: `{"tools":[{"name":"same","inputSchema":{"type":"object"}}],"nextCursor":"next"}`,
			nextPage: `{"tools":[{"name":"same","inputSchema":{"type":"object"}}]}`, errorText: "duplicate"},
		{name: "repeated cursor", page: `{"tools":[{"name":"first","inputSchema":{"type":"object"}}],"nextCursor":"next"}`,
			nextPage: `{"tools":[],"nextCursor":"next"}`, errorText: "current cursor repeatedly"},
		{name: "description length", page: fmt.Sprintf(`{"tools":[{"name":"tool","inputSchema":{"type":"object"},"description":%q}]}`,
			strings.Repeat("测", maxContractFeatureDescriptionRunes+1)), errorText: "description exceeds"},
		{name: "name length", page: fmt.Sprintf(`{"tools":[{"name":%q,"inputSchema":{"type":"object"}}]}`,
			strings.Repeat("测", model.MaxMetadataKeyRunes+1)), errorText: "name exceeds"},
		{name: "content byte length", page: fmt.Sprintf(`{"tools":[{"name":"tool","inputSchema":{"type":"object"},"extension":%q}]}`,
			strings.Repeat("测", maxContractFeatureContentBytes/3+1)), errorText: "content exceeds"},
	} {
		t.Run(test.name, func(t *testing.T) {
			connector := &rawCatalogConnector{pages: map[trpcmcp.Cursor]json.RawMessage{
				"": json.RawMessage(test.page), "next": json.RawMessage(test.nextPage),
			}}
			contract, err := collectContract(context.Background(), connector, testConfig(), true)
			require.ErrorContains(t, err, test.errorText)
			require.Nil(t, contract)
		})
	}
}

func TestCollectContractKeepsManualToolCompatibility(t *testing.T) {
	connector := &rawCatalogConnector{pages: map[trpcmcp.Cursor]json.RawMessage{
		"": json.RawMessage(`{"tools":[{"name":"tool"}]}`),
	}}
	contract, err := CollectContract(context.Background(), connector, testConfig())
	require.NoError(t, err)
	require.Len(t, contract.ServiceFeatures, 1)
}

func TestCollectContractRequiresRawToolsFromAutomaticConnector(t *testing.T) {
	contract, err := collectContract(context.Background(), &fakeConnector{}, testConfig(), true)
	require.ErrorIs(t, err, errRawToolsUnsupported)
	require.Nil(t, contract)
}
