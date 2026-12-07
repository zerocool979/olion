package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.slf4j.MDC;
import org.springframework.kafka.annotation.KafkaListener;
import org.springframework.kafka.support.Acknowledgment;
import org.springframework.stereotype.Component;

import java.time.Instant;
import java.util.UUID;

@Component
public class LogIngestConsumer {
    private static final Logger log = LoggerFactory.getLogger(LogIngestConsumer.class);
    private final ObjectMapper mapper;
    private final AnalyticsRepository repo;
    private final DlqPublisher dlq;

    public LogIngestConsumer(ObjectMapper mapper, AnalyticsRepository repo, DlqPublisher dlq) {
        this.mapper = mapper;
        this.repo = repo;
        this.dlq = dlq;
    }

    @KafkaListener(topics = "${olion.kafka.log-topic}", groupId = "${spring.kafka.consumer.group-id}-logs")
    public void onLog(ConsumerRecord<String, String> record, Acknowledgment ack) {
        TraceContext.apply(record);
        String raw = record.value();
        try {
            JsonNode root = mapper.readTree(raw);
            UUID logId = UUID.fromString(text(root, "log_id"));
            Instant loggedAt = Instant.parse(text(root, "logged_at"));
            String level = text(root, "level");
            String service = text(root, "service");
            String environment = root.path("environment").asText("development");
            String traceId = opt(root, "trace_id");
            String requestId = opt(root, "request_id");
            String message = root.path("message").asText("");
            JsonNode fields = root.has("fields") && root.get("fields").isObject() ? root.get("fields") : mapper.createObjectNode();
            // Envelope log olion.system.logs.v1 membawa kedua nilai; jadikan
            // sumber utama agar log processor sendiri dapat dikorelasikan.
            TraceContext.putTraceId(traceId);
            if (requestId != null) {
                MDC.put("request_id", requestId);
            }
            repo.insertApplicationLog(logId, loggedAt, level, service, environment, traceId, requestId, message, fields);
            ack.acknowledge();
        } catch (Exception e) {
            log.warn("log ingest failed offset={} err={}", record.offset(), e.toString());
            dlq.publishLogDlq(record.topic(), record.key(), raw, "PARSE", "LOG_INVALID", e.getMessage(), null);
            ack.acknowledge();
        } finally {
            TraceContext.clear();
        }
    }

    private static String text(JsonNode root, String field) {
        JsonNode n = root.get(field);
        if (n == null || n.isNull() || n.asText().isBlank()) throw new IllegalArgumentException("field wajib: " + field);
        return n.asText();
    }

    private static String opt(JsonNode root, String field) {
        JsonNode n = root.get(field);
        if (n == null || n.isNull()) return null;
        String v = n.asText();
        return v == null || v.isBlank() ? null : v;
    }
}
