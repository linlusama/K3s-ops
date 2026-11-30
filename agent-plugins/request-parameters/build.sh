#!/bin/sh
set -eu
plugin_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
agent_jar=${1:?Usage: build.sh /path/to/skywalking-agent-9.8.0.jar}
mkdir -p "$plugin_dir/build/classes" "$plugin_dir/dist"
find "$plugin_dir/src/main/java" -name '*.java' > "$plugin_dir/build/sources.txt"
javac --release 8 -cp "$agent_jar" -d "$plugin_dir/build/classes" @"$plugin_dir/build/sources.txt"
jar cf "$plugin_dir/dist/k3sops-request-parameters-1.0.1.jar" -C "$plugin_dir/build/classes" . -C "$plugin_dir/src/main/resources" skywalking-plugin.def
python3 "$plugin_dir/package_config.py"
