#!/usr/bin/env bash
set -euo pipefail

# Compatibility entrypoint. Copy only: committing or publishing the destination
# repository is a separate, explicitly authorized action.
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
exec just --justfile "$ROOT_DIR/justfile" --working-directory "$ROOT_DIR" update-schema
