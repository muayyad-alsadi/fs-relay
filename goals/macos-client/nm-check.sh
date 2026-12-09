#!/usr/bin/env bash
# usage: nm-check.sh <binary-built-without--s>
# Prints "<size> <symbol>" for the T0 hot symbols, or "ABSENT <symbol>".
# The binary must keep its symbol table: build with -trimpath and no -s.
set -euo pipefail
bin=${1:?usage: nm-check.sh BINARY}
syms=(
  'main.route'
  'main.spliceCeiling'
  'main.(*handle).Read'
  'main.(*handle).readPipe'
  'main.(*handle).readBuf'
  'main.(*node).Lookup'
  'main.(*dirHandle).Lookup'
  'main.(*node).Statfs'
  'fs-relay/internal/client.spliceMove'
  'fs-relay/internal/client.(*Raw).ReadToPipe'
)
tab=$(go tool nm -size "$bin")
for s in "${syms[@]}"; do
  line=$(awk -v s="$s" '$3 ~ /^[Tt]$/ && $4 == s {print $2, $4}' <<<"$tab" | head -1)
  if [ -n "$line" ]; then echo "$line"; else echo "ABSENT $s"; fi
done
