"""Prints the licence of every module in vendor/."""
import os, subprocess, sys

mods = [l.split()[1:3] for l in open("vendor/modules.txt") if l.startswith("# ") and "=>" not in l]
print("===== whatsastra-engine\n")
print("Copyright (C) 2026 The astraOS project\n")
print(open("LICENSE").read())
# what every program in Go has in it
go = lambda k: subprocess.run(["go", "env", k], capture_output=True, text=True, check=True).stdout.strip()
print("\n===== Go", go("GOVERSION") + "\n")
print(open(os.path.join(go("GOROOT"), "LICENSE")).read())
bad = []
for name, version in mods:
    d, files = os.path.join("vendor", name), []
    while d != "vendor" and not files:
        if os.path.isdir(d):
            files = sorted(f for f in os.listdir(d) if f.upper().startswith(("LICENSE", "LICENCE", "COPYING", "NOTICE", "COPYRIGHT")) and os.path.isfile(os.path.join(d, f)))
        if files:
            break
        d = os.path.dirname(d)
    if not files:
        bad.append(name)
        continue
    print(f"\n===== {name} {version}\n")
    for f in files:
        print(open(os.path.join(d, f), errors="replace").read())
if bad:
    sys.exit("no licence for: " + ", ".join(bad))
