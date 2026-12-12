package io.github.bassemzohdy.policymanager;

/**
 * A request that got no decision.
 *
 * <p>It is a checked exception on purpose: code that asks for a decision
 * has to say what happens when there is none, and the safe thing is to not
 * do what was asked about.
 */
public final class PolicyManagerException extends Exception {
    private static final long serialVersionUID = 1L;

    /** No answer: the connection failed or the deadline passed. */
    public static final String TRANSPORT = "TRANSPORT";
    /** An answer that is neither a decision nor an error of the runtime. */
    public static final String BAD_RESPONSE = "BAD_RESPONSE";

    private final String code;
    private final String detail;
    private final int status;

    PolicyManagerException(String code, String detail, int status, Throwable cause) {
        super(status == 0 ? code + ": " + detail : code + " (HTTP " + status + "): " + detail, cause);
        this.code = code;
        this.detail = detail;
        this.status = status;
    }

    PolicyManagerException(String code, String detail, int status) {
        this(code, detail, status, null);
    }

    /** A code of the runtime's error model (UNAUTHENTICATED, POLICY_NOT_FOUND, ...), or {@link #TRANSPORT} or {@link #BAD_RESPONSE}. */
    public String code() {
        return code;
    }

    /** The message without the code. */
    public String detail() {
        return detail;
    }

    /** The HTTP status, 0 when there was no answer. */
    public int status() {
        return status;
    }
}
