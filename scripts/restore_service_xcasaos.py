"""Re-inject service-level x-casaos (env/port labels) into built dist composes.

The upstream v2 build_appstore.py deletes services.*.x-casaos; ZimaOS reads it
to label env fields in the install/settings dialog. Copies it back verbatim
from store/Apps/<dir>/docker-compose.yml, matched by top-level x-casaos.id.
Then rebuilds metadata.tar.gz/.sha256 with upstream's create_metadata_bundle so
the bootstrap bundle matches the patched files.
Usage: python restore_service_xcasaos.py <store_dir> <dist_dir> <build_appstore.py>
"""
import glob
import importlib.util
import os
import sys
from pathlib import Path

from ruamel.yaml import YAML

yaml = YAML()
yaml.preserve_quotes = True
yaml.width = 4096  # keep long digest-pinned image refs on one line
store, dist = sys.argv[1], sys.argv[2]
n = 0
for src in glob.glob(os.path.join(store, "Apps", "*", "docker-compose.yml")):
    with open(src) as f:
        sc = yaml.load(f)
    app_id = sc["x-casaos"]["id"]
    extra = {k: v["x-casaos"] for k, v in sc["services"].items() if "x-casaos" in v}
    if not extra:
        continue
    for out in glob.glob(os.path.join(dist, "apps", app_id, "docker-compose*.yml")):
        with open(out) as f:
            dc = yaml.load(f)
        for svc, xc in extra.items():
            dc["services"][svc]["x-casaos"] = xc
        with open(out, "w") as f:
            yaml.dump(dc, f)
        n += 1
spec = importlib.util.spec_from_file_location("build_appstore", sys.argv[3])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
mod.create_metadata_bundle(Path(dist))
print(f"restored service-level x-casaos in {n} compose file(s)")
