"""The client. Standard library only."""

from __future__ import annotations

import http.client
import json
import socket
import ssl
from typing import Any, Iterable, List, Mapping, Optional, Union
from urllib.parse import urlsplit

# Statuses of a decision.
FIRED = "FIRED"  # the policy decided: outcome is set
NOT_APPLICABLE = "NOT_APPLICABLE"  # nothing in the policy applies to this input
INDETERMINATE = "INDETERMINATE"  # the policy could not be evaluated
ESCALATE = "ESCALATE"  # the policy hands the decision to a person

# Error codes this package adds to the codes of the runtime
# (MALFORMED_REQUEST, UNAUTHENTICATED, POLICY_NOT_FOUND, VERSION_NOT_FOUND,
# REQUEST_TOO_LARGE, NO_BUNDLE, TIMEOUT, INTERNAL, ...).
TRANSPORT = "TRANSPORT"  # no answer: the connection failed or the deadline passed
BAD_RESPONSE = "BAD_RESPONSE"  # an answer that is neither a decision nor an error of the runtime

_MAX_RESPONSE_BYTES = 16 << 20


class PolicyManagerError(Exception):
    """A request that got no decision.

    code is a code of the runtime's error model, or TRANSPORT or
    BAD_RESPONSE. status is the HTTP status, 0 when there was no answer.
    """

    def __init__(self, code: str, message: str, status: int = 0):
        super().__init__(f"{code}: {message}" if not status else f"{code} (HTTP {status}): {message}")
        self.code = code
        self.message = message
        self.status = status


def _same(a: Any, b: Any) -> bool:
    # True == 1 in Python; an outcome of true is not the number one.
    if isinstance(a, bool) != isinstance(b, bool):
        return False
    return a == b


class Decision:
    """The answer of the runtime (the output contract)."""

    __slots__ = ("status", "outcome", "reason", "obligations", "trace")

    def __init__(self, document: Mapping[str, Any], status: int = 200):
        def bad(what: str) -> PolicyManagerError:
            return PolicyManagerError(BAD_RESPONSE, "the answer is not a decision: " + what, status)

        if not isinstance(document, dict):
            raise bad("not an object")
        self.status: str = document.get("status")  # type: ignore[assignment]
        if self.status not in (FIRED, NOT_APPLICABLE, INDETERMINATE, ESCALATE):
            raise bad("unknown status")
        #: None unless status is FIRED.
        self.outcome: Any = document.get("outcome")
        if self.status == FIRED and self.outcome is None:
            raise bad("FIRED without an outcome")
        reason = document.get("reason", "")
        self.reason: str = reason if isinstance(reason, str) else ""
        obligations = document.get("obligations")
        if not isinstance(obligations, list) or not all(isinstance(o, dict) for o in obligations):
            raise bad("no obligations")
        self.obligations: List[dict] = obligations
        trace = document.get("trace")
        if (
            not isinstance(trace, dict)
            or not isinstance(trace.get("policy"), str)
            or not trace.get("policy")
            or isinstance(trace.get("version"), bool)
            or not isinstance(trace.get("version"), int)
            or not isinstance(trace.get("mode"), str)
        ):
            raise bad("a trace without policy, version or mode")
        #: The whole trace as the runtime sent it.
        self.trace: dict = trace

    @property
    def policy(self) -> str:
        return self.trace["policy"]

    @property
    def version(self) -> int:
        return self.trace["version"]

    @property
    def mode(self) -> str:
        """enforce, advisory or shadow."""
        return self.trace["mode"]

    @property
    def bundle(self) -> str:
        return self.trace.get("bundle", "")

    @property
    def fired(self) -> bool:
        return self.status == FIRED

    @property
    def advisory(self) -> bool:
        """An advisory version answered: the decision is advice."""
        return self.mode == "advisory"

    def is_outcome(self, outcome: Any) -> bool:
        """Whether the policy decided with exactly this outcome.

        False for every status but FIRED, so a missing or failed decision
        never equals an outcome.
        """
        return self.status == FIRED and self.outcome is not None and _same(self.outcome, outcome)

    def __bool__(self) -> bool:
        # `if client.decide(...):` would be true for a denial.
        raise TypeError("a Decision has no truth value: compare with is_outcome(...) or read status")

    def __repr__(self) -> str:
        return f"Decision(status={self.status!r}, outcome={self.outcome!r}, policy={self.policy!r}, version={self.version!r})"


class Client:
    """Calls one runtime over its HTTP decision interface.

    base_url is for example "http://127.0.0.1:8080". api_key is sent as a
    bearer token. timeout bounds each call, in seconds. ssl_context is for
    https with a private certificate authority or a client certificate.

    A Client holds no connection between calls, so it can be shared by
    threads. Redirects are not followed and proxies from the environment
    are not used: the key and the input go to base_url and nowhere else.
    """

    def __init__(
        self,
        base_url: str,
        api_key: Optional[str] = None,
        timeout: float = 2.0,
        ssl_context: Optional[ssl.SSLContext] = None,
    ):
        parts = urlsplit(base_url)
        if parts.scheme not in ("http", "https") or not parts.hostname:
            raise ValueError(f"{base_url!r} is not an http or https URL")
        self._https = parts.scheme == "https"
        self._host = parts.hostname
        self._port = parts.port
        self._prefix = parts.path.rstrip("/")
        self._key = api_key
        self._timeout = timeout
        self._ssl = ssl_context

    @staticmethod
    def _wire(policy: str, input: Mapping[str, Any], version: Optional[int]) -> dict:
        if not isinstance(policy, str):
            raise TypeError("policy must be a string")
        if not isinstance(input, Mapping):
            raise TypeError("input must be a mapping")
        if version is not None and (isinstance(version, bool) or not isinstance(version, int)):
            raise TypeError("version must be an integer or None")
        body = {"policy": policy, "input": dict(input)}
        if version is not None:
            body["version"] = version
        return body

    def _post(self, path: str, body: Any) -> "tuple[int, Any]":
        try:
            data = json.dumps(body, allow_nan=False).encode("utf-8")
        except (TypeError, ValueError) as e:
            raise PolicyManagerError(BAD_RESPONSE, f"the request cannot be written as JSON: {e}") from e
        headers = {"Content-Type": "application/json", "Accept": "application/json"}
        if self._key:
            headers["Authorization"] = "Bearer " + self._key
        if self._https:
            conn: http.client.HTTPConnection = http.client.HTTPSConnection(
                self._host, self._port, timeout=self._timeout, context=self._ssl or ssl.create_default_context()
            )
        else:
            conn = http.client.HTTPConnection(self._host, self._port, timeout=self._timeout)
        try:
            conn.request("POST", self._prefix + path, body=data, headers=headers)
            response = conn.getresponse()
            status = response.status
            raw = response.read(_MAX_RESPONSE_BYTES + 1)
        except socket.timeout as e:
            raise PolicyManagerError(TRANSPORT, "the runtime did not answer: timeout") from e
        except (OSError, http.client.HTTPException) as e:
            raise PolicyManagerError(TRANSPORT, f"the runtime did not answer: {e.__class__.__name__}: {e}") from e
        finally:
            conn.close()
        if len(raw) > _MAX_RESPONSE_BYTES:
            raise PolicyManagerError(BAD_RESPONSE, "the answer is larger than 16 MiB", status)
        try:
            document = json.loads(raw.decode("utf-8"))
        except (ValueError, UnicodeDecodeError):
            document = None
        if status != 200:
            error = document.get("error") if isinstance(document, dict) else None
            if isinstance(error, dict) and isinstance(error.get("code"), str) and error["code"]:
                message = error.get("message")
                raise PolicyManagerError(error["code"], message if isinstance(message, str) else "", status)
            raise PolicyManagerError(
                BAD_RESPONSE, "the answer is not an error of the runtime; is this the address of a Verdict?", status
            )
        if not isinstance(document, dict):
            raise PolicyManagerError(BAD_RESPONSE, "the answer is not a JSON object", status)
        return status, document

    def decide(self, policy: str, input: Mapping[str, Any], version: Optional[int] = None) -> Decision:
        """One decision. version None asks the active version.

        Raises PolicyManagerError when there is no decision.
        """
        status, document = self._post("/v1/decide", self._wire(policy, input, version))
        return Decision(document, status)

    def decide_batch(self, requests: Iterable[Mapping[str, Any]]) -> List[Union[Decision, PolicyManagerError]]:
        """Several decisions in one call, all against the same bundle.

        Each request is a mapping with "policy", "input" and optionally
        "version". The runtime needs interfaces.http.endpoints.batch.

        The result has one entry per request, in order: a Decision, or the
        PolicyManagerError a single request would have raised. It is
        returned, not raised, so check each entry. An error of the call as
        a whole is raised.
        """
        wire = []
        for r in requests:
            if not isinstance(r, Mapping) or set(r) - {"policy", "input", "version"}:
                raise TypeError('a request is a mapping with "policy", "input" and optionally "version"')
            wire.append(self._wire(r.get("policy"), r.get("input", {}), r.get("version")))  # type: ignore[arg-type]
        status, document = self._post("/v1/decide/batch", {"requests": wire})
        results = document.get("results")
        if not isinstance(results, list) or len(results) != len(wire):
            raise PolicyManagerError(BAD_RESPONSE, "the answer does not have one result for each request", status)
        out: List[Union[Decision, PolicyManagerError]] = []
        for entry in results:
            if isinstance(entry, dict) and entry.get("output") is not None:
                try:
                    out.append(Decision(entry["output"], status))
                except PolicyManagerError as e:
                    out.append(e)
            elif isinstance(entry, dict) and isinstance(entry.get("error"), dict) and isinstance(entry["error"].get("code"), str) and entry["error"]["code"]:
                message = entry["error"].get("message")
                out.append(PolicyManagerError(entry["error"]["code"], message if isinstance(message, str) else ""))
            else:
                out.append(PolicyManagerError(BAD_RESPONSE, "a result that is neither an output nor an error", status))
        return out
