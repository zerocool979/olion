package com.olion.analytics.processor;

import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.common.header.Header;
import org.slf4j.MDC;

import java.nio.charset.StandardCharsets;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Mengisi MDC dari header Kafka sehingga setiap baris log JSON memuat
 * trace_id/request_id yang sama dengan transaksi HTTP asal.
 *
 * <p>Header yang dikenali: {@code trace_id}, {@code X-Trace-Id},
 * {@code request_id}, {@code X-Request-Id}, dan {@code traceparent} (W3C).
 * Envelope event tetap menjadi sumber utama trace_id setelah berhasil
 * diparse.</p>
 */
public final class TraceContext {
    private static final Pattern TRACE_ID = Pattern.compile("^[0-9a-f]{32}$");
    private static final Pattern TRACEPARENT = Pattern.compile("^[0-9a-f]{2}-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$");

    private TraceContext() {
    }

    public static void apply(ConsumerRecord<?, ?> record) {
        String trace = header(record, "trace_id", "X-Trace-Id");
        if (trace == null) {
            trace = traceFromTraceparent(header(record, "traceparent"));
        }
        if (trace != null) {
            putTraceId(trace);
        }
        String request = header(record, "request_id", "X-Request-Id");
        if (request != null) {
            MDC.put("request_id", request);
        }
    }

    public static boolean putTraceId(String trace) {
        if (trace == null) {
            return false;
        }
        String value = trace.trim().toLowerCase();
        if (!TRACE_ID.matcher(value).matches()) {
            return false;
        }
        MDC.put("trace_id", value);
        return true;
    }

    public static void clear() {
        MDC.remove("trace_id");
        MDC.remove("request_id");
    }

    private static String header(ConsumerRecord<?, ?> record, String... names) {
        for (String name : names) {
            Header header = record.headers().lastHeader(name);
            if (header != null && header.value() != null) {
                String value = new String(header.value(), StandardCharsets.UTF_8).trim();
                if (!value.isEmpty()) {
                    return value;
                }
            }
        }
        return null;
    }

    private static String traceFromTraceparent(String value) {
        if (value == null) {
            return null;
        }
        Matcher m = TRACEPARENT.matcher(value.trim().toLowerCase());
        return m.matches() ? m.group(1) : null;
    }
}
