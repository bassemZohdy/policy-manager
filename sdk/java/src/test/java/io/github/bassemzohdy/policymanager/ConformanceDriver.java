package io.github.bassemzohdy.policymanager;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * Driver of the Java SDK for the SDK conformance harness (sdk/README.md).
 * Reads one request per line, sends it with the SDK, and writes what the
 * SDK returned.
 */
public final class ConformanceDriver {
    private ConformanceDriver() {}

    public static void main(String[] args) throws Exception {
        PrintStream out = new PrintStream(System.out, true, StandardCharsets.UTF_8);
        BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8));
        out.println(Json.write(Map.of("ready", true, "sdk", "java")));
        for (String line = in.readLine(); line != null; line = in.readLine()) {
            Object reply;
            try {
                reply = answer(Json.parse(line));
            } catch (RuntimeException e) {
                // The harness must get a line back, whatever happens.
                reply = error("DRIVER", e.toString());
            }
            out.println(Json.write(reply));
        }
    }

    private static Map<String, Object> error(String code, String message) {
        return Map.of("error", Map.of("code", code, "message", message));
    }

    @SuppressWarnings("unchecked")
    private static Object answer(Object line) {
        Map<String, Object> message = (Map<String, Object>) line;
        String base = message.get("baseUrl") instanceof String ? (String) message.get("baseUrl") : System.getenv("PM_SDK_BASE_URL");
        String key = message.get("apiKey") instanceof String ? (String) message.get("apiKey") : System.getenv("PM_SDK_API_KEY");
        Client client = Client.builder(base).apiKey(key).build();

        // Whether the typed API can say this request at all.
        Object raw = message.get("request");
        if (!(raw instanceof Map)) {
            return Map.of("notExpressible", true);
        }
        Map<String, Object> r = (Map<String, Object>) raw;
        if (!Set.of("policy", "version", "input").containsAll(r.keySet())
                || !(r.get("policy") instanceof String)
                || !(r.get("input") instanceof Map)
                || (r.containsKey("version") && !(r.get("version") instanceof Long))) {
            return Map.of("notExpressible", true);
        }
        DecideRequest request = DecideRequest.of((String) r.get("policy"), (Map<String, Object>) r.get("input"));
        if (r.containsKey("version")) {
            request = request.version((Long) r.get("version"));
        }

        Decision d;
        try {
            if ("decide".equals(message.get("op"))) {
                d = client.decide(request);
            } else if ("batch".equals(message.get("op"))) {
                d = client.decideBatch(List.of(request)).get(0).decision();
            } else {
                return error("DRIVER", "unknown op");
            }
        } catch (PolicyManagerException e) {
            return error(e.code(), e.detail());
        }
        // The output is written from what a program reads, so that a field
        // the SDK got wrong fails a vector.
        Map<String, Object> trace = new LinkedHashMap<>(d.trace());
        trace.put("policy", d.policy());
        trace.put("version", d.version());
        trace.put("mode", d.mode());
        trace.put("bundle", d.bundle());
        Map<String, Object> output = new LinkedHashMap<>();
        output.put("status", d.status().name());
        output.put("obligations", d.obligations());
        output.put("trace", trace);
        if (d.outcome() != null) {
            output.put("outcome", d.outcome());
        }
        if (!d.reason().isEmpty()) {
            output.put("reason", d.reason());
        }
        return Map.of("output", output);
    }
}
