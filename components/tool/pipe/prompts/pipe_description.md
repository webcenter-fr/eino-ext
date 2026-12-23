
** General Purpose **
It runs an ordered pipeline of steps in a single tool call, piping each step's stdout into the next step's input, without returning to you between steps. Use it to filter or pre-process a large result (e.g. with `grep`, `head`, `jq`) before it reaches you, or to normalize shell output into JSON that another tool consumes.

** Steps **
Each step sets exactly one of:
- `shell`: `{ "command": ["grep", "error"] }` — runs the command in the isolated Dagger sandbox. The previous step's stdout is piped to the command's stdin.
- `tool`: `{ "name": "my_reader", "args": { ... } }` — invokes a registered tool. If `args` is omitted, the previous step's stdout is passed verbatim as the tool's raw JSON arguments, so the previous step MUST emit valid JSON for that tool. If there is no previous step (or it produced no output), an empty JSON object (`{}`) is passed.

** IMPORTANT RULES **
- Steps run in order; the final step's output is the tool result.
- A shell step that exits non-zero aborts the pipeline and reports the exit code and stderr.
- Shell commands matching a known destructive pattern (e.g. 'rm', 'kill', 'shutdown') are automatically blocked.
- Every step is classified. A pipeline whose steps are all read-only (`ls`, `cat`, `grep`, `jq`, `find` without `-delete`, …) runs directly, with no dry-run and no confirmation.
- A pipeline with at least one gated step (a mutating or networked shell command, or a `tool` step naming a write tool) is gated as a whole:
  1. Call the pipeline with `dryRun: true`. The preview reports `"gated": true` and the indices of the gated steps in `gatedSteps`, and no step is executed.
  2. Show the preview to the user, then re-call the exact same pipeline with `confirmed: true`.
  3. The host application must additionally authorize the whole pipeline; without that approval the call fails closed with a safety-gate error. Do not retry in a loop — report the denial.
- Once the pipeline is authorized, a write `tool` step does not need its own `confirmed` flag in `args`: the approval covers the full pipeline, including each step's command and arguments.

** Output **
It returns the final step's output as a string. When streamed, the result is emitted line by line.
