"""Exercise a packaged vendor runtime without device access or model calls."""

import json
import socket
import sys
import uuid

key = uuid.uuid4().hex * 2
model = "fixture"


def call(op, arg=None, **data):
    with socket.socket(socket.AF_UNIX) as s:
        s.settimeout(5)
        s.connect(sys.argv[1])
        s.sendall(json.dumps(dict(key=key, op=op, arg=arg, **data)).encode() + b"\n")
        with s.makefile("rb") as reader:
            packet = json.loads(reader.readline())
            if "infer" in packet:
                assert op == "submit" and packet["infer"]["model"] == model
                assert packet["infer"]["messages"][-1]["content"] == "Hello"
                s.sendall(
                    b'data: {"choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":null}]}\n\ndata: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n'
                )
                s.shutdown(socket.SHUT_WR)
                assert json.loads(reader.readline())["result"]["value"]["finished"]
            assert packet["result"]["ok"], op
            return packet["result"]["value"]


print(call("ping"))
day = "2026-01-05"
assert (
    call("dashboard", day, week={day: {"Demo": {"total_tokens": 55}}}, agents={})[
        "week"
    ][0]["total"]
    == 55
)
assert (
    call(
        "storage",
        "overview",
        data={
            "status": "ok",
            "data": {
                "total_bytes": 60,
                "used_bytes": 10,
                "remaining_bytes": 50,
                "details": [],
            },
        },
    )["value"]["total_bytes"]
    == 60
)
assert call("catalog", data=[{"name": "sample", "id": "model"}])[0]["label"] == "sample"
call("open", model=model)
v = call("read", {"kind": "view"})
ref = dict(
    scopeEpoch=v["scopeEpoch"],
    viewEpoch=v["viewEpoch"],
    conversationId=v["selectedConversationId"],
)
reply = call(
    "submit",
    dict(
        ref,
        intentId=uuid.uuid4().hex,
        modelGeneration=1,
        modelChoiceId=model,
        draft="Hello",
        thinking="off",
    ),
)
assert reply["accepted"], reply
text = call(
    "read",
    dict(
        ref,
        kind="text",
        runId=reply["receipt"]["runId"],
        cursor=dict(segment=0, offset=0),
    ),
)
assert text["chunks"][-1]["text"] == "OK" and text["head"]["status"] == "completed"
print("Original dashboard, storage, model directory and chat passed")
assert call("transcript")["messages"] == [
    {"role": "user", "content": "Hello"},
    {"role": "assistant", "content": "OK"},
]
scope = dict(token=1, authorityGeneration=1, targetGeneration=1)
assert (
    call(
        "vault",
        dict(scope, offset=0),
        data=dict(items=[], total=0, offset=0, limit=100),
    )["value"]["files"]
    == []
)
assert call("agents", dict(scope, fresh=True), data=dict(app=[]))["value"]["apps"] == []
print("Transcript, Vault and Agent Store passed")
