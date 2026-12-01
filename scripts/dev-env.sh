#!/usr/bin/env bash
# Общее окружение для сборки и проверок Bellhop.
# Кэши Go лежат внутри репозитория (.cache/), потому что системные
# ~/.cache и /var/tmp в песочнице только для чтения, а /tmp не переживает
# вызов команды. Источник: `source scripts/dev-env.sh`.

BELLHOP_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BELLHOP_CACHE="$BELLHOP_ROOT/.cache"

export PATH="/usr/local/go/bin:$PATH"
export GOCACHE="$BELLHOP_CACHE/go-build"
export GOMODCACHE="$BELLHOP_CACHE/gomod"
export GOPATH="$BELLHOP_CACHE/gopath"
export GOLANGCI_LINT_CACHE="$BELLHOP_CACHE/golangci"
export PATH="$GOPATH/bin:$PATH"

mkdir -p "$GOCACHE" "$GOMODCACHE" "$GOPATH" "$GOLANGCI_LINT_CACHE"
