"""Check the Codex app-server wire shapes used by internal/driver/codex.

Export with a trusted local binary in a fresh directory:
  codex app-server generate-json-schema --experimental --out DIR
  python scripts/check_codex_protocol.py --schema DIR
Or use --codex PATH to export in a temporary home and check in one step.

In the contract, a field ending in ? can be omitted on the wire. Types use
definition paths, [] for items, {} for map values and |null for nullable
inputs. A colon selects a tagged variant. Closed enums reject new values,
used enums allow additions. Braced enum names denote object variants.
"""

import argparse
import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path


BASELINE = Path(__file__).resolve().parents[1] / "protocol/codex-contract.json"
BUNDLE = "codex_app_server_protocol.schemas.json"


def unique(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(f"duplicate JSON key {key!r}")
        result[key] = value
    return result


def read(path):
    return json.loads(path.read_bytes(), object_pairs_hook=unique)


def require(ok, message):
    if not ok:
        raise ValueError(message)


def variant(schema, key, tag, path):
    matches = []
    for branch in schema["oneOf"]:
        field = branch.get("properties", {}).get(key, {})
        if tag in field.get("enum", []):
            require(field.get("type") == "string" and field["enum"] == [tag],
                    f"{path}: ambiguous {key}")
            matches.append(branch)
    require(len(matches) == 1, f"{path}: expected one {key} match, got {len(matches)}")
    branch = matches[0]
    # Some unions declare fields shared by every branch on the parent.
    common = schema.get("properties", {})
    require(not common.keys() & branch["properties"].keys(), f"{path}: conflicting declarations")
    return {**branch, "properties": {**common, **branch["properties"]},
            "required": [*schema.get("required", []), *branch.get("required", [])]}


def field_type(field, expected):
    # The generator uses a singleton allOf to attach documentation to a ref.
    if field is True:
        return "any"
    if sum(k in field for k in ("type", "$ref", "allOf", "anyOf", "oneOf")) > 1:
        return "conflicting type constraints"
    if "allOf" in field:
        inner, = field["allOf"]
        return field_type(inner, expected)
    if "anyOf" in field:
        types = [field_type(part, expected) for part in field["anyOf"]]
        if len(types) == 2 and "null" in types:
            types.remove("null")
            return types[0] + "|null"
        return str(types)
    if "enum" in field or "const" in field or "oneOf" in field:
        return "constrained value"
    if "$ref" in field:
        require(field["$ref"].startswith("#/definitions/"), "expected local definition reference")
        return field["$ref"].removeprefix("#/definitions/")
    kind = field.get("type", "any")
    nullable = isinstance(kind, list) and "null" in kind
    if nullable:
        kind, = [t for t in kind if t != "null"]
    if kind == "array" and expected.endswith("[]"):
        kind = field_type(field["items"], expected[:-2]) + "[]"
    if kind == "object" and expected.endswith("{}"):
        kind = field_type(field["additionalProperties"], expected[:-2]) + "{}"
    return kind + ("|null" if nullable else "")


def check_object(path, schema, fields, sending, *, tag=None, forbidden=()):
    require(schema.get("type") == "object", f"{path}: expected object")
    props = schema.get("properties", {})
    required = set(schema.get("required", []))
    guaranteed = {k for k in fields if not k.endswith("?")}
    if tag:
        guaranteed.add(tag)
    if path == "v2/ThreadInjectItemsResponse":
        require(not required, f"{path}: expected empty receipt, now requires {sorted(required)}")
    elif sending:
        extra = required - guaranteed
        require(not extra, f"{path}: StarsCode does not always send {sorted(extra)}")
    else:
        missing = guaranteed - required
        require(not missing, f"{path}: no longer required {sorted(missing)}")

    names = {k.rstrip("?") for k in fields} | guaranteed
    reserved = {name.casefold() for name in names | set(forbidden)}
    for name in (props.keys() | required) - names:
        require(name.casefold() not in reserved, f"{path}.{name}: conflicting field")
    for key, want in fields.items():
        name = key.rstrip("?")
        where = f"{path}.{name}"
        if name in ("namespace", "supportedResultFormat"):
            require(name not in required, f"{where}: must stay optional")
            if name not in props:
                continue
        require(name in props, f"{where}: missing field")
        actual = field_type(props[name], want.removesuffix("|null"))
        # The client never needs null as an alternative for concrete values.
        if sending:
            actual = actual.removesuffix("|null")
        require(actual == want, f"{where}: expected {want}, got {actual}")


def enum_values(schema):
    values = []
    for part in schema.get("oneOf", [schema]):
        if part.get("type") == "object":
            # Command approval also has two object-valued policy amendments.
            key, = part["required"]
            require(key in part["properties"], f"missing enum variant {key}")
            values.append("{" + key + "}")
        else:
            require(part.get("type") == "string", "expected string enum")
            values.extend(part["enum"])
    require(len(values) == len(set(values)), "duplicate enum variant")
    return set(values)


def check(bundle):
    contract = read(BASELINE)
    path = "definitions"
    try:
        defs = bundle["definitions"]
        defs = {**defs, **{"v2/" + key: value for key, value in defs["v2"].items()}}
        path = "v2/RequestId"
        require("type" not in defs[path], "unexpected restriction on request IDs")
        ids = [field_type(part, "") for part in defs[path]["anyOf"]]
        require(sorted(ids) == ["integer", "string"], "expected integer and string IDs")
        for path, kind in {
            "v2/AbsolutePathBuf": "string", "v2/LegacyAppPathString": "string",
            "v2/ReasoningEffort": "string", "v2/TurnError": "object",
            "AdditionalPermissionProfile": "object", "NetworkApprovalContext": "object",
        }.items():
            require(field_type(defs[path], kind) == kind, f"expected {kind}")

        for path, fields in {
            "JSONRPCResponse": {"id": "v2/RequestId", "result": "any"},
            "JSONRPCError": {"id": "v2/RequestId", "error": "JSONRPCErrorError"},
            "JSONRPCErrorError": {"code": "integer", "message": "string"},
        }.items():
            for sending in (False, True):
                check_object(path, defs[path], fields, sending, forbidden=("method", "result", "error"))

        for group in ("ClientRequest", "ClientNotification", "ServerRequest", "ServerNotification"):
            for method, params in contract[group].items():
                path = f"{group}.{method}"
                fields = {"id": "v2/RequestId"} if group.endswith("Request") else {}
                if params:
                    fields["params"] = params
                branch = variant(defs[group], "method", method, path)
                check_object(path, branch, fields, group.startswith("Client"),
                             tag="method", forbidden=("id", "result", "error"))

        for direction in ("send", "receive"):
            for path, fields in contract[direction].items():
                name, _, case = path.partition(":")
                schema = defs[name]
                tag = None
                if case:
                    tag = "mode" if name == "McpServerElicitationRequestParams" else "type"
                    schema = variant(schema, tag, case, path)
                forbidden = ()
                if path in ("DynamicToolCallParams", "v2/ThreadItem:dynamicToolCall",
                            "v2/ItemStartedNotification", "v2/ItemCompletedNotification"):
                    forbidden = ("id", "agentId", "callId", "itemId", "threadId", "turnId")
                check_object(path, schema, fields, direction == "send", tag=tag, forbidden=forbidden)

        # JSONRPCResponse.result is untyped. Check the named reply and the
        # contentItems alternative StarsCode sends, not just a detached type.
        path = "DynamicToolCallResponse"
        reply = defs[path]
        sent = {"success", "contentItems"}
        branches = [part for part in reply["anyOf"]
                    if part.get("$ref") == "#/definitions/DynamicToolCallContentItems"]
        require(len(branches) == 1, "expected one contentItems response branch")
        choices = [part for part in reply["oneOf"] if set(part["required"]) <= sent]
        require(len(choices) == 1 and "contentItems" in choices[0]["required"],
                "contentItems response selector changed")
        for part in (reply, branches[0], choices[0]):
            extra = set(part.get("required", [])) - sent
            require(not extra, f"new required response fields {sorted(extra)}")
            require(part.get("type", "object") == "object", "expected an object response")
            require(not part.get("properties", {}).keys() & sent, "conflicting contentItems response fields")

        has_format = "supportedResultFormat" in defs["DynamicToolCallParams"]["properties"]
        for group in ("closedEnums", "usedEnums"):
            for path, expected in contract[group].items():
                if path == "DynamicToolResultFormat" and not has_format:
                    continue
                actual = enum_values(defs[path])
                require(set(expected) <= actual, f"missing enum values {sorted(set(expected) - actual)}")
                if group == "closedEnums":
                    require(actual == set(expected), f"unknown enum values {sorted(actual - set(expected))}")
    except (KeyError, TypeError, AttributeError, ValueError) as exc:
        if isinstance(exc, ValueError) and str(exc).startswith(path):
            raise
        raise ValueError(f"{path}: {exc}") from exc


def export(executable):
    executable = executable.resolve(strict=True)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        env = {k: os.environ[k] for k in ("SystemRoot", "WINDIR", "COMSPEC") if k in os.environ}
        for key in ("HOME", "USERPROFILE", "CODEX_HOME", "APPDATA", "LOCALAPPDATA", "TMP", "TEMP"):
            (root / key).mkdir()
            env[key] = str(root / key)
        subprocess.run([executable, "app-server", "generate-json-schema", "--experimental",
                        "--out", root / "schema"], env=env, cwd=root, stdin=subprocess.DEVNULL,
                       timeout=45, check=True)
        return read(root / "schema" / BUNDLE)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--schema", type=Path, help="existing export directory or full JSON bundle")
    source.add_argument("--codex", type=Path, help="explicit path to a trusted local Codex binary")
    args = parser.parse_args()
    try:
        if args.schema:
            path = args.schema
            bundle = read(path / BUNDLE if path.is_dir() else path)
        else:
            bundle = export(args.codex)
        check(bundle)
    except (OSError, subprocess.SubprocessError, ValueError, KeyError, TypeError) as exc:
        print(f"Codex protocol check failed: {exc}", file=sys.stderr)
        print("Use the full generate-json-schema --experimental export.", file=sys.stderr)
        return 1
    print("Codex protocol matches the StarsCode contract.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
