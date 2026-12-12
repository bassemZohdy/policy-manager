package io.github.bassemzohdy.policymanager;

import com.sun.net.httpserver.HttpServer;
import java.math.BigDecimal;
import java.math.BigInteger;
import java.net.InetSocketAddress;
import java.net.http.HttpClient;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;

/**
 * The tests of the SDK, as a program without a test framework, so that the
 * SDK needs nothing but a JDK to be checked: {@code sdk/check.sh} runs it.
 */
public final class ClientTest {
    private static final String TRACE =
            "{\"policy\":\"access\",\"version\":3,\"bundle\":\"sha256:abc\",\"mode\":\"enforce\",\"evaluated\":[{\"rule\":\"admins\",\"status\":\"FIRED\"}]}";
    private static final String FIRED =
            "{\"status\":\"FIRED\",\"outcome\":\"ALLOW\",\"reason\":\"Admins may\",\"obligations\":[{\"type\":\"log\"}],\"trace\":" + TRACE + "}";

    // A stand-in for a Verdict that answers what the test tells it to.
    private static volatile int status = 200;
    private static volatile byte[] body = FIRED.getBytes(StandardCharsets.UTF_8);
    private static volatile CountDownLatch hold;
    private static final List<String[]> seen = new ArrayList<>(); // path, authorization, body
    private static String url;
    private static int checks;

    private ClientTest() {}

    public static void main(String[] args) throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(Executors.newCachedThreadPool(r -> {
            Thread t = new Thread(r);
            t.setDaemon(true);
            return t;
        }));
        server.createContext("/", exchange -> {
            byte[] sent = exchange.getRequestBody().readAllBytes();
            synchronized (seen) {
                seen.add(new String[] {exchange.getRequestURI().getPath(), exchange.getRequestHeaders().getFirst("Authorization"),
                        new String(sent, StandardCharsets.UTF_8)});
            }
            CountDownLatch wait = hold;
            if (wait != null) {
                try {
                    wait.await(5, TimeUnit.SECONDS);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                }
            }
            if (status == 301 || status == 302 || status == 307) {
                exchange.getResponseHeaders().set("Location", "http://127.0.0.1:1/elsewhere");
            }
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            try {
                exchange.sendResponseHeaders(status, status == 204 ? -1 : body.length == 0 ? -1 : body.length);
                if (status != 204 && body.length > 0) {
                    exchange.getResponseBody().write(body);
                }
            } catch (java.io.IOException e) {
                // a client that gave up is not news
            } finally {
                exchange.close();
            }
        });
        server.start();
        url = "http://127.0.0.1:" + server.getAddress().getPort();
        try {
            json();
            decide();
            isIsNeverTrueWithoutADecision();
            everythingThatIsNotADecisionThrows();
            aRedirectIsNotFollowed();
            transportErrors();
            anAnswerThatIsTooLargeIsRefused();
            argumentsAreChecked();
            decideBatch();
        } finally {
            server.stop(0);
        }
        System.out.println("ok: " + checks + " checks");
    }

    private static void check(boolean ok, String what) {
        checks++;
        if (!ok) {
            throw new AssertionError(what);
        }
    }

    private static void equal(Object got, Object want, String what) {
        check(want == null ? got == null : want.equals(got), what + ": got " + got + ", want " + want);
    }

    private static void answer(int s, String b) {
        status = s;
        body = b.getBytes(StandardCharsets.UTF_8);
        synchronized (seen) {
            seen.clear();
        }
    }

    private static Client client() {
        return Client.builder(url + "/").apiKey("the-key").build();
    }

    private interface Call {
        Object run() throws PolicyManagerException;
    }

    private static PolicyManagerException refused(Call call, String code, String what) {
        try {
            Object got = call.run();
            throw new AssertionError(what + ": no exception, got " + got);
        } catch (PolicyManagerException e) {
            equal(e.code(), code, what + " (" + e.getMessage() + ")");
            return e;
        }
    }

    private static void illegal(Runnable r, String what) {
        try {
            r.run();
        } catch (IllegalArgumentException | NullPointerException e) {
            checks++;
            return;
        }
        throw new AssertionError(what + ": accepted");
    }

    private static void json() {
        String text = "{\"a\":[1,-2.50,1e3,true,false,null,\"x\\n\\u00e9\\ud83d\\ude00\\\"\"],\"b\":{},\"c\":[],\"big\":123456789012345678901234567890}";
        Object v = Json.parse(text);
        Map<?, ?> m = (Map<?, ?>) v;
        List<?> a = (List<?>) m.get("a");
        equal(a.get(0), 1L, "an integer is a Long");
        equal(a.get(1), new BigDecimal("-2.50"), "a decimal keeps its digits");
        equal(a.get(6), "x\n\u00e9\ud83d\ude00\"", "escapes");
        equal(m.get("big"), new BigInteger("123456789012345678901234567890"), "a large integer is not rounded");
        check(Json.same(Json.parse(Json.write(v)), v), "what is written reads back the same");
        equal(Json.write(Arrays.asList(1, 2L, 1.5, "a\u0001", null, new String[] {"x"})), "[1,2,1.5,\"a\\u0001\",null,[\"x\"]]", "write");
        check(Json.same(1, 1L) && Json.same(1L, new BigDecimal("1.0")) && Json.same(1.5, new BigDecimal("1.5")), "numbers are compared by value");
        check(!Json.same(true, 1) && !Json.same("1", 1) && !Json.same(null, false) && !Json.same(List.of(), Map.of()), "types are not mixed");
        check(Json.same(Map.of("a", List.of(1, 2)), Json.parse("{\"a\":[1,2]}")) && !Json.same(Map.of("a", 1), Map.of("a", 1, "b", 2)), "objects");
        for (String bad : new String[] {"", " ", "{", "[1,]", "{\"a\":1,}", "01", "1.", "-", "+1", ".5", "1e", "nul", "tru", "'a'", "\"a", "\"\\x\"",
                "\"\\u12\"", "\"\t\"", "[1] 2", "{a:1}", "{\"a\" 1}", "NaN", "Infinity", "[".repeat(600) + "]".repeat(600)}) {
            try {
                Object got = Json.parse(bad);
                throw new AssertionError("parsed " + bad + " as " + got);
            } catch (Json.JsonException e) {
                checks++;
            }
        }
        illegal(() -> Json.write(Double.NaN), "NaN");
        illegal(() -> Json.write(new Object()), "an object that is not JSON");
        Map<Object, Object> oddKey = new HashMap<>();
        oddKey.put(1, "x");
        illegal(() -> Json.write(oddKey), "a field name that is not a string");
        Map<String, Object> loop = new HashMap<>();
        loop.put("self", loop);
        illegal(() -> Json.write(loop), "a value that contains itself");
    }

    private static void decide() throws Exception {
        answer(200, FIRED);
        Decision d = client().decide(DecideRequest.of("access", Map.of("role", "admin")).version(3));
        equal(d.status(), Decision.Status.FIRED, "status");
        equal(d.outcome(), "ALLOW", "outcome");
        equal(d.reason(), "Admins may", "reason");
        equal(d.policy(), "access", "policy");
        equal(d.version(), 3L, "version");
        equal(d.mode(), "enforce", "mode");
        equal(d.bundle(), "sha256:abc", "bundle");
        equal(d.obligations(), List.of(Map.of("type", "log")), "obligations");
        check(d.trace().get("evaluated") instanceof List, "the trace is handed on whole");
        check(d.fired() && d.is("ALLOW") && !d.is("DENY") && !d.is(true) && !d.is(null) && !d.advisory(), "is");
        String[] sent = seen.get(0);
        equal(sent[0], "/v1/decide", "path");
        equal(sent[1], "Bearer the-key", "key");
        check(Json.same(Json.parse(sent[2]), Json.parse("{\"policy\":\"access\",\"input\":{\"role\":\"admin\"},\"version\":3}")), "body: " + sent[2]);

        answer(200, FIRED);
        client().decide("access", Map.of());
        check(!((Map<?, ?>) Json.parse(seen.get(0)[2])).containsKey("version"), "no version unless asked");
        answer(200, FIRED);
        Client.builder(url).build().decide("access", Map.of());
        equal(seen.get(0)[1], null, "no key, no header");
    }

    private static void isIsNeverTrueWithoutADecision() throws Exception {
        for (String s : new String[] {"NOT_APPLICABLE", "INDETERMINATE", "ESCALATE"}) {
            answer(200, "{\"status\":\"" + s + "\",\"outcome\":null,\"obligations\":[],\"trace\":" + TRACE + "}");
            Decision d = client().decide("access", Map.of());
            check(!d.is("ALLOW") && !d.is(null) && d.outcome() == null && !d.fired(), s);
        }
        answer(200, FIRED.replace("\"ALLOW\"", "true"));
        Decision yes = client().decide("access", Map.of());
        check(yes.is(true) && !yes.is(1) && !yes.is("true"), "true is not 1");
        answer(200, FIRED.replace("\"ALLOW\"", "250"));
        Decision number = client().decide("access", Map.of());
        check(number.is(250) && number.is(250L) && number.is(250.0) && !number.is("250"), "numbers by value");
        answer(200, FIRED.replace("\"enforce\"", "\"advisory\""));
        check(client().decide("access", Map.of()).advisory(), "advisory");
    }

    private static void everythingThatIsNotADecisionThrows() {
        Call ask = () -> client().decide("access", Map.of());
        String[] notDecisions = {
            "", "not json", "[]", "null", "{}", "{\"status\":\"ALLOW\"}",
            "{\"status\":\"FIRED\",\"obligations\":[],\"trace\":" + TRACE + "}",
            "{\"status\":\"FIRED\",\"outcome\":null,\"obligations\":[],\"trace\":" + TRACE + "}",
            "{\"status\":\"FIRED\",\"outcome\":\"ALLOW\",\"trace\":" + TRACE + "}",
            "{\"status\":\"FIRED\",\"outcome\":\"ALLOW\",\"obligations\":[1],\"trace\":" + TRACE + "}",
            "{\"status\":\"FIRED\",\"outcome\":\"ALLOW\",\"obligations\":[]}",
            FIRED.replace("\"policy\":\"access\"", "\"policy\":\"\""),
            FIRED.replace("\"version\":3", "\"version\":\"3\""),
            FIRED.replace("\"version\":3", "\"version\":3.5"),
            FIRED.replace("\"mode\":\"enforce\"", "\"mode\":null"),
            "{\"error\":{\"code\":\"INTERNAL\",\"message\":\"a 200 that carries an error\"}}",
            FIRED + FIRED,
        };
        for (String b : notDecisions) {
            answer(200, b);
            equal(refused(ask, PolicyManagerException.BAD_RESPONSE, b).status(), 200, "status of " + b);
        }
        status = 200;
        body = new byte[] {'{', '"', (byte) 0xff, '"', ':', '1', '}'};
        refused(ask, PolicyManagerException.BAD_RESPONSE, "bytes that are not UTF-8");
        // A decision with a status that is not 200 is not a decision either.
        for (int s : new int[] {201, 204, 400, 401, 404, 500, 503}) {
            answer(s, FIRED);
            equal(refused(ask, PolicyManagerException.BAD_RESPONSE, "HTTP " + s).status(), s, "status");
        }
        answer(401, "{\"error\":{\"code\":\"UNAUTHENTICATED\",\"message\":\"no\"}}");
        PolicyManagerException e = refused(ask, "UNAUTHENTICATED", "401");
        equal(e.status(), 401, "status");
        equal(e.detail(), "no", "detail");
        answer(404, "{\"error\":{\"code\":\"POLICY_NOT_FOUND\",\"message\":\"no such policy\"}}");
        refused(ask, "POLICY_NOT_FOUND", "404");
        answer(502, "<html>Bad gateway</html>");
        refused(ask, PolicyManagerException.BAD_RESPONSE, "502");
    }

    private static void aRedirectIsNotFollowed() {
        answer(307, FIRED);
        refused(() -> client().decide("access", Map.of()), PolicyManagerException.BAD_RESPONSE, "a redirect");
        equal(seen.size(), 1, "requests");
        illegal(() -> Client.builder(url).httpClient(HttpClient.newBuilder().followRedirects(HttpClient.Redirect.ALWAYS).build()),
                "an HTTP client that follows redirects");
    }

    private static void transportErrors() {
        equal(refused(() -> Client.builder("http://127.0.0.1:1").build().decide("access", Map.of()), PolicyManagerException.TRANSPORT, "nothing listens")
                .status(), 0, "status");
        answer(200, FIRED);
        hold = new CountDownLatch(1);
        try {
            long started = System.nanoTime();
            PolicyManagerException e = refused(() -> Client.builder(url).timeout(Duration.ofMillis(150)).build().decide("access", Map.of()),
                    PolicyManagerException.TRANSPORT, "no answer in time");
            check(e.getMessage().contains("timeout"), e.getMessage());
            check(System.nanoTime() - started < TimeUnit.SECONDS.toNanos(2), "the deadline is kept");
        } finally {
            hold.countDown();
            hold = null;
        }
    }

    private static void anAnswerThatIsTooLargeIsRefused() {
        status = 200;
        byte[] large = new byte[(16 << 20) + 1];
        Arrays.fill(large, (byte) ' ');
        body = large;
        equal(refused(() -> Client.builder(url).timeout(Duration.ofSeconds(20)).build().decide("access", Map.of()),
                PolicyManagerException.BAD_RESPONSE, "17 MiB").status(), 200, "status");
    }

    private static void argumentsAreChecked() {
        for (String bad : new String[] {"", "verdict:8080", "ftp://verdict", "http://user:secret@verdict", "http://verdict?x=1", "http://"}) {
            illegal(() -> Client.builder(bad), bad);
        }
        illegal(() -> Client.builder(null), "no URL");
        illegal(() -> Client.builder(url).timeout(Duration.ZERO), "no timeout");
        illegal(() -> DecideRequest.of(null, Map.of()), "no policy");
        illegal(() -> DecideRequest.of("access", null), "no input");
        answer(200, FIRED);
        // A value JSON cannot carry is an error of the SDK, and nothing is sent.
        Map<String, Object> input = new HashMap<>();
        input.put("when", new java.util.Date());
        equal(refused(() -> client().decide("access", input), PolicyManagerException.BAD_RESPONSE, "a value that is not JSON").status(), 0, "status");
        equal(seen.size(), 0, "requests");
    }

    private static void decideBatch() throws Exception {
        answer(200, "{\"results\":[{\"output\":" + FIRED + "},{\"error\":{\"code\":\"POLICY_NOT_FOUND\",\"message\":\"no such policy\"}},"
                + "{\"output\":{\"status\":\"FIRED\"}},{},{\"output\":null}]}");
        List<DecideRequest> requests = new ArrayList<>();
        for (int i = 0; i < 5; i++) {
            requests.add(DecideRequest.of("p" + i, Map.of("i", i)));
        }
        List<BatchResult> results = client().decideBatch(requests);
        equal(results.size(), 5, "results");
        check(results.get(0).error() == null && results.get(0).decision().is("ALLOW"), "the first is a decision");
        String[] codes = {"POLICY_NOT_FOUND", PolicyManagerException.BAD_RESPONSE, PolicyManagerException.BAD_RESPONSE, PolicyManagerException.BAD_RESPONSE};
        for (int i = 1; i < 5; i++) {
            BatchResult r = results.get(i);
            equal(r.error().code(), codes[i - 1], "entry " + i);
            refused(r::decision, codes[i - 1], "a failed entry cannot be read as a decision");
        }
        equal(seen.get(0)[0], "/v1/decide/batch", "path");
        check(Json.same(Json.parse(seen.get(0)[2]), Json.parse("{\"requests\":[{\"policy\":\"p0\",\"input\":{\"i\":0}},{\"policy\":\"p1\",\"input\":{\"i\":1}},"
                + "{\"policy\":\"p2\",\"input\":{\"i\":2}},{\"policy\":\"p3\",\"input\":{\"i\":3}},{\"policy\":\"p4\",\"input\":{\"i\":4}}]}")), "body");

        // One result too few must not shift decisions onto other requests.
        answer(200, "{\"results\":[{\"output\":" + FIRED + "}]}");
        refused(() -> client().decideBatch(requests), PolicyManagerException.BAD_RESPONSE, "too few results");
        answer(200, "{\"results\":\"none\"}");
        refused(() -> client().decideBatch(requests), PolicyManagerException.BAD_RESPONSE, "no results");
        answer(404, "{\"error\":{\"code\":\"NOT_FOUND\",\"message\":\"the batch endpoint is off\"}}");
        refused(() -> client().decideBatch(requests), "NOT_FOUND", "the endpoint is off");
        answer(200, "{\"results\":[]}");
        equal(client().decideBatch(List.of()).size(), 0, "an empty batch");
    }
}
