#!/usr/bin/env bash
# Spec and config parse validation (TASK-002.1). Every *.json under spec/
# and config/ must parse when a JSON parser (python3 json / ruby json) is
# available; every *.yaml/*.yml under spec/ and
# config/ must parse when a YAML parser (python3 yaml module or ruby -ryaml)
# is available, otherwise YAML parsing is skipped with a notice. Full schema
# validation is pending TASK-003.1 (policy schema) and TASK-003.3 (config
# schema); conformance vectors are TASK-003.4.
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
    echo "no JSON files under spec/ or config/ yet: schema validation pending TASK-003.1/TASK-003.3"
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
    echo "no YAML files under spec/ or config/ yet: schema validation pending TASK-003.3"
  fi
else
  echo "no YAML parser available (python3 yaml / ruby missing): YAML parse skipped"
fi

echo "spec validation passed"