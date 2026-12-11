# Policy Manager SDK for Python

A client of Verdict's HTTP decision interface. Standard library only, Python 3.9 or later.

The package is not published to a registry. Install it from a checkout:

```bash
pip install ./sdk/python
```

```python
import os
from policy_manager import Client, PolicyManagerError

pm = Client("https://verdict.internal:8181", api_key=os.environ["VERDICT_API_KEY"])

try:
    d = pm.decide("refund-approval", {"amount": 40})
except PolicyManagerError as e:
    # No decision. Do not refund.
    raise

if d.is_outcome("APPROVE") and not d.advisory:
    ...  # refund, and carry out d.obligations
```

## Errors are never decisions

`decide` returns a `Decision` or raises `PolicyManagerError`. A failed connection, a timeout, a refused key, an unknown policy and an answer that is not a decision all raise. The error has `code` (a code of the runtime's error model, or `TRANSPORT` or `BAD_RESPONSE`), `message`, and `status` (the HTTP status, 0 when there was no answer).

A decision is not always a yes. `d.status` is `FIRED`, `NOT_APPLICABLE`, `INDETERMINATE` or `ESCALATE`; `d.outcome` is `None` unless it is `FIRED`. `d.is_outcome(v)` is true only for a fired decision with that outcome, and tells `True` from `1`. `if d:` raises `TypeError`, because it would be true for a denial: write the comparison.

Other fields: `d.reason`, `d.obligations`, `d.trace` (the whole trace), and `d.policy`, `d.version`, `d.mode`, `d.bundle`, `d.fired`, `d.advisory`.

## Batches

```python
results = pm.decide_batch([
    {"policy": "refund-approval", "input": {"amount": 40}},
    {"policy": "refund-approval", "input": {"amount": 4000}, "version": 3},
])
for r in results:
    if isinstance(r, PolicyManagerError):
        ...
```

The call raises when the whole request failed. Otherwise each entry is a `Decision` or a `PolicyManagerError`, in the order of the requests. The runtime must have its batch endpoint enabled.

## Options

`Client(base_url, api_key=None, timeout=2.0, ssl_context=None)`

- `timeout` is in seconds and applies to connecting and to each read.
- `ssl_context` replaces the default TLS context, for a private certificate authority or a client certificate.

Limits to know about:

- Every call opens a new connection. For many decisions per second from one process, use the batch call, or put the runtime on the same host.
- Proxy settings of the environment are not used, and redirects are not followed.
- No retries. At most 16 MiB of an answer is read.
- There is no asyncio client. Call it from a thread (`asyncio.to_thread`).

## Tests

```bash
python3 -m unittest discover -s tests     # in this directory
go test -count=1 -v ./sdk/                # the conformance harness, from the repository
```
