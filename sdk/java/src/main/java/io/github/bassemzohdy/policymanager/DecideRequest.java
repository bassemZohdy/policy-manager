package io.github.bassemzohdy.policymanager;

import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;

/** What is asked: a policy, its input, and optionally a version. */
public final class DecideRequest {
    private final String policy;
    private final Map<String, ?> input;
    private final Long version;

    private DecideRequest(String policy, Map<String, ?> input, Long version) {
        this.policy = Objects.requireNonNull(policy, "policy");
        this.input = Objects.requireNonNull(input, "input");
        this.version = version;
    }

    /** A request to the active version of the policy. */
    public static DecideRequest of(String policy, Map<String, ?> input) {
        return new DecideRequest(policy, input, null);
    }

    /** The same request to one version. */
    public DecideRequest version(long version) {
        return new DecideRequest(policy, input, version);
    }

    public String policy() {
        return policy;
    }

    public Map<String, ?> input() {
        return input;
    }

    /** null for the active version. */
    public Long version() {
        return version;
    }

    Map<String, Object> wire() {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("policy", policy);
        body.put("input", input);
        if (version != null) {
            body.put("version", version);
        }
        return body;
    }
}
