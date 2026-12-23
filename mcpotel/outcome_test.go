package mcpotel

import (
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func wireErr(code int64) error {
	return &jsonrpc.Error{Code: code, Message: "user@example.com not allowed"}
}

func TestClassifyOutcome(t *testing.T) {
	toolErr := &mcp.CallToolResult{IsError: true}
	toolErrWithCause := &mcp.CallToolResult{IsError: true}
	toolErrWithCause.SetError(errors.New("db down"))

	tests := []struct {
		name   string
		result mcp.Result
		err    error
		want   outcome
	}{
		{"success", &mcp.CallToolResult{}, nil, outcome{}},
		{"non-tool result", &mcp.ListToolsResult{}, nil, outcome{}},
		{"nil result", nil, nil, outcome{}},
		{"typed nil tool result", (*mcp.CallToolResult)(nil), nil, outcome{}},

		{"tool error, no cause", toolErr, nil,
			outcome{errorType: "tool_error", description: "tool_error"}},
		{"tool error with cause", toolErrWithCause, nil,
			outcome{errorType: "tool_error", description: "*errors.errorString"}},

		// The five caller-error codes: recorded, but not errors on the server.
		{"parse error", nil, wireErr(-32700), outcome{statusCode: "-32700"}},
		{"invalid request", nil, wireErr(-32600), outcome{statusCode: "-32600"}},
		{"method not found", nil, wireErr(-32601), outcome{statusCode: "-32601"}},
		{"invalid params", nil, wireErr(-32602), outcome{statusCode: "-32602"}},
		{"legacy resource not found", nil, wireErr(-32002), outcome{statusCode: "-32002"}},

		// Any other code is an error, recorded by code.
		{"internal error", nil, wireErr(-32603), outcome{
			errorType: "-32603", statusCode: "-32603", description: "*jsonrpc2.WireError"}},
		{"MCP-reserved code", nil, wireErr(-32042), outcome{
			errorType: "-32042", statusCode: "-32042", description: "*jsonrpc2.WireError"}},

		// Wrapped the way go-sdk wraps ErrInvalidParams: the code is still found.
		{"wrapped caller code", nil, fmt.Errorf("%w: bad args", wireErr(-32602)),
			outcome{statusCode: "-32602"}},
		{"wrapped error code", nil, fmt.Errorf("handler: %w", wireErr(-32603)), outcome{
			errorType: "-32603", statusCode: "-32603", description: "*fmt.wrapError"}},

		// No JSON-RPC code: Go type name, no rpc.status_code.
		{"plain error", nil, errors.New("boom"),
			outcome{errorType: "*errors.errorString", description: "*errors.errorString"}},
		{"code 0", nil, wireErr(0),
			outcome{errorType: "*jsonrpc2.WireError", description: "*jsonrpc2.WireError"}},
		{"typed nil JSON-RPC error", nil, (*jsonrpc.Error)(nil),
			outcome{errorType: "*jsonrpc2.WireError", description: "*jsonrpc2.WireError"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyOutcome(tc.result, tc.err, serverSide.notErrors, errorTypeName)
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// On the client every code is an error, including the ones the server excuses.
func TestClassifyOutcome_ClientCountsEveryCode(t *testing.T) {
	for code := range callerErrorCodes {
		text := strconv.FormatInt(code, 10)
		want := outcome{errorType: text, statusCode: text, description: "*jsonrpc2.WireError"}
		if got := classifyOutcome(nil, wireErr(code), clientSide.notErrors, errorTypeName); got != want {
			t.Errorf("%s: got %+v, want %+v", text, got, want)
		}
	}
}

// RedactError reaches only the description, never error.type.
func TestClassifyOutcome_RedactOnlyInDescription(t *testing.T) {
	got := classifyOutcome(nil, wireErr(-32603), serverSide.notErrors, ErrorMessageFull)
	if got.errorType != "-32603" {
		t.Errorf("errorType: got %q, want %q", got.errorType, "-32603")
	}
	if got.description != "user@example.com not allowed" {
		t.Errorf("description: got %q", got.description)
	}
}
