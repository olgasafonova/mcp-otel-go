package mcpotel

import (
	"errors"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// ErrorTypeToolError is the error.type value recorded when a tools/call
// result carries isError: true, as the OTel MCP semantic conventions specify.
const ErrorTypeToolError = "tool_error"

// callerErrorCodes are the JSON-RPC codes that mean the caller sent a request
// the receiver could not serve. The OTel MCP semantic conventions say they
// SHOULD NOT be considered errors on the server, while on the client every code
// is an error. Both sides record them in rpc.status_code.
//
// -32002 is the pre-SEP-2164 "Resource not found" code. go-sdk v1.7.0+ sends
// -32602 instead by default, but a peer or MCPGODEBUG setting may still use it.
var callerErrorCodes = map[int64]struct{}{
	jsonrpc.CodeParseError:     {},
	jsonrpc.CodeInvalidRequest: {},
	jsonrpc.CodeMethodNotFound: {},
	jsonrpc.CodeInvalidParams:  {},
	-32002:                     {},
}

// outcome is how a finished call is recorded on its span and metrics.
type outcome struct {
	// errorType is the error.type value. Empty means the call did not fail,
	// so the span status stays Unset.
	errorType string
	// statusCode is the rpc.status_code value: the JSON-RPC error code as a
	// string. Empty when the response carried no JSON-RPC error code.
	statusCode string
	// description is the span status description. It is the only place the
	// RedactError output goes, so a full error message never reaches a metric
	// attribute.
	description string
}

// classifyOutcome decides how a call is recorded, from either surface: a Go
// error from the handler chain, or a tool result carrying IsError. JSON-RPC
// codes in notErrors are recorded without marking the call as failed.
//
// The redact function is never nil: resolve() defaults it to errorTypeName.
func classifyOutcome(result mcp.Result, err error, notErrors map[int64]struct{}, redact func(error) string) outcome {
	if err != nil {
		return classifyError(err, notErrors, redact)
	}
	return classifyToolResult(result, redact)
}

// classifyError handles a Go error. A JSON-RPC error (possibly wrapped) is
// recorded by its code, the same way the SDK finds the code it puts on the
// wire. Any other error is recorded by its Go type name, the closest Go has
// to the "canonical name of the exception" the conventions ask for.
func classifyError(err error, notErrors map[int64]struct{}, redact func(error) string) outcome {
	code := rpcErrorCode(err)
	if code == 0 {
		return outcome{errorType: errorTypeName(err), description: redact(err)}
	}
	statusCode := strconv.FormatInt(code, 10)
	if _, notError := notErrors[code]; notError {
		return outcome{statusCode: statusCode}
	}
	return outcome{errorType: statusCode, statusCode: statusCode, description: redact(err)}
}

// rpcErrorCode returns the code of the JSON-RPC error in err's chain, or 0 if
// there is none. An error whose code is 0 counts as having none.
func rpcErrorCode(err error) int64 {
	var wire *jsonrpc.Error
	if errors.As(err, &wire) && wire != nil {
		return wire.Code
	}
	return 0
}

// classifyToolResult handles a successful JSON-RPC call whose result may
// still report a failure. The go-sdk turns tool handler errors into
// CallToolResult{IsError: true} instead of returning them as Go errors.
// GetError() returns the original error on the server side.
func classifyToolResult(result mcp.Result, redact func(error) string) outcome {
	// ctr is also nil when result is some other type.
	ctr, _ := result.(*mcp.CallToolResult)
	if ctr == nil || !ctr.IsError {
		return outcome{}
	}
	description := ErrorTypeToolError
	if err := ctr.GetError(); err != nil {
		description = redact(err)
	}
	return outcome{errorType: ErrorTypeToolError, description: description}
}

// record applies the outcome to the span and appends its attributes for the
// duration metric. On success it leaves the span status Unset, as the OTel
// rules require ("MUST be left unset if the instrumented operation has ended
// without any errors").
func (o outcome) record(span trace.Span, attrs *[]attribute.KeyValue) {
	if o.statusCode != "" {
		kv := AttrRPCStatusCode.String(o.statusCode)
		span.SetAttributes(kv)
		*attrs = append(*attrs, kv)
	}
	if o.errorType == "" {
		return
	}
	span.SetStatus(codes.Error, o.description)
	kv := AttrErrorType.String(o.errorType)
	span.SetAttributes(kv)
	*attrs = append(*attrs, kv)
}
