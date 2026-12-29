#!/bin/bash
# pack.sh OUT.apkg KEY [SYSTEM...]: the app for astraOS, with the engine for these systems
# (without a name: linux-x86_64 and linux-aarch64, the two kinds of processors of astraOS).
# APKG is the tool that packs apps (from the repository of astraOS, beside this one).
set -e; cd "$(dirname "$0")"; out=$1; key=$2; shift 2; [ $# -gt 0 ] || set -- linux-x86_64 linux-aarch64; tool=${APKG:-../astraos/target/release/apkg}
for sys; do [ -x "app/bin/$sys/whatsastra-engine" ] || { echo "no engine for $sys in app/bin: take it from the last run of the workflow 'engine'"; exit 1; }; done
d=$(mktemp -d); trap 'rm -r "$d"' EXIT; mkdir -p "$d/app/bin"; cp -R app/app.json app/icon.png app/lang app/src "$d/app/"; for sys; do cp -R "app/bin/$sys" "$d/app/bin/"; done
cp build/engine/engine-licences.txt "$d/app/bin/LICENCES.txt"   # from the same run of the workflow
"$tool" pack "$d/app" -k "$key" -o "$out"
