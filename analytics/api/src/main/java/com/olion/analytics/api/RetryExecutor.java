package com.olion.analytics.api;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.dao.TransientDataAccessException;

import java.util.function.Supplier;

/**
 * Retry exponential backoff dengan jitter untuk operasi yang idempoten.
 *
 * <p>Hanya dipakai pada pembacaan Analytics DB (read-only) sehingga percobaan
 * ulang tidak mengubah state. Operasi tulis di processor tidak diulang di
 * dalam transaksi; kegagalan transient diserahkan ke mekanisme nack/redelivery
 * Kafka yang juga idempoten lewat {@code ON CONFLICT DO NOTHING}.</p>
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
        return new RetryExecutor(3, 100, 1_000);
    }

    public <T> T call(String operation, Supplier<T> supplier) {
        RuntimeException last = null;
        for (int attempt = 1; attempt <= maxAttempts; attempt++) {
            try {
                return supplier.get();
            } catch (TransientDataAccessException e) {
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
}
