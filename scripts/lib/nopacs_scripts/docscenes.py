# SPDX-License-Identifier: Apache-2.0
"""The scenes of the documentation's screenshots of the interactive program.

Each scene is a name (the picture's file name), a title (shown in the picture's
window bar), the steps pressed from the home screen, and the words the screen
must show at the end. A step is a key's name (up, down, left, right, enter,
esc, tab, space), "KEY*N" (the key N times), "choose:PLACE" (moves to a place
of the tenant's menu and presses enter on it), "type:TEXT", or one character.
A scene may carry "size": (columns, rows) when 110x32 cuts its screen off.
The program is worked by arrows and enter, so the steps are those a reader
presses.
"""

TENANT = ["enter", "enter"]  # Home: Tenants, then the tenant lab
CATALOG = TENANT + ["choose:catalog"]
# The search: the attribute Modality is the eleventh of the list; the form takes the value, and tab then enter runs and counts.
SEARCH_MR = TENANT + ["choose:search", "down*10", "enter", "tab", "type:MR", "enter", "enter"]

SCENES = [
    {"name": "home", "title": "nopacs", "keys": [], "size": (110, 42),
     "words": ["What the archive holds", "Tenants", "Keys", "Audit log", "up/down move", "━━━━ · ━━━━"]},
    {"name": "tenants", "title": "nopacs: Tenants", "keys": ["enter"],
     "words": ["Tenants  [1 row]", "lab", "ready"]},
    {"name": "tenant", "title": "nopacs: a tenant's places", "keys": TENANT,
     "words": ["Tenant lab", "Holds", "Waiting", "catalog", "quarantine", "receivers"]},
    {"name": "catalog-patients", "title": "nopacs: the catalog's patients", "keys": CATALOG,
     "words": ["Patients of lab", "pat-", "enter studies"]},
    {"name": "catalog-studies", "title": "nopacs: a patient's studies", "keys": CATALOG + ["enter"],
     "words": ["Studies of pat-", "stu-", "MODALITIES"]},
    {"name": "catalog-series", "title": "nopacs: a study's series", "keys": CATALOG + ["enter", "enter"],
     "words": ["Series of pat-", "ser-", "enter instances"]},
    {"name": "catalog-instances", "title": "nopacs: a series' instances", "keys": CATALOG + ["enter", "enter", "enter"],
     "words": ["Instances of ser-", "Image Storage", "whole", "SOP instance UID"]},
    {"name": "bar", "title": "nopacs: the bar", "keys": TENANT + ["/", "type:quar"],
     "words": ["Quarantine of lab", "/ quar", "tab complete"]},
    {"name": "search", "title": "nopacs: a search condition", "keys": SEARCH_MR,
     "words": ["Search attributes of lab", 'Looking for series where Modality is "MR"', "condition added"]},
    {"name": "search-results", "title": "nopacs: the search's rows", "keys": SEARCH_MR + ["tab", "enter"],
     "words": ["Search of lab: series", "1 rows match", "MR"]},
    {"name": "quarantine", "title": "nopacs: quarantine", "keys": TENANT + ["choose:quarantine"],
     "words": ["Quarantine of lab", "deid failed", "Release", "Reject"]},
    {"name": "quarantine-file", "title": "nopacs: a quarantined file", "keys": TENANT + ["choose:quarantine", "enter"], "size": (110, 64),
     "words": ["Quarantined file", "no_pixel_template", "Next", "nopacs deid template create", "release it"]},
    {"name": "receivers", "title": "nopacs: receivers", "keys": TENANT + ["choose:receivers"],
     "words": ["Receivers of lab", "deid", "raw", "ARCHIVE", "up"]},
    {"name": "keys", "title": "nopacs: keys", "keys": ["down", "enter"],
     "words": ["Keys  [4 rows]", "export job", "viewer app", "on-call", "active", "Revoke"]},
    {"name": "audit", "title": "nopacs: the audit log", "keys": ["4"],
     "words": ["Audit log of the installation", "made a key", "gave a key a role", "made a tenant"]},
    {"name": "help", "title": "nopacs: help", "keys": ["?"],
     "words": ["Help: Home", "opens the bar", "The same on the command line"]},
    {"name": "reader-home", "title": "nopacs: home, as a reader", "as": "reader", "keys": [], "words": ["Access", "reader on tenant lab", "Tenants", "Contexts", "export job"]},
    {"name": "reader-tenant", "title": "nopacs: a tenant, as a reader", "as": "reader", "keys": TENANT, "words": ["Tenant lab", "catalog", "search", "export job", "receptions"]},
    {"name": "reader-instances", "title": "nopacs: a series, as a reader", "as": "reader", "keys": CATALOG + ["enter", "enter", "enter"], "words": ["Instances of ser-", "whole", "SOP instance UID", "export job"]},
    {"name": "operator-tenant", "title": "nopacs: a tenant, as an operator", "as": "operator", "keys": TENANT, "words": ["Tenant lab", "quarantine", "jobs", "on-call"]},
    {"name": "operator-receptions", "title": "nopacs: receptions", "as": "operator", "keys": TENANT + ["choose:receptions"], "words": ["Receptions of lab", "quarantined", "done", "on-call"]},
    {"name": "operator-jobs", "title": "nopacs: jobs", "as": "operator", "keys": TENANT + ["choose:jobs"], "words": ["Jobs of lab", "PROGRESS", "on-call"]},
    {"name": "contexts", "title": "nopacs: contexts", "keys": ["6", "tab", "choose:check servers"], "words": ["Contexts", "lab1", "up"]},
    {"name": "grants", "title": "nopacs: a tenant's grants", "keys": TENANT + ["choose:grants"], "words": ["Grants on tenant lab", "reader", "writer", "operator", "admin"]},
    {"name": "settings", "title": "nopacs: settings", "keys": ["3"], "words": ["Settings of the installation", "receiver.allow-as-received", "enter change"]},
]

# Calls of the API, shown as transcripts: the command as the documentation prints it and what it answered, with the
# key of the role named in "as" (default reader). "kind" says which call (see nopacs_scripts.doccalls).
TRANSCRIPTS = [
    {"name": "remote-whoami", "title": "nopacs whoami, over the network", "kind": "whoami",
     "words": ["nopacs whoami --server", "Caller:", "SCOPE", "ROLE", "tenant lab", "reader"]},
    {"name": "api-curl", "title": "curl: one method over Connect", "kind": "curl",
     "words": ["curl -s", "AccessService/WhoAmI", "ROLE_READER", "principal", "$NOPACS_KEY"]},
    {"name": "api-grpcurl", "title": "grpcurl: the same method over gRPC", "kind": "grpcurl",
     "words": ["grpcurl -plaintext", '"principal"', "ROLE_READER", "serverVersion"]},
    {"name": "client-python", "title": "the Python client", "kind": "python",
     "words": ["python whoami.py", "principal {", "ROLE_READER", "server_version"]},
    {"name": "client-typescript", "title": "the TypeScript client's health example", "kind": "typescript",
     "words": ["npx tsc", "health.js", "serving"]},
]
