// Package mcpotel provides OpenTelemetry instrumentation middleware for MCP servers
// built with the official go-sdk.
//
// It follows the OpenTelemetry semantic conventions for MCP:
// https://opentelemetry.io/docs/specs/semconv/gen-ai/mcp/
package mcpotel

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
)

// Attribute keys following OTel MCP semantic conventions.
const (
	// AttrMCPMethodName is the MCP method being called (e.g., "tools/call").
	AttrMCPMethodName = attribute.Key("mcp.method.name")

	// AttrMCPSessionID identifies the MCP session. Recorded on spans only: on a
	// metric, every new session would add a series.
	AttrMCPSessionID = attribute.Key("mcp.session.id")

	// AttrMCPResourceURI is the URI of the resource being read.
	AttrMCPResourceURI = attribute.Key("mcp.resource.uri")

	// AttrGenAIToolName is the name of the tool being called.
	AttrGenAIToolName = attribute.Key("gen_ai.tool.name")

	// AttrGenAIPromptName is the name of the prompt being retrieved.
	AttrGenAIPromptName = attribute.Key("gen_ai.prompt.name")

	// AttrErrorType classifies the error. Set only when the call failed.
	AttrErrorType = attribute.Key("error.type")

	// AttrRPCStatusCode is the JSON-RPC error code from the response, as a
	// string (e.g., "-32602"). Set whenever the response carried one, including
	// the caller-error codes that leave a server span's status Unset.
	AttrRPCStatusCode = attribute.Key("rpc.status_code")
)

// instrumentationName is the OTel instrumentation scope name for this package.
const instrumentationName = "github.com/olgasafonova/mcp-otel-go/mcpotel"

// extractTarget returns the target identifier for a given MCP method based on
// the request parameters. For tools/call it returns the tool name, for
// resources/read the URI, and for prompts/get the prompt name.
func extractTarget(method string, req mcp.Request) string {
	// isNilRef rather than `== nil`: a request that arrived with no params
	// yields a typed nil, and the field reads below would dereference it.
	params := req.GetParams()
	if isNilRef(params) {
		return ""
	}

	switch method {
	case "tools/call":
		return toolName(params)
	case "resources/read":
		if p, ok := params.(*mcp.ReadResourceParams); ok {
			return p.URI
		}
	case "prompts/get":
		if p, ok := params.(*mcp.GetPromptParams); ok {
			return p.Name
		}
	}
	return ""
}

// toolName extracts the tool name from tools/call params. The server-side
// middleware receives CallToolParamsRaw (raw JSON arguments), while
// client-side middleware receives CallToolParams. Both have a Name field.
func toolName(params mcp.Params) string {
	switch p := params.(type) {
	case *mcp.CallToolParamsRaw:
		return p.Name
	case *mcp.CallToolParams:
		return p.Name
	}
	return ""
}

// displayedTarget applies URI redaction for resource reads. The redact
// function is never nil: resolve() defaults it to URISchemeOnly.
func displayedTarget(method, target string, redact func(string) string) string {
	if method == "resources/read" && target != "" {
		return redact(target)
	}
	return target
}

// spanName builds the span name following the convention: "{method} {target}".
// If no target is available, the span name is just the method.
func spanName(method, target string) string {
	if target == "" {
		return method
	}
	return method + " " + target
}

// appendTargetAttrs appends the method-specific OTel attribute directly to the
// caller's slice, avoiding an intermediate allocation.
func appendTargetAttrs(attrs *[]attribute.KeyValue, method, target string) {
	if target == "" {
		return
	}

	switch method {
	case "tools/call":
		*attrs = append(*attrs, AttrGenAIToolName.String(target))
	case "resources/read":
		*attrs = append(*attrs, AttrMCPResourceURI.String(target))
	case "prompts/get":
		*attrs = append(*attrs, AttrGenAIPromptName.String(target))
	}
}
