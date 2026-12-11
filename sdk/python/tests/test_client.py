import http.server
import json
import os
import sys
import threading
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from policy_manager import BAD_RESPONSE, TRANSPORT, Client, Decision, PolicyManagerError  # noqa: E402

TRACE = {"policy": "access", "version": 3, "bundle": "sha256:abc", "mode": "enforce", "evaluated": [{"rule": "admins", "status": "FIRED"}]}
FIRED = {"status": "FIRED", "outcome": "ALLOW", "reason": "Admins may", "obligations": [{"type": "log"}], "trace": TRACE}


class Runtime:
    """A stand-in for a Verdict that answers what the test tells it to."""

    def __init__(self):
        self.status, self.body, self.seen, self.delay = 200, json.dumps(FIRED), [], None
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                sent = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                outer.seen.append((self.path, dict(self.headers), sent))
                if outer.delay:
                    outer.delay.wait(5)
                body = outer.body if isinstance(outer.body, bytes) else outer.body.encode()
                self.send_response(outer.status)
                if outer.status in (301, 302, 307):
                    self.send_header("Location", "http://127.0.0.1:1/elsewhere")
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args):
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.handle_error = lambda *args: None  # a client that gave up is not news
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]

    def close(self):
        self.server.shutdown()
        self.server.server_close()


class ClientTest(unittest.TestCase):
    def setUp(self):
        self.runtime = Runtime()
        self.addCleanup(self.runtime.close)
        self.pm = Client(self.runtime.url + "/", api_key="the-key")

    def answer(self, status, body):
        self.runtime.status = status
        self.runtime.body = body if isinstance(body, (str, bytes)) else json.dumps(body)

    def test_decide(self):
        d = self.pm.decide("access", {"role": "admin"}, version=3)
        path, headers, sent = self.runtime.seen[0]
        self.assertEqual(path, "/v1/decide")
        self.assertEqual(headers["Authorization"], "Bearer the-key")
        self.assertEqual(headers["Content-Type"], "application/json")
        self.assertEqual(json.loads(sent), {"policy": "access", "version": 3, "input": {"role": "admin"}})
        self.assertEqual((d.status, d.outcome, d.reason, d.obligations), ("FIRED", "ALLOW", "Admins may", [{"type": "log"}]))
        self.assertEqual((d.policy, d.version, d.mode, d.bundle), ("access", 3, "enforce", "sha256:abc"))
        self.assertEqual(len(d.trace["evaluated"]), 1)
        self.assertTrue(d.fired and d.is_outcome("ALLOW"))
        self.assertFalse(d.is_outcome("DENY") or d.is_outcome(True) or d.advisory)
        with self.assertRaises(TypeError):  # `if decision:` would be true for a denial
            bool(d)
        # Without a version none is sent.
        self.pm.decide("access", {})
        self.assertEqual(json.loads(self.runtime.seen[1][2]), {"policy": "access", "input": {}})

    def test_is_outcome_is_never_true_without_a_decision(self):
        for status in ("NOT_APPLICABLE", "INDETERMINATE", "ESCALATE"):
            d = Decision({"status": status, "outcome": "ALLOW", "obligations": [], "trace": TRACE})
            self.assertFalse(d.is_outcome("ALLOW"), status)
            self.assertFalse(d.fired)
        yes = Decision({"status": "FIRED", "outcome": True, "obligations": [], "trace": TRACE})
        self.assertTrue(yes.is_outcome(True))
        self.assertFalse(yes.is_outcome(1), "true is not the number one")
        one = Decision({"status": "FIRED", "outcome": 1, "obligations": [], "trace": TRACE})
        self.assertFalse(one.is_outcome(True))
        self.assertTrue(one.is_outcome(1.0), "numbers compare by value")
        self.assertTrue(Decision({"status": "FIRED", "outcome": "A", "obligations": [], "trace": dict(TRACE, mode="advisory")}).advisory)

    def test_everything_that_is_not_a_decision_raises(self):
        error = lambda code: {"error": {"code": code, "message": "no"}}  # noqa: E731
        cases = {
            "an error of the runtime": (404, error("POLICY_NOT_FOUND"), "POLICY_NOT_FOUND"),
            "no bundle": (503, error("NO_BUNDLE"), "NO_BUNDLE"),
            "unauthenticated": (401, error("UNAUTHENTICATED"), "UNAUTHENTICATED"),
            "an error page of something else": (502, "<html>Bad Gateway</html>", BAD_RESPONSE),
            "an error status with a decision": (500, FIRED, BAD_RESPONSE),
            "200 that is not JSON": (200, "OK", BAD_RESPONSE),
            "200 with a list": (200, [], BAD_RESPONSE),
            "200 with an unknown status": (200, dict(FIRED, status="ALLOWED"), BAD_RESPONSE),
            "200 with an outcome and no status": (200, {k: v for k, v in FIRED.items() if k != "status"}, BAD_RESPONSE),
            "FIRED without an outcome": (200, {k: v for k, v in FIRED.items() if k != "outcome"}, BAD_RESPONSE),
            "a decision without a trace": (200, {k: v for k, v in FIRED.items() if k != "trace"}, BAD_RESPONSE),
            "a decision without obligations": (200, {k: v for k, v in FIRED.items() if k != "obligations"}, BAD_RESPONSE),
            "a trace with a version that is not a number": (200, dict(FIRED, trace=dict(TRACE, version="3")), BAD_RESPONSE),
            "an error body with status 200": (200, error("INTERNAL"), BAD_RESPONSE),
            "a redirect": (307, "", BAD_RESPONSE),
            "an error without a code": (400, {"error": {"message": "no"}}, BAD_RESPONSE),
            "an answer cut off in the middle": (200, json.dumps(FIRED)[:40], BAD_RESPONSE),
            "bytes that are not UTF-8": (200, b"\xff\xfe{", BAD_RESPONSE),
            "an empty answer": (200, "", BAD_RESPONSE),
        }
        for name, (status, body, code) in cases.items():
            with self.subTest(name):
                self.answer(status, body)
                with self.assertRaises(PolicyManagerError) as raised:
                    self.pm.decide("p", {})
                self.assertEqual((raised.exception.code, raised.exception.status), (code, status))

    def test_a_redirect_is_not_followed(self):
        self.answer(307, "")
        with self.assertRaises(PolicyManagerError):
            self.pm.decide("p", {})
        self.assertEqual(len(self.runtime.seen), 1)

    def test_transport_errors(self):
        self.runtime.delay = threading.Event()
        self.addCleanup(self.runtime.delay.set)
        with self.assertRaises(PolicyManagerError) as raised:
            Client(self.runtime.url, timeout=0.05).decide("p", {})
        self.assertEqual((raised.exception.code, raised.exception.status), (TRANSPORT, 0))
        self.assertIn("timeout", raised.exception.message)
        with self.assertRaises(PolicyManagerError) as raised:
            Client("http://127.0.0.1:1", api_key="the-key").decide("p", {})
        self.assertEqual(raised.exception.code, TRANSPORT)
        self.assertNotIn("the-key", str(raised.exception))
        for bad in ("", "127.0.0.1:8080", "ftp://host", "http://"):
            with self.assertRaises(ValueError):
                Client(bad)

    def test_arguments_are_checked_before_anything_is_sent(self):
        for args in (
            (7, {}),
            ("p", [1]),
            ("p", None),
            ("p", {}, "4"),
            ("p", {}, True),
        ):
            with self.assertRaises(TypeError):
                self.pm.decide(*args)
        with self.assertRaises(PolicyManagerError):
            self.pm.decide("p", {"x": float("nan")})
        with self.assertRaises(PolicyManagerError):
            self.pm.decide("p", {"x": object()})
        self.assertEqual(self.runtime.seen, [])

    def test_decide_batch(self):
        self.answer(200, {"results": [{"output": FIRED}, {"error": {"code": "POLICY_NOT_FOUND", "message": "no"}}, {"output": {"status": "FIRED"}}, {"neither": 1}]})
        results = self.pm.decide_batch([{"policy": "a", "input": {}}, {"policy": "b", "input": {"x": 1}}, {"policy": "c", "input": {}, "version": 2}, {"policy": "d"}])
        path, _, sent = self.runtime.seen[0]
        self.assertEqual(path, "/v1/decide/batch")
        self.assertEqual(
            json.loads(sent),
            {"requests": [{"policy": "a", "input": {}}, {"policy": "b", "input": {"x": 1}}, {"policy": "c", "input": {}, "version": 2}, {"policy": "d", "input": {}}]},
        )
        self.assertTrue(isinstance(results[0], Decision) and results[0].is_outcome("ALLOW"))
        self.assertEqual([getattr(r, "code", None) for r in results[1:]], ["POLICY_NOT_FOUND", BAD_RESPONSE, BAD_RESPONSE])
        # A different number of results is no result at all.
        self.answer(200, {"results": [{"output": FIRED}]})
        with self.assertRaises(PolicyManagerError) as raised:
            self.pm.decide_batch([{"policy": "a", "input": {}}, {"policy": "b", "input": {}}])
        self.assertEqual(raised.exception.code, BAD_RESPONSE)
        self.answer(404, {"error": {"code": "ENDPOINT_DISABLED", "message": "off"}})
        with self.assertRaises(PolicyManagerError) as raised:
            self.pm.decide_batch([{"policy": "a", "input": {}}])
        self.assertEqual(raised.exception.code, "ENDPOINT_DISABLED")
        with self.assertRaises(TypeError):
            self.pm.decide_batch([{"policy": "a", "input": {}, "dryRun": True}])


if __name__ == "__main__":
    unittest.main()
