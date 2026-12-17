"""Build a private Linux Node entry point from the verified macOS 1.1.1 payload."""

import hashlib
from pathlib import Path
import shutil
import sys

source = Path(sys.argv[1]) / "dist/main"
out = Path(sys.argv[2])
raw = (source / "index.js").read_bytes()
if (
    hashlib.sha256(raw).hexdigest()
    != "9943c0f701eded8a36cf25ff0eb6c8ff23b3a6c4561e28e15e3d2b5a4b490dd8"
):
    raise SystemExit("Unknown TiinyOS main bundle")
code = raw.decode()
# Leave all host implementations intact. Do not start native window, updater,
# OS integration, keychain or background-agent lifecycles on import.
edits = {
    'let electron = require("electron");': "const electron = Object.freeze({});",
    "startDesktop().catch(() => reportFatalStartupFailure(logs, normalShutdownInProgress));": """Object.assign(exports, {createWorkspaceDashboardHost, createOrdinaryChatIntegration,
        decodeStorageSpace, decodeDesktopStoreDirectory, decodeDesktopStoreCategories,
        parseAgentCatalog, parseAgentCatalogReadRequest, parseVaultKnowledgeRequest,
        knowledgeFilterApplied, parseKnowledgePage: require_vault_file.parseKnowledgePage,
        parseReadInput, parseNewConversationInput, parseSubmitInput});""",
}
for old, new in edits.items():
    if code.count(old) != 1:
        raise SystemExit("Unexpected entry point")
    code = code.replace(old, new)
out.mkdir(mode=0o700)
for path in source.iterdir():
    if path.name.startswith("._") or path.name == "index.js":
        continue
    if path.suffix in (".js", ".txt") and path.is_file():
        shutil.copyfile(path, out / path.name)
(out / "index.js").write_text(code)
