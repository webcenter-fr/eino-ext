#!/usr/bin/env bash
set -euo pipefail

# check_ci_pins.sh — fail if a GitHub Actions workflow references a mutable action.
#
# Every `uses:` entry in .github/workflows/*.yml must be pinned to an immutable
# reference:
#   - a remote action: `<owner>/<repo>[/<path>]@<40-char hex SHA>` (version in a
#     trailing `# vX.Y.Z` comment is optional but recommended);
#   - a container action: `docker://<image>@sha256:<digest>`.
#
# Branch names, tags and short SHAs are mutable: a compromised or retagged
# upstream would run arbitrary code with the workflow's permissions/secrets.
#
# Usage: bash scripts/check_ci_pins.sh [workflow-dir]

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORKFLOW_DIR="${1:-$ROOT/.github/workflows}"

if [[ ! -d "$WORKFLOW_DIR" ]]; then
    echo "no workflow directory at $WORKFLOW_DIR — nothing to check."
    exit 0
fi

FAILED=0
CHECKED=0

for file in "$WORKFLOW_DIR"/*.yml "$WORKFLOW_DIR"/*.yaml; do
    [[ -f "$file" ]] || continue

    # Extract the reference after `uses:` (ignoring comments and quotes).
    while IFS= read -r ref; do
        [[ -n "$ref" ]] || continue
        CHECKED=$((CHECKED + 1))

        if [[ "$ref" == docker://* ]]; then
            if [[ ! "$ref" =~ @sha256:[0-9a-f]{64}$ ]]; then
                echo "$(basename "$file"): docker image is not pinned by digest: $ref" >&2
                FAILED=$((FAILED + 1))
            fi
            continue
        fi

        # Local actions ("./.github/actions/...") are part of this repository.
        if [[ "$ref" == ./* ]]; then
            continue
        fi

        if [[ ! "$ref" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-/]+)?@[0-9a-f]{40}$ ]]; then
            echo "$(basename "$file"): action is not pinned to a full commit SHA: $ref" >&2
            FAILED=$((FAILED + 1))
        fi
    done < <(sed -n 's/^[[:space:]]*-\{0,1\}[[:space:]]*uses:[[:space:]]*//p' "$file" \
        | sed -e 's/[[:space:]]#.*$//' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' \
        | tr -d '"\047')
done

if [[ $FAILED -gt 0 ]]; then
    echo "$FAILED unpinned action reference(s) found." >&2
    exit 1
fi

echo "All $CHECKED workflow action references are pinned."
