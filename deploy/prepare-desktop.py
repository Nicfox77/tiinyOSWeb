"""Prepare the private browser runtime from the extracted TiinyOS 1.1.1 app."""
import hashlib
from pathlib import Path
import sys

app = Path(sys.argv[1]) / "dist"
target = Path(sys.argv[2])
def verified(name, sha):
    data = (app / name).read_bytes()
    if hashlib.sha256(data).hexdigest() != sha:
        raise SystemExit("Unreviewed version of " + name)
    return data.decode()

verified("renderer/index.html", "d276a863ae41f166b172f86c233f93036f25f1cfb7768c1073231ae1b972237c")
main = verified("main/index.js", "9943c0f701eded8a36cf25ff0eb6c8ff23b3a6c4561e28e15e3d2b5a4b490dd8")
preload = verified("preload/index.js", "e08f263e0b09add09e36af2b549a529d560b01efbbd0e9b02758d6ce7e9ef4e0")
# Only pure calendar and statistics functions may run in the browser.
stats = main[main.index("// src/shared/dashboard-calendar.ts"):main.index("// src/shared/workspace-dashboard.ts")]
if "require(" in stats or "fetch(" in stats or not stats:
    raise SystemExit("Unexpected dashboard dependency")
with target.open("x") as out:
    out.write("window.installPocketDesktop((electron,process)=>{\n")
    out.write(preload.replace('let electron = require("electron");', ''))
    out.write("\n}, (()=>{\n" + stats + "\nreturn {parseWeeklyStatistics,parseAgentStatistics};})());\n")
