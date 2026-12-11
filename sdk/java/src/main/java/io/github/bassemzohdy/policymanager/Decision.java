package io.github.bassemzohdy.policymanager;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;

/** The answer of the runtime (the output contract). Values are JSON values as {@link Json} describes them. */
public final class Decision {
    /** What the policy did with the input. */
    public enum Status {
        /** The policy decided: the outcome is set. */
        FIRED,
        /** Nothing in the policy applies to this input. */
        NOT_APPLICABLE,
        /** The policy could not be evaluated. */
        INDETERMINATE,
        /** The policy hands the decision to a person. */
        ESCALATE
    }

    private final Status status;
    private final Object outcome;
    private final String reason;
    private final List<Map<String, Object>> obligations;
    private final Map<String, Object> trace;
    private final long version;

    @SuppressWarnings("unchecked")
    Decision(Object document, int httpStatus) throws PolicyManagerException {
        if (!(document instanceof Map)) {
            throw bad("not an object", httpStatus);
        }
        Map<String, Object> d = (Map<String, Object>) document;
        Status s = null;
        for (Status candidate : Status.values()) {
            if (candidate.name().equals(d.get("status"))) {
                s = candidate;
            }
        }
        if (s == null) {
            throw bad("unknown status", httpStatus);
        }
        status = s;
        outcome = d.get("outcome");
        if (status == Status.FIRED && outcome == null) {
            throw bad("FIRED without an outcome", httpStatus);
        }
        reason = d.get("reason") instanceof String ? (String) d.get("reason") : "";
        if (!(d.get("obligations") instanceof List)) {
            throw bad("no obligations", httpStatus);
        }
        List<Map<String, Object>> list = new ArrayList<>();
        for (Object o : (List<Object>) d.get("obligations")) {
            if (!(o instanceof Map)) {
                throw bad("no obligations", httpStatus);
            }
            list.add((Map<String, Object>) o);
        }
        obligations = Collections.unmodifiableList(list);
        if (!(d.get("trace") instanceof Map)) {
            throw bad("no trace", httpStatus);
        }
        Map<String, Object> t = (Map<String, Object>) d.get("trace");
        if (!(t.get("policy") instanceof String) || ((String) t.get("policy")).isEmpty()
                || !(t.get("version") instanceof Long) || !(t.get("mode") instanceof String)) {
            throw bad("a trace without policy, version or mode", httpStatus);
        }
        trace = Collections.unmodifiableMap(t);
        version = (Long) t.get("version");
    }

    private static PolicyManagerException bad(String what, int httpStatus) {
        return new PolicyManagerException(PolicyManagerException.BAD_RESPONSE, "the answer is not a decision: " + what, httpStatus);
    }

    public Status status() {
        return status;
    }

    /** null unless the status is FIRED. */
    public Object outcome() {
        return outcome;
    }

    /** Empty when the policy gave none. */
    public String reason() {
        return reason;
    }

    public List<Map<String, Object>> obligations() {
        return obligations;
    }

    /** The whole trace as the runtime sent it. */
    public Map<String, Object> trace() {
        return trace;
    }

    public String policy() {
        return (String) trace.get("policy");
    }

    public long version() {
        return version;
    }

    /** enforce, advisory or shadow. */
    public String mode() {
        return (String) trace.get("mode");
    }

    /** Empty when the runtime named none. */
    public String bundle() {
        return trace.get("bundle") instanceof String ? (String) trace.get("bundle") : "";
    }

    public boolean fired() {
        return status == Status.FIRED;
    }

    /** An advisory version answered: the decision is advice. */
    public boolean advisory() {
        return "advisory".equals(mode());
    }

    /**
     * True only for a fired decision with this outcome. Outcomes are
     * compared as JSON values: numbers by value, and true is not 1.
     */
    public boolean is(Object outcome) {
        return status == Status.FIRED && this.outcome != null && outcome != null && Json.same(this.outcome, outcome);
    }

    @Override
    public String toString() {
        return "Decision{status=" + status + ", outcome=" + Json.write(outcome) + ", policy=" + policy() + ", version=" + version + "}";
    }
}
