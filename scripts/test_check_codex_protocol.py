"""Offline mutations of a small, synthetic Codex protocol export."""

import copy
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

if __package__:
    from . import check_codex_protocol as protocol
else:
    import check_codex_protocol as protocol


def field(kind):
    if kind.endswith("|null"):
        return {"anyOf": [field(kind[:-5]), {"type": "null"}]}
    if kind.endswith("[]"):
        return {"type": "array", "items": field(kind[:-2])}
    if kind.endswith("{}"):
        return {"type": "object", "additionalProperties": field(kind[:-2])}
    if kind == "any":
        return True
    if kind in ("string", "integer", "boolean", "object", "array"):
        return {"type": kind}
    return {"$ref": "#/definitions/" + kind}


def obj(fields, **tags):
    props = {k.rstrip("?"): field(v) for k, v in fields.items()}
    props.update({k: {"type": "string", "enum": [v]} for k, v in tags.items()})
    required = [k for k in props if k + "?" not in fields]
    return {"type": "object", "properties": props, "required": required}


def fixture():
    # Supply unrelated dependencies from the local contract. Model the
    # mixed unions, nullable refs and metadata of the wire format explicitly.
    contract = protocol.read(protocol.BASELINE)
    defs = {
        "v2/RequestId": {"anyOf": [field("integer"), field("string")]},
        "JSONRPCResponse": obj({"id": "v2/RequestId", "result": "any"}),
        "JSONRPCError": obj({"id": "v2/RequestId", "error": "JSONRPCErrorError"}),
        "JSONRPCErrorError": obj({"code": "integer", "message": "string"}),
        "DynamicToolCallResponse": {
            "anyOf": [field("DynamicToolCallContentItems"), obj({"success": "boolean", "structuredContent": "any"})],
            "oneOf": [{"required": ["contentItems"]}, {"required": ["structuredContent"]}],
        },
    }
    for name in ("AbsolutePathBuf", "LegacyAppPathString", "ReasoningEffort"):
        defs["v2/" + name] = field("string")
    for name in ("v2/TurnError", "AdditionalPermissionProfile", "NetworkApprovalContext"):
        defs[name] = obj({})
    for group in ("ClientRequest", "ClientNotification", "ServerRequest", "ServerNotification"):
        branches = []
        for method, params in contract[group].items():
            fields = {"id": "v2/RequestId"} if group.endswith("Request") else {}
            if params:
                fields["params"] = params
            branches.append(obj(fields, method=method))
        defs[group] = {"oneOf": branches}
    for path, fields in {**contract["send"], **contract["receive"]}.items():
        name, _, case = path.partition(":")
        if case:
            tag = "mode" if case == "form" else "type"
            defs.setdefault(name, {}).setdefault("oneOf", []).append(obj(fields, **{tag: case}))
        else:
            defs[name] = obj(fields)
    for name, values in {**contract["closedEnums"], **contract["usedEnums"]}.items():
        strings = [v for v in values if not v.startswith("{")]
        variants = [obj({v[1:-1]: "object"}) for v in values if v.startswith("{")]
        enum = {"type": "string", "enum": strings}
        defs[name] = {"oneOf": [enum, *variants]} if variants else enum
    defs["DynamicToolCallParams"] = obj({
        "threadId": "string", "turnId": "string", "callId": "string", "tool": "string",
        "arguments": "any", "supportedResultFormat?": "DynamicToolResultFormat|null",
    })
    defs["DynamicToolCallParams"]["properties"]["namespace"] = {"type": ["string", "null"]}
    defs["InitializeResponse"]["properties"]["codexHome"] = {"allOf": [field("v2/AbsolutePathBuf")]}
    defs["v2/ThreadStartParams"]["properties"]["dynamicTools"]["type"] = ["array", "null"]
    defs["v2/ThreadStartParams"].pop("required")
    defs["v2/TurnStatus"] = {"type": "string", "enum": ["completed", "failed", "inProgress", "interrupted"]}
    defs["v2"] = {k[3:]: defs.pop(k) for k in list(defs) if k.startswith("v2/")}
    return {"definitions": defs}


def branch(group, tag, value):
    return next(b for b in group["oneOf"] if b["properties"][tag]["enum"] == [value])


class CodexProtocolTest(unittest.TestCase):
    def setUp(self):
        self.bundle = fixture()
        self.defs = self.bundle["definitions"]
        self.v2 = self.defs["v2"]
        self.call = self.defs["DynamicToolCallParams"]

    def rejected(self, pattern):
        with self.assertRaisesRegex(ValueError, pattern):
            protocol.check(self.bundle)

    def test_direction_and_metadata(self):
        self.call["properties"]["futureMetadata"] = field("object")
        self.call["required"].append("futureMetadata")
        self.v2["TurnStartParams"]["properties"]["futureMetadata"] = field("string")
        self.v2["TurnStartParams"]["required"].remove("input")
        self.defs["FileChangeApprovalDecision"]["enum"].append("ignoredByClient")
        protocol.check(self.bundle)
        self.v2["TurnStartParams"]["required"].append("futureMetadata")
        self.rejected("TurnStartParams.*futureMetadata")

    def test_known_extensions(self):
        protocol.check(self.bundle)
        del self.call["properties"]["supportedResultFormat"], self.call["properties"]["namespace"]
        del self.defs["DynamicToolResultFormat"]
        protocol.check(self.bundle)

    def test_initialize_and_turn_link(self):
        self.defs["InitializeResponse"]["required"].remove("codexHome")
        self.rejected("InitializeResponse.*codexHome")
        self.defs["InitializeResponse"]["required"].append("codexHome")
        self.v2["TurnStartResponse"]["properties"]["turn"] = field("v2/ThreadListTurn")
        self.rejected("TurnStartResponse.*turn")

    def test_dynamic_identity_and_format(self):
        for name in ("threadId", "turnId", "callId", "arguments", "tool"):
            with self.subTest(field=name):
                saved = self.call["properties"].pop(name)
                self.rejected(name)
                self.call["properties"][name] = saved
                self.call["required"].remove(name)
                self.rejected(name)
                self.call["required"].append(name)
        for name in ("agentId", "CallID", "itemId", "Namespace", "SupportedResultFormat"):
            self.call["properties"][name] = field("string")
            self.rejected(name)
            del self.call["properties"][name]
        self.call["required"].append("namespace")
        self.rejected("namespace")
        self.call["required"].remove("namespace")
        self.defs["DynamicToolResultFormat"]["enum"].append("text")
        self.rejected("DynamicToolResultFormat.*text")

    def test_notifications_and_terminal_state(self):
        item = branch(self.v2["ThreadItem"], "type", "dynamicToolCall")
        item["properties"]["agentId"] = field("string")
        self.rejected("dynamicToolCall.*agentId")
        del item["properties"]["agentId"]
        item["properties"]["success"] = field("string|null")
        self.rejected("dynamicToolCall.*success")
        item["properties"]["success"] = field("boolean|null")
        self.v2["TurnStatus"]["enum"].append("aborted")
        self.rejected("TurnStatus.*aborted")
        self.v2["TurnStatus"]["enum"].pop()
        self.v2["TurnCompletedNotification"]["properties"]["threadId"] = field("string|null")
        self.rejected("TurnCompletedNotification.*threadId")

    def test_response_branch_and_required_fields(self):
        response = self.defs["DynamicToolCallResponse"]
        response["required"] = ["proof"]
        self.rejected("DynamicToolCallResponse.*proof")
        del response["required"]
        first = response["anyOf"].pop(0)
        self.rejected("DynamicToolCallResponse.*contentItems")
        response["anyOf"].append(first)
        response["oneOf"][0]["required"].append("structuredContent")
        self.rejected("DynamicToolCallResponse.*contentItems")
        response["oneOf"][0]["required"].pop()
        self.defs["DynamicToolCallContentItems"]["required"].append("proof")
        self.rejected("DynamicToolCallContentItems.*proof")
        self.defs["DynamicToolCallContentItems"]["required"].pop()
        branch(self.v2["DynamicToolCallOutputContentItem"], "type", "inputText")["required"].append("url")
        self.rejected("inputText.*url")

    def test_approval_and_registration(self):
        self.defs["CommandExecutionApprovalDecision"]["oneOf"][0]["enum"].remove("decline")
        self.rejected("CommandExecutionApprovalDecision.*decline")
        self.defs["CommandExecutionApprovalDecision"]["oneOf"][0]["enum"].append("decline")
        self.defs["GrantedPermissionProfile"]["required"].append("network")
        self.rejected("GrantedPermissionProfile.*network")
        self.defs["GrantedPermissionProfile"]["required"].pop()
        self.v2["ThreadStartParams"]["required"] = ["dynamicTools"]
        self.rejected("ThreadStartParams.*dynamicTools")

    def test_method_association_and_ids(self):
        server = self.defs["ServerRequest"]
        call = branch(server, "method", "item/tool/call")
        server["oneOf"].append(copy.deepcopy(call))
        self.rejected("item/tool/call")
        server["oneOf"].pop()
        call["properties"]["params"] = field("ToolRequestUserInputParams")
        self.rejected("item/tool/call.*params")
        call["properties"]["params"] = field("DynamicToolCallParams")
        call["required"].remove("id")
        self.rejected("item/tool/call.*id")
        call["required"].append("id")
        self.v2["RequestId"]["anyOf"].pop()
        self.rejected("RequestId")

    def test_cli_bundle_and_errors(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / protocol.BUNDLE
            cmd = [sys.executable, "-B", protocol.__file__, "--schema", tmp]
            path.write_text(json.dumps(self.bundle), encoding="utf-8")
            self.assertEqual(subprocess.run(cmd, capture_output=True).returncode, 0)
            group = self.defs["ServerNotification"]
            group["oneOf"].remove(branch(group, "method", "turn/completed"))
            for doc, expected in ((json.dumps(self.bundle), "turn/completed"),
                                  ('{"id":1,"id":2}', "duplicate JSON key"), ("{}", "definitions")):
                path.write_text(doc, encoding="utf-8")
                result = subprocess.run(cmd, capture_output=True, text=True)
                self.assertEqual(result.returncode, 1)
                self.assertIn(expected, result.stderr)
                self.assertNotIn("Traceback", result.stderr)


if __name__ == "__main__":
    unittest.main()
