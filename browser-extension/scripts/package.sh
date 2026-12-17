#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
version="$(python3 -c 'import json; print(json.load(open("manifest.json", encoding="utf-8"))["version"])')"
out="dist/zeokeel-agent-browser-${version}.zip"
mkdir -p dist
rm -f -- "$out"
python3 - "$out" <<'PY'
import json, sys, zipfile, pathlib
out = pathlib.Path(sys.argv[1])
root = pathlib.Path(".")
manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
required = [manifest["background"]["service_worker"], manifest["action"]["default_popup"], "README.md"]
required.extend((manifest.get("icons") or {}).values())
required.extend((manifest.get("action", {}).get("default_icon") or {}).values())
missing = [p for p in required if not (root / p).is_file()]
if missing:
    raise SystemExit("manifest 引用的文件不存在: " + ", ".join(sorted(set(missing))))
files = [root / "manifest.json", root / "README.md"]
for folder in ("src", "icons"):
    files.extend(sorted((root / folder).rglob("*")))
with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
    for f in files:
        if f.is_file():
            z.write(f, f.relative_to(root).as_posix())
print(out)
PY
echo "打包完成：$out"
