#!/usr/bin/env bash
# Spec and config parse check (TASK-002.1). Every *.json, *.yaml and *.yml
# under spec/ and config/ must parse, when python3 or ruby is available.
# Schema validation, examples, OpenAPI checks and conformance vectors are Go
# tests (go test ./spec/ ./config/ ./core/...), run by .todo/check.sh.
set -eu
cd "$(dirname "$0")/.."

json_parser=""
if python3 -c 'import json' 2>/dev/null; then
  json_parser=python3
elif ruby -rjson -e 'true' 2>/dev/null; then
  json_parser=ruby
fi

json_files=0
if [ -n "$json_parser" ]; then
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    if [ "$json_parser" = python3 ]; then
      python3 -m json.tool "$f" > /dev/null
    else
      ruby -rjson -e 'JSON.parse(File.read(ARGV[0]))' "$f"
    fi
    echo "ok json: $f"
    json_files=$((json_files + 1))
  done < <(find spec config -type f -name '*.json' 2>/dev/null || true)
  if [ "$json_files" -eq 0 ]; then
    echo "no JSON files under spec/ or config/"
  fi
else
  echo "no JSON parser available (python3 json / ruby missing): JSON parse skipped"
fi

yaml_parser=""
if python3 -c 'import yaml' 2>/dev/null; then
  yaml_parser=python3
elif ruby -ryaml -e 'true' 2>/dev/null; then
  yaml_parser=ruby
fi

yaml_files=0
if [ -n "$yaml_parser" ]; then
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    if [ "$yaml_parser" = python3 ]; then
      python3 -c 'import sys,yaml; yaml.safe_load(open(sys.argv[1]))' "$f"
    else
      ruby -ryaml -e 'YAML.load_file(ARGV[0])' "$f"
    fi
    echo "ok yaml: $f"
    yaml_files=$((yaml_files + 1))
  done < <(find spec config -type f \( -name '*.yaml' -o -name '*.yml' \) 2>/dev/null || true)
  if [ "$yaml_files" -eq 0 ]; then
    echo "no YAML files under spec/ or config/"
  fi
else
  echo "no YAML parser available (python3 yaml / ruby missing): YAML parse skipped"
fi

echo "spec validation passed"