#!/bin/bash
# pack.sh OUT.apkg KEY [SYSTEM]: the app for astraOS, with the engine for that system (linux-x86_64).
# APKG is the tool that packs apps (from the repository of astraOS, beside this one).
set -e; cd "$(dirname "$0")"; out=$1; key=$2; sys=${3:-linux-x86_64}; tool=${APKG:-../astraos/target/release/apkg}
[ -x "app/bin/$sys/whatsastra-engine" ] || { echo "no engine for $sys in app/bin: take it from the last run of the workflow 'engine'"; exit 1; }
d=$(mktemp -d); trap 'rm -r "$d"' EXIT; mkdir -p "$d/app/bin"; cp -R app/app.json app/icon.svg app/lang app/src "$d/app/"; cp -R "app/bin/$sys" "$d/app/bin/"
"$tool" pack "$d/app" -k "$key" -o "$out"
