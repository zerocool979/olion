package com.olion.analytics.processor;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.dao.QueryTimeoutException;
import org.springframework.dao.TransientDataAccessException;

import java.util.function.Predicate;
import java.util.function.Supplier;

/**
 * Retry exponential backoff untuk operasi idempoten (publish DLQ dengan
 * dlq_id stabil). Operasi tulis database tetap berada di dalam transaksi dan
 * tidak diulang di sini; kegagalan transient akan memicu rollback dan
 * redelivery Kafka yang idempoten.
 */
public final class RetryExecutor {
    private static final Logger log = LoggerFactory.getLogger(RetryExecutor.class);
    private final int maxAttempts;
    private final long baseDelayMs;
    private final long maxDelayMs;

    public RetryExecutor(int maxAttempts, long baseDelayMs, long maxDelayMs) {
        this.maxAttempts = Math.max(1, maxAttempts);
        this.baseDelayMs = Math.max(1, baseDelayMs);
        this.maxDelayMs = Math.max(baseDelayMs, maxDelayMs);
    }

    public static RetryExecutor defaults() {
        return new RetryExecutor(3, 250, 2_000);
    }

    public <T> T call(String operation, Supplier<T> supplier) {
        return call(operation, supplier, RetryExecutor::isTransient);
    }

    public <T> T call(String operation, Supplier<T> supplier, Predicate<RuntimeException> retryable) {
        RuntimeException last = null;
        for (int attempt = 1; attempt <= maxAttempts; attempt++) {
            try {
                return supplier.get();
            } catch (RuntimeException e) {
                if (!retryable.test(e)) {
                    throw e;
                }
                last = e;
                if (attempt == maxAttempts) {
                    break;
                }
                long delay = Math.min(maxDelayMs, baseDelayMs * (1L << (attempt - 1)));
                long jitter = (long) (delay * 0.2 * Math.random());
                log.warn("retryable failure operation={} attempt={} max_attempts={} sleep_ms={} err={}",
                        operation, attempt, maxAttempts, delay + jitter, e.getClass().getSimpleName());
                try {
                    Thread.sleep(delay + jitter);
                } catch (InterruptedException interrupted) {
                    Thread.currentThread().interrupt();
                    throw e;
                }
            }
        }
        throw last;
    }

    private static boolean isTransient(RuntimeException e) {
        return e instanceof TransientDataAccessException || e instanceof QueryTimeoutException;
    }
}
