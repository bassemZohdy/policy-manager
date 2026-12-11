package io.github.bassemzohdy.policymanager;

import java.io.ByteArrayOutputStream;
import java.net.URI;
import java.net.URISyntaxException;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Flow;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;

/**
 * Calls one Verdict, the decision runtime of Policy Manager, over its HTTP
 * decision interface.
 *
 * <pre>{@code
 * Client pm = Client.builder("https://verdict.internal:8181").apiKey(key).build();
 * try {
 *     Decision d = pm.decide("refund-approval", Map.of("amount", 40));
 *     if (d.is("APPROVE") && !d.advisory()) { ... }
 * } catch (PolicyManagerException e) {
 *     // no decision: never treat this as a yes
 * }
 * }</pre>
 *
 * <p>A call returns a {@link Decision} only when the runtime sent one.
 * Everything else throws {@link PolicyManagerException}. Nothing is
 * retried, redirects are not followed, and by default no proxy is used:
 * the key and the input go to the address given and nowhere else.
 *
 * <p>A client is safe for use by several threads.
 */
public final class Client {
    private static final int MAX_RESPONSE_BYTES = 16 << 20;

    private final String base;
    private final String apiKey;
    private final Duration timeout;
    private final HttpClient http;

    private Client(Builder b) {
        this.base = b.base;
        this.apiKey = b.apiKey;
        this.timeout = b.timeout;
        this.http = b.http != null ? b.http
                : HttpClient.newBuilder()
                        .version(HttpClient.Version.HTTP_1_1)
                        .followRedirects(HttpClient.Redirect.NEVER)
                        .proxy(HttpClient.Builder.NO_PROXY)
                        .connectTimeout(b.timeout)
                        .build();
    }

    /** Starts a client for the runtime at this address, for example {@code http://127.0.0.1:8080}. */
    public static Builder builder(String baseUrl) {
        return new Builder(baseUrl);
    }

    /** Options of a client. */
    public static final class Builder {
        private final String base;
        private String apiKey;
        private Duration timeout = Duration.ofSeconds(2);
        private HttpClient http;

        private Builder(String baseUrl) {
            Objects.requireNonNull(baseUrl, "baseUrl");
            URI uri;
            try {
                uri = new URI(baseUrl);
            } catch (URISyntaxException e) {
                throw new IllegalArgumentException("\"" + baseUrl + "\" is not an http or https URL");
            }
            String scheme = uri.getScheme() == null ? "" : uri.getScheme().toLowerCase();
            if (!(scheme.equals("http") || scheme.equals("https")) || uri.getHost() == null || uri.getHost().isEmpty()) {
                throw new IllegalArgumentException("\"" + baseUrl + "\" is not an http or https URL");
            }
            if (uri.getUserInfo() != null) {
                throw new IllegalArgumentException("the URL of the runtime must not carry credentials: use apiKey");
            }
            if (uri.getQuery() != null || uri.getFragment() != null) {
                throw new IllegalArgumentException("the URL of the runtime must not have a query or a fragment");
            }
            String path = uri.getRawPath() == null ? "" : uri.getRawPath().replaceAll("/+$", "");
            this.base = scheme + "://" + uri.getRawAuthority() + path;
        }

        /** Sent as a bearer token. */
        public Builder apiKey(String apiKey) {
            this.apiKey = apiKey == null || apiKey.isEmpty() ? null : apiKey;
            return this;
        }

        /** For one call, from connecting to the last byte of the answer. Default 2 seconds. */
        public Builder timeout(Duration timeout) {
            if (timeout == null || timeout.isZero() || timeout.isNegative()) {
                throw new IllegalArgumentException("the timeout must be greater than zero");
            }
            this.timeout = timeout;
            return this;
        }

        /**
         * Replaces the HTTP client, for your own TLS configuration, proxy
         * or executor. It must not follow redirects.
         */
        public Builder httpClient(HttpClient http) {
            if (http != null && http.followRedirects() != HttpClient.Redirect.NEVER) {
                throw new IllegalArgumentException("the HTTP client must not follow redirects: the key would follow them");
            }
            this.http = http;
            return this;
        }

        public Client build() {
            return new Client(this);
        }
    }

    /** One decision by the active version of the policy. */
    public Decision decide(String policy, Map<String, ?> input) throws PolicyManagerException {
        return decide(DecideRequest.of(policy, input));
    }

    /** One decision. Throws when there is none. */
    public Decision decide(DecideRequest request) throws PolicyManagerException {
        Objects.requireNonNull(request, "request");
        Answer a = post("/v1/decide", request.wire());
        return new Decision(a.document, a.status);
    }

    /**
     * Several decisions in one call, all against the same bundle. The
     * runtime needs {@code interfaces.http.endpoints.batch}.
     *
     * <p>The result has one entry per request, in order. An entry holds a
     * decision or an error; an error of the call as a whole is thrown.
     */
    public List<BatchResult> decideBatch(List<DecideRequest> requests) throws PolicyManagerException {
        Objects.requireNonNull(requests, "requests");
        List<Object> wire = new ArrayList<>();
        for (DecideRequest r : requests) {
            wire.add(Objects.requireNonNull(r, "a request").wire());
        }
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("requests", wire);
        Answer a = post("/v1/decide/batch", body);
        Object results = a.document.get("results");
        if (!(results instanceof List) || ((List<?>) results).size() != wire.size()) {
            throw new PolicyManagerException(PolicyManagerException.BAD_RESPONSE, "the answer does not have one result for each request", a.status);
        }
        List<BatchResult> out = new ArrayList<>();
        for (Object entry : (List<?>) results) {
            Object output = entry instanceof Map ? ((Map<?, ?>) entry).get("output") : null;
            Object error = entry instanceof Map ? ((Map<?, ?>) entry).get("error") : null;
            if (output != null) {
                try {
                    out.add(new BatchResult(new Decision(output, a.status), null));
                } catch (PolicyManagerException e) {
                    out.add(new BatchResult(null, e));
                }
            } else if (runtimeError(error) != null) {
                out.add(new BatchResult(null, new PolicyManagerException(runtimeError(error), message(error), 0)));
            } else {
                out.add(new BatchResult(null, new PolicyManagerException(
                        PolicyManagerException.BAD_RESPONSE, "a result that is neither an output nor an error", a.status)));
            }
        }
        return out;
    }

    private static String runtimeError(Object error) {
        Object code = error instanceof Map ? ((Map<?, ?>) error).get("code") : null;
        return code instanceof String && !((String) code).isEmpty() ? (String) code : null;
    }

    private static String message(Object error) {
        Object m = ((Map<?, ?>) error).get("message");
        return m instanceof String ? (String) m : "";
    }

    private static final class Answer {
        final int status;
        final Map<String, Object> document;

        Answer(int status, Map<String, Object> document) {
            this.status = status;
            this.document = document;
        }
    }

    @SuppressWarnings("unchecked")
    private Answer post(String path, Object body) throws PolicyManagerException {
        String data;
        try {
            data = Json.write(body);
        } catch (Json.JsonException | ClassCastException e) {
            throw new PolicyManagerException(PolicyManagerException.BAD_RESPONSE, "the request cannot be written as JSON: " + e.getMessage(), 0, e);
        }
        HttpRequest.Builder request = HttpRequest.newBuilder(URI.create(base + path))
                .timeout(timeout)
                .header("Content-Type", "application/json")
                .header("Accept", "application/json")
                .POST(HttpRequest.BodyPublishers.ofString(data, StandardCharsets.UTF_8));
        if (apiKey != null) {
            request.header("Authorization", "Bearer " + apiKey);
        }

        CompletableFuture<HttpResponse<byte[]>> pending = http.sendAsync(request.build(), new Limited());
        HttpResponse<byte[]> response;
        try {
            response = pending.get(timeout.toNanos(), TimeUnit.NANOSECONDS);
        } catch (TimeoutException e) {
            pending.cancel(true);
            throw new PolicyManagerException(PolicyManagerException.TRANSPORT, "the runtime did not answer: timeout", 0, e);
        } catch (InterruptedException e) {
            pending.cancel(true);
            Thread.currentThread().interrupt();
            throw new PolicyManagerException(PolicyManagerException.TRANSPORT, "the runtime did not answer: interrupted", 0, e);
        } catch (ExecutionException e) {
            Throwable cause = e.getCause() == null ? e : e.getCause();
            if (cause instanceof TooLarge) {
                throw new PolicyManagerException(PolicyManagerException.BAD_RESPONSE, "the answer is larger than 16 MiB", ((TooLarge) cause).status, cause);
            }
            String why = cause instanceof java.net.http.HttpTimeoutException ? "timeout"
                    : cause.getClass().getSimpleName() + (cause.getMessage() == null ? "" : ": " + cause.getMessage());
            throw new PolicyManagerException(PolicyManagerException.TRANSPORT, "the runtime did not answer: " + why, 0, cause);
        }

        int status = response.statusCode();
        Object document;
        try {
            String text = StandardCharsets.UTF_8.newDecoder()
                    .onMalformedInput(CodingErrorAction.REPORT)
                    .onUnmappableCharacter(CodingErrorAction.REPORT)
                    .decode(ByteBuffer.wrap(response.body()))
                    .toString();
            document = Json.parse(text);
        } catch (CharacterCodingException | Json.JsonException e) {
            document = null;
        }
        if (status != 200) {
            Object error = document instanceof Map ? ((Map<?, ?>) document).get("error") : null;
            if (runtimeError(error) != null) {
                throw new PolicyManagerException(runtimeError(error), message(error), status);
            }
            throw new PolicyManagerException(PolicyManagerException.BAD_RESPONSE,
                    "the answer is not an error of the runtime; is this the address of a Verdict?", status);
        }
        if (!(document instanceof Map)) {
            throw new PolicyManagerException(PolicyManagerException.BAD_RESPONSE, "the answer is not a JSON object", status);
        }
        return new Answer(status, (Map<String, Object>) document);
    }

    private static final class TooLarge extends RuntimeException {
        private static final long serialVersionUID = 1L;
        final int status;

        TooLarge(int status) {
            super("the answer is larger than 16 MiB", null, false, false);
            this.status = status;
        }
    }

    // Collects the body, and gives up when it is larger than the limit.
    private static final class Limited implements HttpResponse.BodyHandler<byte[]>, HttpResponse.BodySubscriber<byte[]> {
        private final CompletableFuture<byte[]> result = new CompletableFuture<>();
        private final ByteArrayOutputStream buffer = new ByteArrayOutputStream();
        private Flow.Subscription subscription;
        private int status;

        @Override
        public HttpResponse.BodySubscriber<byte[]> apply(HttpResponse.ResponseInfo info) {
            status = info.statusCode();
            return this;
        }

        @Override
        public CompletionStage<byte[]> getBody() {
            return result;
        }

        @Override
        public void onSubscribe(Flow.Subscription s) {
            subscription = s;
            s.request(Long.MAX_VALUE);
        }

        @Override
        public void onNext(List<ByteBuffer> items) {
            for (ByteBuffer item : items) {
                if (buffer.size() + item.remaining() > MAX_RESPONSE_BYTES) {
                    subscription.cancel();
                    result.completeExceptionally(new TooLarge(status));
                    return;
                }
                byte[] bytes = new byte[item.remaining()];
                item.get(bytes);
                buffer.write(bytes, 0, bytes.length);
            }
        }

        @Override
        public void onError(Throwable t) {
            result.completeExceptionally(t);
        }

        @Override
        public void onComplete() {
            result.complete(buffer.toByteArray());
        }
    }
}
