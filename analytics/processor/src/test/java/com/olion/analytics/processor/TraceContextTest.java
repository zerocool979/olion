package com.olion.analytics.processor;

import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.common.header.internals.RecordHeader;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.slf4j.MDC;

import java.nio.charset.StandardCharsets;

import static org.junit.jupiter.api.Assertions.*;

class TraceContextTest {

    @AfterEach
    void clear() {
        TraceContext.clear();
    }

    @Test
    void readsTraceAndRequestHeaders() {
        ConsumerRecord<String, String> record = new ConsumerRecord<>("t", 0, 1L, "k", "v");
        record.headers().add(new RecordHeader("X-Trace-Id", "367d0a1ed4e9e7b42f5748fab88b802d".getBytes(StandardCharsets.UTF_8)));
        record.headers().add(new RecordHeader("X-Request-Id", "req-42".getBytes(StandardCharsets.UTF_8)));
        TraceContext.apply(record);
        assertEquals("367d0a1ed4e9e7b42f5748fab88b802d", MDC.get("trace_id"));
        assertEquals("req-42", MDC.get("request_id"));
    }

    @Test
    void parsesW3cTraceparentAndRejectsInvalidTrace() {
        ConsumerRecord<String, String> record = new ConsumerRecord<>("t", 0, 1L, "k", "v");
        record.headers().add(new RecordHeader("traceparent",
                "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01".getBytes(StandardCharsets.UTF_8)));
        TraceContext.apply(record);
        assertEquals("4bf92f3577b34da6a3ce929d0e0e4736", MDC.get("trace_id"));

        TraceContext.clear();
        assertFalse(TraceContext.putTraceId("not-a-trace"));
        assertNull(MDC.get("trace_id"));
    }
}
