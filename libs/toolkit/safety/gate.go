package safety

import (
	"context"
	"encoding/json"

	"emperror.dev/errors"
)

// GateParams represents the DryRun and Confirmed fields that every write tool
// params struct must include. The middleware extracts these from the raw JSON
// arguments before passing them to the tool.
type GateParams struct {
	DryRun    bool `json:"dryRun"`
	Confirmed bool `json:"confirmed"`
}

// ExtractGateParams extracts DryRun and Confirmed from a raw JSON params string.
// Unknown fields are ignored; missing boolean fields default to false.
func ExtractGateParams(rawJSON string) (GateParams, error) {
	var gp GateParams
	if err := json.Unmarshal([]byte(rawJSON), &gp); err != nil {
		return GateParams{}, errors.Wrap(err, "failed to parse gate params")
	}
	return gp, nil
}

// NewWriteToolSet builds the set of write-tool names consumed by
// ShouldGateWithAuthorization (and by the safety middleware). It deduplicates
// the given names; the returned map is read-only by convention.
func NewWriteToolSet(names []string) map[string]bool {
	writeTools := make(map[string]bool, len(names))
	for _, name := range names {
		writeTools[name] = true
	}
	return writeTools
}

// ShouldGateWithAuthorization checks whether a write tool call may proceed,
// authorizing real execution from the context instead of trusting the
// model-supplied Confirmed field.
//
// Rules, evaluated in order:
//  1. Read-only tool (not in writeTools) -> allow.
//  2. Otherwise delegate to GateExecution, which applies the dry-run,
//     confirmation, context-grant and host-authorizer rules.
//
// ctx and args are passed through to the authorizer untouched and are only
// dereferenced by the authorizer. writeTools is the set of write-tool names
// (build it with NewWriteToolSet from Config.WriteToolNames).
func ShouldGateWithAuthorization(
	ctx context.Context, toolName string, writeTools map[string]bool,
	gp GateParams, args json.RawMessage, auth ExecutionAuthorizer,
) error {
	if !writeTools[toolName] {
		return nil // read-only tool, no gate required
	}
	_, err := GateExecution(ctx, toolName, gp, args, auth)
	return err
}

// GateExecution enforces the dry-run/confirmed + host-authorization gate for a
// conditionally-gated tool (e.g. shell_exec, pipe_exec) that is NOT in the
// middleware's WriteToolNames set. Rules, in order:
//  1. gp.DryRun -> return ctx unchanged, nil (previews never touch the backend).
//  2. !gp.Confirmed -> ErrGateRequired.
//  3. ExecutionAuthorizedFor(ctx, toolName) -> return ctx unchanged, nil
//     (the safety middleware or the host already granted this tool name).
//  4. auth == nil -> ErrExecutionNotAuthorized (fail closed).
//  5. auth.AuthorizeExecute(ctx, toolName, args) != nil -> wrapped error.
//  6. otherwise -> return WithExecutionAuthorized(ctx, toolName), nil.
//
// args is passed to the authorizer untouched; hosts SHOULD bind approval to a
// hash of args + call ID + TTL (the args contain the exact argv / pipeline).
func GateExecution(
	ctx context.Context, toolName string, gp GateParams,
	args json.RawMessage, auth ExecutionAuthorizer,
) (context.Context, error) {
	if gp.DryRun {
		return ctx, nil // dry-run is always allowed
	}
	if !gp.Confirmed {
		return ctx, ErrGateRequired
	}
	if ExecutionAuthorizedFor(ctx, toolName) {
		return ctx, nil // already granted by the middleware or the host
	}
	// Real execution: require host authorization.
	if auth == nil {
		return ctx, ErrExecutionNotAuthorized
	}
	if err := auth.AuthorizeExecute(ctx, toolName, args); err != nil {
		return ctx, errors.Wrapf(err, "execution of tool %q was not authorized by the host authorizer", toolName)
	}
	return WithExecutionAuthorized(ctx, toolName), nil
}

// ErrGateRequired is returned when a write tool is called without dry-run or confirmation.
var ErrGateRequired = errors.New(
	"SAFETY GATE: This is a write operation. You must first call this tool with dryRun=true, show the result to the user, and then re-call with confirmed=true after user approval.",
)

// DryRunGuidance is appended to tool outputs during dry-run mode to instruct
// the LLM to present the preview to the user and request confirmation before
// re-calling with confirmed=true. It is shared by the safety middleware and
// the MCP server adapter so both surfaces emit the same guidance text.
const DryRunGuidance = "\n\nDRY-RUN RESULT: This is a preview of what would happen. Show this to the user and ask for confirmation before re-calling with confirmed=true."
