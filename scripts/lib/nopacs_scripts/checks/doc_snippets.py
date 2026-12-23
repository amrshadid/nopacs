# SPDX-License-Identifier: Apache-2.0
"""Fail on a code sample in the guides that uses a name the clients do not have.

It reads the two client guides, the client overview and every page under
docs/use, and checks every fenced block tagged python, ts or typescript that
uses a nopacs client: one that imports the package, one that calls a variable
bound from nopacs.Client, Client.from_env, createNopacsClient or
clientFromEnv, and one that uses a variable named client it never defines (a
fragment of a program whose client is made elsewhere). A block whose client is
some other library's is left alone.

Python blocks are parsed with the standard library's ast module (the clients'
own gRPC package is not imported, so the check needs no installed client).
Each name reached through the package (nopacs.Client, nopacs.fetch_package, a
module of nopacs.v1 and a message in it), each method called on the client, each
keyword of a call (a client method, a message, an RPC's own timeout and
metadata), and each field read or set on a message a block builds or a call
answers must exist in clients/python/src/nopacs and its generated stubs.

TypeScript blocks are read as text. Each name imported from "nopacs",
"nopacs/node" or "nopacs/gen/<module>" must be exported there, each member
read from the client must be one of its members (and of its service's methods),
each key of the object a call of the client takes must be a field of that
method's request message, and each key of the options of store, exportRows,
makeLinks, download, downloadSeries, followEvents, fetchPackage,
createNopacsClient and clientFromEnv must be one of that function's options.

A block that opens with a comment naming an example file ("# from
examples/follow_job.py" or "// from examples/follow-job.ts") must then hold
lines that follow one another in that file, so a guide's copy of an example
cannot drift from the file the clients' tests run.

Prints path:line: reason: text for each failure; exit status 1 on any, 0 on
none.

Usage: doc-snippets.py [root]. root defaults to the current directory.
doc-snippets.py --self-test checks the check against snippets of its own.
Standard library only.
"""

import ast
import os
import re
import tempfile

PY_SRC = os.path.join("clients", "python", "src", "nopacs")
TS_SRC = os.path.join("clients", "typescript", "src")
PY_EXAMPLES = os.path.join("clients", "python", "examples")
TS_EXAMPLES = os.path.join("clients", "typescript", "examples")

MD = ".m" + "d"
GUIDES = tuple("docs/api/" + n + MD for n in ("python", "typescript", "clients"))
FENCE = re.compile(r"^(\s*)```\s*([A-Za-z0-9_+-]*)")
PY_TAGS = ("python",)
TS_TAGS = ("ts", "typescript")
FROM_EXAMPLE = re.compile(r"^\s*(?:#|//) from (examples/[A-Za-z0-9_.-]+)\s*$")

# The keywords a grpc call takes besides its request.
RPC_KEYWORDS = {"timeout", "metadata", "credentials", "wait_for_ready", "compression"}
# What every protobuf message offers besides its fields.
MESSAGE_API = {
    "HasField", "WhichOneof", "ClearField", "CopyFrom", "MergeFrom", "SerializeToString", "ParseFromString",
    "FromString", "ListFields", "IsInitialized", "ByteSize", "Clear", "DESCRIPTOR", "SetInParent",
    "MergeFromString", "FindInitializationErrors", "Extensions", "UnknownFields", "DiscardUnknownFields",
    "SerializePartialToString", "RegisterExtension",
}

# The functions of the TypeScript client that take an object of options, with
# the interface it is and the position of the object among the arguments.
TS_OPTIONS = {
    "store": ("StoreOptions", 0),
    "exportRows": ("ExportOptions", 0),
    "makeLinks": ("MakeLinksOptions", 1),
    "download": ("DownloadOptions", 1),
    "downloadSeries": ("DownloadSeriesOptions", 1),
    "followEvents": ("FollowEventsOptions", 0),
    "fetchPackage": ("FetchPackageOptions", 2),
}


def read(path):
    """Returns a file's text, or an empty string when it is not there."""
    try:
        with open(path, encoding="utf-8") as f:
            return f.read()
    except OSError:
        return ""


def pages(root):
    """Returns the paths, relative to root, of the pages the check reads."""
    out = [p for p in GUIDES if os.path.isfile(os.path.join(root, p))]
    for base, dirs, files in os.walk(os.path.join(root, "docs", "use")):
        dirs.sort()
        for name in sorted(files):
            if name.endswith(MD):
                out.append(os.path.relpath(os.path.join(base, name), root))
    return out


def blocks(text):
    """Returns (first line number, tag, lines) for each fenced block of a page."""
    out = []
    lines = text.split("\n")
    i = 0
    while i < len(lines):
        m = FENCE.match(lines[i])
        if not m:
            i += 1
            continue
        start = i + 1
        i += 1
        body = []
        while i < len(lines) and not lines[i].lstrip().startswith("```"):
            body.append(lines[i][len(m.group(1)):] if lines[i].startswith(m.group(1)) else lines[i])
            i += 1
        out.append((start + 1, m.group(2).lower(), body))
        i += 1
    return out


# ---- Python ---------------------------------------------------------------


class PythonClient:
    """What the Python client's source says exists, read without importing it."""

    def __init__(self, root):
        self.dir = os.path.join(root, PY_SRC)
        init = ast.parse(read(os.path.join(self.dir, "__init__.py")))
        self.exports = set()
        self.origin = {}
        for node in init.body:
            if isinstance(node, ast.ImportFrom) and node.module and node.module.startswith("nopacs"):
                for a in node.names:
                    self.origin[a.asname or a.name] = (node.module, a.name)
            if isinstance(node, ast.Assign) and any(getattr(t, "id", "") == "__all__" for t in node.targets):
                self.exports = {e.value for e in node.value.elts}
        self.trees = {}
        self.client_class = self.find_class(self.tree("nopacs.client"), "Client")
        self.methods = {}
        self.services = {}
        for node in self.client_class.body if self.client_class else []:
            if isinstance(node, ast.FunctionDef):
                self.methods[node.name] = node
        init_fn = self.methods.get("__init__")
        for node in ast.walk(init_fn) if init_fn else []:
            if isinstance(node, ast.Assign) and isinstance(node.value, ast.Call):
                call = node.value
                if getattr(call.func, "id", "") == "stub" and len(call.args) == 2:
                    self.services[node.targets[0].attr] = (call.args[0].id, call.args[1].value)
        self.pb_cache = {}
        self.pyi_cache = {}
        self.rpc_cache = {}

    def tree(self, module):
        """Returns the parsed source of a module of the package."""
        if module not in self.trees:
            path = os.path.join(self.dir, *module.split(".")[1:]) + ".py"
            self.trees[module] = ast.parse(read(path))
        return self.trees[module]

    @staticmethod
    def find_class(tree, name):
        """Returns the class of a parsed module by name, or None."""
        for node in tree.body:
            if isinstance(node, ast.ClassDef) and node.name == name:
                return node
        return None

    def definition(self, name):
        """Returns the def or class a name of the package is defined as, or None."""
        module, original = self.origin.get(name, (None, None))
        if module is None:
            return None
        for node in self.tree(module).body:
            if isinstance(node, (ast.FunctionDef, ast.ClassDef)) and node.name == original:
                return node
        return None

    def rpcs(self, service):
        """Returns {method: (response module, response class, streams)} of a service attribute, or None."""
        if service not in self.services:
            return None
        if service not in self.rpc_cache:
            module, _ = self.services[service]
            text = read(os.path.join(self.dir, "v1", module + ".py"))
            found = {}
            for m in re.finditer(
                r"self\.(\w+) = channel\.(unary_unary|unary_stream)\(.*?response_deserializer=nopacs_dot_v1_dot_(\w+?)__pb2\.(\w+)\.FromString",
                text, re.S,
            ):
                found[m.group(1)] = (m.group(3) + "_pb2", m.group(4), m.group(2) == "unary_stream")
            self.rpc_cache[service] = found
        return self.rpc_cache[service]

    def pyi(self, module):
        """Returns the text of a generated module's interface file."""
        if module not in self.pyi_cache:
            self.pyi_cache[module] = read(os.path.join(self.dir, "v1", module + ".pyi"))
        return self.pyi_cache[module]

    def pb_module(self, module):
        """Returns {name: slots or None} of a generated module, or None when it is absent."""
        if module not in self.pb_cache:
            text = self.pyi(module)
            if not text:
                self.pb_cache[module] = None
            else:
                names = {}
                for m in re.finditer(r"^class (\w+)\(.*?\):\n(?:    __slots__ = \(([^)]*)\)\n)?", text, re.M):
                    slots = None
                    if m.group(2) is not None:
                        slots = set(re.findall(r'"(\w+)"', m.group(2)))
                    names[m.group(1)] = slots
                for m in re.finditer(r"^(\w+): ", text, re.M):
                    names.setdefault(m.group(1), None)
                self.pb_cache[module] = names
        return self.pb_cache[module]

    def field_type(self, module, cls, field):
        """Returns ("msg" or "list", module, class) for a field that holds messages, or None."""
        m = re.search(r"^class %s\(.*?\):\n(.*?)(?=^class |\Z)" % re.escape(cls), self.pyi(module), re.M | re.S)
        if not m:
            return None
        a = re.search(r"^    %s: (.*)$" % re.escape(field), m.group(1), re.M)
        if not a:
            return None
        ann = a.group(1).strip()
        kind = "msg"
        r = re.match(r"_containers\.RepeatedCompositeFieldContainer\[(.*)\]$", ann)
        if r:
            kind, ann = "list", r.group(1)
        mod = re.match(r"_(\w+?_pb2)\.(\w+)$", ann)
        if mod:
            return kind, mod.group(1), mod.group(2)
        if re.fullmatch(r"\w+", ann) and (self.pb_module(module) or {}).get(ann):
            return kind, module, ann
        return None


def arguments(node):
    """Returns the argument names a def or a class takes, or None for any (it takes **kwargs)."""
    if isinstance(node, ast.ClassDef):
        init = next((n for n in node.body if isinstance(n, ast.FunctionDef) and n.name == "__init__"), None)
        if init is None:
            return {n.target.id for n in node.body if isinstance(n, ast.AnnAssign)}
        node = init
    a = node.args
    if a.kwarg is not None:
        return None
    return {x.arg for x in a.args + a.kwonlyargs + a.posonlyargs}


def chain(node):
    """Returns the dotted names of an expression (a.b.c) as a list, or None when it is not one."""
    parts = []
    while isinstance(node, ast.Attribute):
        parts.append(node.attr)
        node = node.value
    if isinstance(node, ast.Name):
        parts.append(node.id)
        return parts[::-1]
    return None


class PythonBlock:
    """Checks one Python block against the client."""

    def __init__(self, tree, client):
        self.tree = tree
        self.client = client
        self.problems = []
        self.packages = set()
        self.modules = {}
        self.clients = set()
        self.types = {}
        self.assigned = set()

    def module_of(self, name):
        """Returns the generated module a name stands for, or None."""
        if name in self.modules:
            return self.modules[name]
        return name if re.fullmatch(r"[a-z_]+_pb2", name) else None

    def uses_nopacs(self):
        """Says whether the block uses a nopacs client at all."""
        return bool(self.packages or self.clients or self.nopacs_import)

    def prepare(self):
        """Reads the imports and finds the names bound to a client."""
        self.nopacs_import = False
        for node in ast.walk(self.tree):
            if isinstance(node, ast.Import):
                for a in node.names:
                    if a.name == "nopacs":
                        self.packages.add(a.asname or "nopacs")
                        self.nopacs_import = True
            elif isinstance(node, ast.ImportFrom) and node.module:
                if node.module == "nopacs":
                    self.nopacs_import = True
                    for a in node.names:
                        if a.name not in self.client.exports:
                            self.problems.append("nopacs has no %s" % a.name)
                if node.module == "nopacs.v1":
                    self.nopacs_import = True
                    for a in node.names:
                        if self.client.pb_module(a.name) is None:
                            self.problems.append("nopacs.v1 has no module %s" % a.name)
                        self.modules[a.asname or a.name] = a.name
        bound = set()
        for node in ast.walk(self.tree):
            targets = []
            if isinstance(node, ast.Assign) and isinstance(node.value, ast.Call):
                targets = [(t, node.value) for t in node.targets]
            elif isinstance(node, ast.withitem) and isinstance(node.context_expr, ast.Call) and node.optional_vars:
                targets = [(node.optional_vars, node.context_expr)]
            for target, call in targets:
                if isinstance(target, ast.Name):
                    self.assigned.add(target.id)
                    c = chain(call.func)
                    if c and ((c[0] in self.packages and c[1:2] == ["Client"]) or c[0] == "Client"):
                        bound.add(target.id)
            if isinstance(node, ast.Assign):
                for t in node.targets:
                    if isinstance(t, ast.Name):
                        self.assigned.add(t.id)
        self.clients = bound
        # A client the block never makes is the program's own, made elsewhere.
        if "client" not in self.assigned:
            self.clients.add("client")

    def message_of(self, node):
        """Returns ("msg"|"list", module, class) for an expression whose message type is known, or None."""
        if isinstance(node, ast.Name):
            return self.types.get(node.id)
        if isinstance(node, ast.Subscript):
            t = self.message_of(node.value)
            return ("msg",) + t[1:] if t and t[0] == "list" else None
        if isinstance(node, ast.Attribute):
            t = self.message_of(node.value)
            if t and t[0] == "msg":
                return self.client.field_type(t[1], t[2], node.attr)
            return None
        if isinstance(node, ast.Call):
            c = chain(node.func)
            if not c:
                return None
            if len(c) == 2 and self.module_of(c[0]):
                names = self.client.pb_module(self.module_of(c[0])) or {}
                return ("msg", self.module_of(c[0]), c[1]) if names.get(c[1]) is not None else None
            if len(c) == 3 and c[0] in self.clients:
                rpc = (self.client.rpcs(c[1]) or {}).get(c[2])
                if rpc:
                    return ("list" if rpc[2] else "msg", rpc[0], rpc[1])
            if len(c) == 2 and c[0] in self.clients and c[1] == "pages" and len(node.args) == 3:
                rpc_chain = chain(node.args[0])
                field = node.args[2].value if isinstance(node.args[2], ast.Constant) else None
                if rpc_chain and len(rpc_chain) == 3 and field:
                    rpc = (self.client.rpcs(rpc_chain[1]) or {}).get(rpc_chain[2])
                    if rpc:
                        t = self.client.field_type(rpc[0], rpc[1], field)
                        return ("list",) + t[1:] if t else None
        return None

    def run(self):
        """Checks the whole block; returns the sorted problems."""
        self.prepare()
        if not self.uses_nopacs():
            return []
        nodes = sorted(
            (n for n in ast.walk(self.tree) if hasattr(n, "lineno")), key=lambda n: (n.lineno, n.col_offset)
        )
        for node in nodes:
            if isinstance(node, ast.Assign) and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name):
                t = self.message_of(node.value)
                if t:
                    self.types[node.targets[0].id] = t
            elif isinstance(node, ast.For) and isinstance(node.target, ast.Name):
                t = self.message_of(node.iter)
                if t and t[0] == "list":
                    self.types[node.target.id] = ("msg",) + t[1:]
        for node in nodes:
            if isinstance(node, ast.Call):
                self.check_call(node)
            if isinstance(node, ast.Attribute):
                self.check_attribute(node)
        return sorted(set(self.problems))

    def check_attribute(self, node):
        """Checks a name reached through the package, the client or a typed message."""
        c = chain(node)
        if c and len(c) > 1:
            root = c[0]
            if root in self.packages:
                self.problems.extend(self.package_name(c))
                return
            if root in self.clients:
                self.problems.extend(self.client_name(c))
                return
            module = self.module_of(root)
            if module:
                names = self.client.pb_module(module)
                if names is None:
                    self.problems.append("nopacs.v1 has no module %s" % module)
                elif c[1] not in names:
                    self.problems.append("%s has no %s" % (module, c[1]))
                return
        t = self.message_of(node.value)
        if t and t[0] == "msg":
            slots = (self.client.pb_module(t[1]) or {}).get(t[2])
            if slots is not None and node.attr not in slots and node.attr not in MESSAGE_API:
                self.problems.append("%s.%s has no field %s" % (t[1], t[2], node.attr))

    def package_name(self, c):
        """Checks nopacs.<name>[.<more>]."""
        name = c[1]
        if name == "v1":
            if len(c) < 3:
                return []
            names = self.client.pb_module(c[2])
            if names is None:
                return ["nopacs.v1 has no module %s" % c[2]]
            if len(c) > 3 and c[3] not in names:
                return ["%s has no %s" % (c[2], c[3])]
            return []
        if name not in self.client.exports:
            return ["nopacs has no %s" % name]
        if name == "Client" and len(c) == 3 and c[2] not in self.client.methods:
            return ["nopacs.Client has no %s" % c[2]]
        return []

    def client_name(self, c):
        """Checks client.<member>[.<method>]."""
        member = c[1]
        if member in self.client.services:
            methods = self.client.rpcs(member)
            if len(c) > 2 and methods is not None and c[2] not in methods:
                return ["client.%s has no method %s" % (member, c[2])]
            return []
        if member not in self.client.methods or member.startswith("_"):
            if member == "pages":
                return []
            return ["Client has no %s" % member]
        return []

    def check_call(self, node):
        """Checks the keywords of a call, and the fields a message is built from."""
        c = chain(node.func)
        if not c:
            return
        keywords = [k.arg for k in node.keywords if k.arg]
        root = c[0]
        if root in self.packages and len(c) == 2 and c[1] in self.client.exports:
            definition = self.client.definition(c[1])
            accepted = arguments(definition) if definition is not None else None
            if accepted is not None:
                self.problems.extend("nopacs.%s takes no %s" % (c[1], k) for k in keywords if k not in accepted)
        elif root in self.clients and len(c) == 2 and c[1] in self.client.methods and c[1] != "from_env":
            accepted = arguments(self.client.methods[c[1]])
            if accepted is not None:
                self.problems.extend("client.%s takes no %s" % (c[1], k) for k in keywords if k not in accepted)
        elif root in self.clients and len(c) == 3 and c[1] in self.client.services:
            self.problems.extend("client.%s.%s takes no %s" % (c[1], c[2], k) for k in keywords if k not in RPC_KEYWORDS)
        elif len(c) == 2 and self.module_of(root):
            slots = (self.client.pb_module(self.module_of(root)) or {}).get(c[1])
            if slots:
                self.problems.extend("%s.%s has no field %s" % (self.module_of(root), c[1], k) for k in keywords if k not in slots)
        elif len(c) == 4 and c[0] in self.packages and c[1] == "v1":
            slots = (self.client.pb_module(c[2]) or {}).get(c[3])
            if slots:
                self.problems.extend("%s.%s has no field %s" % (c[2], c[3], k) for k in keywords if k not in slots)


def check_python(source, client):
    """Returns the reasons a Python block uses a name the client lacks."""
    try:
        tree = ast.parse(source)
    except SyntaxError as err:
        return ["does not parse: %s" % err.msg]
    return PythonBlock(tree, client).run()


# ---- TypeScript -----------------------------------------------------------


class TypeScriptClient:
    """What the TypeScript client's source exports, read as text."""

    def __init__(self, root):
        self.dir = os.path.join(root, TS_SRC)
        self.cache = {}
        core = read(os.path.join(self.dir, "core.ts"))
        body = re.search(r"export interface NopacsClients \{(.*?)\n\}", core, re.S)
        self.members = {}
        for m in re.finditer(r"^  readonly (\w+): (.*)$", body.group(1) if body else "", re.M):
            service = re.search(r"typeof (\w+)>", m.group(2))
            self.members[m.group(1)] = service.group(1) if service else None
        self.service_files = {}
        for m in re.finditer(r'import \{ (\w+) \} from "\./gen/nopacs/v1/(\w+)\.js"', core):
            self.service_files[m.group(1)] = m.group(2)

    def exports_of(self, module):
        """Returns the names a module path of the package exports, or None when there is no such module."""
        if module in self.cache:
            return self.cache[module]
        if module == "nopacs":
            files = ["browser.ts"]
        elif module == "nopacs/node":
            files = ["node.ts"]
        elif module.startswith("nopacs/gen/"):
            files = [os.path.join("gen", "nopacs", "v1", module[len("nopacs/gen/"):] + ".ts")]
        else:
            files = []
        names = None
        for f in files:
            text = read(os.path.join(self.dir, f))
            if not text:
                continue
            names = set()
            for m in re.finditer(r"^export\s+(?:declare\s+)?(?:async\s+)?(?:const|enum|type|interface|class|function\*?)\s+(\w+)", text, re.M):
                names.add(m.group(1))
            for m in re.finditer(r"^export\s+(?:type\s+)?\{([^}]*)\}", text, re.M):
                for part in m.group(1).split(","):
                    part = part.strip()
                    if part:
                        names.add(part.split(" as ")[-1].strip())
        self.cache[module] = names
        return names

    def service_text(self, member):
        """Returns (gen file text, the service's methods block) of a service member, or None."""
        service = self.members.get(member)
        if not service or service not in self.service_files:
            return None
        text = read(os.path.join(self.dir, "gen", "nopacs", "v1", self.service_files[service] + ".ts"))
        m = re.search(r"export const %s: GenService<\{\n(.*?)\n\}> = " % service, text, re.S)
        return (text, m.group(1)) if m else None

    def service_methods(self, member):
        """Returns the method names of a service member of the client, or None."""
        found = self.service_text(member)
        return set(re.findall(r"^  (\w+): \{", found[1], re.M)) if found else None

    def request_fields(self, member, method):
        """Returns the field names of a method's request message, or None."""
        found = self.service_text(member)
        if not found:
            return None
        text, block = found
        m = re.search(r"^  %s: \{.*?input: typeof (\w+)Schema" % re.escape(method), block, re.M | re.S)
        if not m:
            return None
        body = re.search(r"export type %s = Message<\"[\w.]+\"> & \{\n(.*?)\n\};" % m.group(1), text, re.S)
        return set(re.findall(r"^  (\w+)\??:", body.group(1), re.M)) if body else None

    def option_fields(self, interface):
        """Returns the field names of an options interface of the client, or None."""
        if interface == "NopacsClientOptions":
            found = set()
            for f in ("node.ts", "browser.ts"):
                text = read(os.path.join(self.dir, f))
                m = re.search(r"export type NopacsClientOptions =\n(.*?)\n\n/\*\*", text, re.S)
                if m:
                    found |= set(re.findall(r"^      (\w+)\??:", m.group(1), re.M))
            return found or None
        for base, _, files in os.walk(self.dir):
            for name in files:
                if name.endswith(".ts") and os.path.basename(base) != "gen":
                    text = read(os.path.join(base, name))
                    m = re.search(r"export interface %s \{\n(.*?)\n\}" % interface, text, re.S)
                    if m:
                        return set(re.findall(r"^  (\w+)\??:", m.group(1), re.M))
        return None


def split_arguments(text, start):
    """Returns the source of each argument of the call whose "(" is at text[start]."""
    depth = 0
    args = []
    current = ""
    i = start
    while i < len(text):
        ch = text[i]
        if ch in "\"'`":
            quote = ch
            j = i + 1
            while j < len(text) and text[j] != quote:
                j += 2 if text[j] == "\\" else 1
            current += text[i:j + 1]
            i = j + 1
            continue
        if ch in "{[(":
            depth += 1
            if depth == 1:
                i += 1
                continue
        elif ch in "}])":
            depth -= 1
            if depth == 0:
                break
        if depth == 1 and ch == ",":
            args.append(current)
            current = ""
        else:
            current += ch
        i += 1
    args.append(current)
    return args


def object_keys(literal):
    """Returns the keys of an object literal's source, or None when it is not a literal.

    Each top-level entry's leading name counts, whether it is written
    "name: value" or as a shorthand "name"; a spread entry has none."""
    literal = literal.strip()
    if not literal.startswith("{"):
        return None
    entries = split_arguments(literal, 0)
    keys = []
    for e in entries:
        m = re.match(r"\s*(\w+)\s*(?::|$)", e)
        if m:
            keys.append(m.group(1))
    return keys


def check_typescript(source, client):
    """Returns the reasons a TypeScript block uses a name the client lacks."""
    problems = []
    imported = re.search(r'from\s+"nopacs[/"]', source) is not None
    names = {m.group(1) for m in re.finditer(r"\b(?:const|let|var)\s+(\w+)\s*=\s*(?:await\s+)?(?:createNopacsClient|clientFromEnv)\(", source)}
    # A client the block never declares is the program's own, made elsewhere.
    if not re.search(r"\b(?:const|let|var)\s+client\b|\bclient\s*:\s*NopacsClients", source):
        names.add("client")
    if not imported and not names:
        return problems
    for m in re.finditer(r'import\s+(?:type\s+)?\{([^}]*)\}\s+from\s+"(nopacs[^"]*)"', source):
        exported = client.exports_of(m.group(2))
        if exported is None:
            problems.append('there is no module "%s"' % m.group(2))
            continue
        for part in m.group(1).split(","):
            part = re.sub(r"^\s*type\s+", "", part).split(" as ")[0].strip()
            if part and part not in exported:
                problems.append('"%s" exports no %s' % (m.group(2), part))
    for name in names:
        for m in re.finditer(r"\b%s\.(\w+)(?:\.(\w+))?" % re.escape(name), source):
            member, method = m.group(1), m.group(2)
            if member not in client.members:
                problems.append("the client has no %s" % member)
            elif method is not None:
                methods = client.service_methods(member)
                if methods is not None and method not in methods:
                    problems.append("client.%s has no method %s" % (member, method))
        for m in re.finditer(r"\b%s\.(\w+)\.(\w+)\(" % re.escape(name), source):
            fields = client.request_fields(m.group(1), m.group(2))
            args = split_arguments(source, m.end() - 1)
            keys = object_keys(args[0]) if fields is not None else None
            problems.extend("client.%s.%s takes no %s" % (m.group(1), m.group(2), k) for k in (keys or []) if k not in fields)
        for m in re.finditer(r"\bpages\(\s*%s\.(\w+)\.(\w+)\s*," % re.escape(name), source):
            fields = client.request_fields(m.group(1), m.group(2))
            args = split_arguments(source, source.index("(", source.rfind("pages", 0, m.end())))
            keys = object_keys(args[1]) if fields is not None and len(args) > 1 else None
            problems.extend("client.%s.%s takes no %s" % (m.group(1), m.group(2), k) for k in (keys or []) if k not in fields)
    calls = dict(TS_OPTIONS)
    calls["createNopacsClient"] = ("NopacsClientOptions", 0)
    calls["clientFromEnv"] = ("NopacsClientOptions", 1)
    for fn, (interface, position) in calls.items():
        for m in re.finditer(r"\b%s\(" % fn, source):
            if source[max(0, m.start() - 9):m.start()].endswith("function "):
                continue
            fields = client.option_fields(interface)
            args = split_arguments(source, m.end() - 1)
            if fields is None or len(args) <= position:
                continue
            allowed = fields | ({"keyRequired"} if fn == "clientFromEnv" else set())
            problems.extend("%s takes no %s" % (fn, k) for k in (object_keys(args[position]) or []) if k not in allowed)
    return sorted(set(problems))


# ---- Examples -------------------------------------------------------------


def check_example(first, rest, root, lang):
    """Returns the reasons a block that names an example file is not a run of its lines."""
    name = FROM_EXAMPLE.match(first).group(1)
    folder = PY_EXAMPLES if lang == "python" else TS_EXAMPLES
    text = read(os.path.join(root, folder, name[len("examples/"):]))
    if not text:
        return ["names %s, which is not in the clients' examples" % name]
    have = [line.rstrip() for line in text.split("\n")]
    want = [line.rstrip() for line in rest]
    while want and not want[-1]:
        want.pop()
    for start in range(len(have) - len(want) + 1):
        window = have[start:start + len(want)]
        cut = min((len(x) - len(x.lstrip()) for x in window if x), default=0)
        if [x[cut:] for x in window] == want:
            return []
    return ["is not a run of lines of %s: the example changed, or the copy did" % name]


# ---- The run --------------------------------------------------------------


def failures(root, files=None):
    """Returns one line per bad sample: path:line: reason: text."""
    py = PythonClient(root)
    ts = TypeScriptClient(root)
    out = []
    for rel in files if files is not None else pages(root):
        text = read(os.path.join(root, rel))
        for number, tag, body in blocks(text):
            if tag in PY_TAGS:
                lang = "python"
            elif tag in TS_TAGS:
                lang = "ts"
            else:
                continue
            source = "\n".join(body)
            reasons = []
            if body and FROM_EXAMPLE.match(body[0]):
                reasons.extend(check_example(body[0], body[1:], root, lang))
            reasons.extend(check_python(source, py) if lang == "python" else check_typescript(source, ts))
            for reason in reasons:
                out.append("%s:%d: %s: %s" % (rel, number, reason, (body[0] if body else "").strip()))
    return out


def self_test(root="."):
    """Checks the check on a page with good samples and one of each kind of
    broken sample; returns 0 when it finds exactly the planted failures."""
    good = [
        "```python\nimport nopacs\nfrom nopacs.v1 import search_pb2\n\nclient = nopacs.Client.from_env()\n"
        "request = search_pb2.SearchRequest(tenant=\"lab1\", query=\"\")\nrequest.page_size = 5\n"
        "answer = client.search.Search(request, timeout=3)\nprint(answer.total_count)\n"
        "client.follow_events(\"lab1\", types=[])\n```",
        "```python\nfor row in client.export(\"lab1\", \"\", format=\"jsonl\"):\n    print(row)\n```",
        "```python\nclient = DICOMwebClient(url)\nclient.store_instances([])\n```",
        "```ts\nimport { clientFromEnv, store } from \"nopacs/node\";\n\nconst client = clientFromEnv();\n"
        "await client.search.search({ tenant: \"lab1\" });\nawait store({ client, tenant: \"lab1\", files: [] });\n```",
        "```ts\nconst study = await client.catalog.getStudy({ tenant: \"lab1\", patientLabel: \"p\", studyLabel: \"s\" });\n```",
    ]
    broken = [
        ("```python\nimport nopacs\n\nnopacs.Nothing()\n```", "nopacs has no Nothing"),
        ("```python\nimport nopacs\nclient = nopacs.Client.from_env()\nclient.find_everything()\n```", "Client has no find_everything"),
        ("```python\nfrom nopacs.v1 import search_pb2\nsearch_pb2.SearchRequest(tenant=\"x\", querry=\"y\")\n```", "no field querry"),
        ("```python\nimport nopacs\nclient = nopacs.Client.from_env()\nclient.store(\"lab1\", [], max_wait=3)\n```", "takes no max_wait"),
        ("```python\nfor row in client.exportt(\"lab1\", \"\", formatt=\"jsonl\"):\n    print(row)\n```", "Client has no exportt"),
        ("```python\nfor row in client.export(\"lab1\", \"\", formatt=\"jsonl\"):\n    print(row)\n```", "client.export takes no formatt"),
        ("```python\nimport nopacs\nc = nopacs.Client.from_env()\nc.exportt(\"lab1\")\n```", "Client has no exportt"),
        ("```python\nfrom nopacs.v1 import search_pb2\nclient.search.Search(search_pb2.SearchRequest(), timout=1)\n```", "takes no timout"),
        ("```python\nfrom nopacs.v1 import search_pb2\nreq = search_pb2.SearchRequest()\nreq.querry = \"x\"\n```", "has no field querry"),
        ("```python\nfrom nopacs.v1 import search_pb2\nanswer = client.search.Search(search_pb2.SearchRequest())\nprint(answer.totl_count)\n```", "has no field totl_count"),
        ("```ts\nimport { clientFromEnv, storeEverything } from \"nopacs/node\";\n```", "exports no storeEverything"),
        ("```ts\nawait client.search.searchAll({});\n```", "has no method searchAll"),
        ("```ts\nawait client.search.search({ tenant: \"x\", querry: \"y\" });\n```", "takes no querry"),
        ("```ts\nimport { store } from \"nopacs/node\";\nawait store({ client, tenant: \"x\", folder: [] });\n```", "store takes no folder"),
        ("```ts\nimport { fetchPackage } from \"nopacs/node\";\nawait fetchPackage(link, \"./out\", { timeout: 5 });\n```", "fetchPackage takes no timeout"),
        ("```ts\nimport { createNopacsClient } from \"nopacs/node\";\ncreateNopacsClient({ baseUrl: \"x\", keey: \"y\" });\n```", "createNopacsClient takes no keey"),
        ("```ts\nimport { clientFromEnv } from \"nopacs/node\";\nclientFromEnv(process.env, { retries: 3 });\n```", "clientFromEnv takes no retries"),
        ("```python\n# from examples/health.py\nsys.exit(len(sys.argv))\n```", "is not a run of lines"),
    ]
    with tempfile.TemporaryDirectory() as tmp:
        os.makedirs(os.path.join(tmp, "docs", "use"))
        os.makedirs(os.path.join(tmp, "clients"))
        for name in ("python", "typescript"):
            os.symlink(os.path.abspath(os.path.join(root, "clients", name)), os.path.join(tmp, "clients", name))
        good_page = os.path.join("docs", "use", "good" + MD)
        bad_page = os.path.join("docs", "use", "bad" + MD)
        with open(os.path.join(tmp, good_page), "w", encoding="utf-8") as f:
            f.write("# Good\n\n" + "\n\n".join(good) + "\n")
        with open(os.path.join(tmp, bad_page), "w", encoding="utf-8") as f:
            f.write("# Bad\n\n" + "\n\n".join(b for b, _ in broken) + "\n")
        got = failures(tmp)
    problems = []
    if any(line.startswith(good_page) for line in got):
        problems.append("a good sample was refused")
    for _, expected in broken:
        if not any(expected in line for line in got):
            problems.append("no failure said: " + expected)
    if problems:
        print("doc-snippets self-test: " + "; ".join(problems))
        for line in got:
            print("  " + line)
        return 1
    return 0


def main(argv):
    """Runs the check (or its self-test); returns the exit status."""
    if argv and argv[0] == "--self-test":
        return self_test()
    root = argv[0] if argv else "."
    found = failures(root)
    for line in found:
        print(line)
    return 1 if found else 0
