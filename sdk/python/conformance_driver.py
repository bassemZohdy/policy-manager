"""Driver of the Python SDK for the SDK conformance harness (sdk/README.md).

Reads one request per line, sends it with the SDK, and writes what the SDK
returned.
"""

import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from policy_manager import Client, Decision, PolicyManagerError  # noqa: E402


def expressible(request):
    """Whether the typed API can say this request at all."""
    if not isinstance(request, dict) or set(request) - {"policy", "version", "input"}:
        return False
    if not isinstance(request.get("policy"), str) or not isinstance(request.get("input"), dict):
        return False
    version = request.get("version", 1)
    if "version" in request and version is None:
        return False
    return isinstance(version, int) and not isinstance(version, bool)


def answer(message):
    client = Client(
        message.get("baseUrl") or os.environ["PM_SDK_BASE_URL"],
        api_key=message.get("apiKey") or os.environ.get("PM_SDK_API_KEY"),
    )
    request = message.get("request")
    if not expressible(request):
        return {"notExpressible": True}
    try:
        if message["op"] == "decide":
            result = client.decide(request["policy"], request["input"], request.get("version"))
        elif message["op"] == "batch":
            result = client.decide_batch([request])[0]
        else:
            return {"error": {"code": "DRIVER", "message": "unknown op"}}
    except PolicyManagerError as e:
        result = e
    if isinstance(result, PolicyManagerError):
        return {"error": {"code": result.code, "message": result.message}}
    assert isinstance(result, Decision)
    # The output is written from what a program reads, so that a field
    # the SDK got wrong fails a vector.
    trace = dict(result.trace)
    trace.update(policy=result.policy, version=result.version, mode=result.mode, bundle=result.bundle)
    output = {"status": result.status, "obligations": result.obligations, "trace": trace}
    if result.outcome is not None:
        output["outcome"] = result.outcome
    if result.reason:
        output["reason"] = result.reason
    return {"output": output}


def main():
    print(json.dumps({"ready": True, "sdk": "python"}), flush=True)
    for line in sys.stdin:
        try:
            reply = answer(json.loads(line))
        except Exception as e:  # the harness must get a line back, whatever happens
            reply = {"error": {"code": "DRIVER", "message": f"{e.__class__.__name__}: {e}"}}
        print(json.dumps(reply), flush=True)


if __name__ == "__main__":
    main()
