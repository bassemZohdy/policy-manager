package io.github.bassemzohdy.policymanager;

/** One entry of a batch: a decision, or the error a single request would have thrown. Never both. */
public final class BatchResult {
    private final Decision decision;
    private final PolicyManagerException error;

    BatchResult(Decision decision, PolicyManagerException error) {
        if ((decision == null) == (error == null)) {
            throw new IllegalArgumentException("a result is a decision or an error");
        }
        this.decision = decision;
        this.error = error;
    }

    /** null when this entry got no decision. */
    public PolicyManagerException error() {
        return error;
    }

    /** The decision, or the error thrown: there is no way to read a failed entry as a decision. */
    public Decision decision() throws PolicyManagerException {
        if (error != null) {
            throw error;
        }
        return decision;
    }
}
