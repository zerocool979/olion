package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import org.apache.kafka.clients.producer.ProducerRecord;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.kafka.core.KafkaTemplate;
import org.springframework.stereotype.Component;

import java.time.Instant;
import java.util.UUID;
import java.util.concurrent.TimeUnit;

@Component
public class DlqPublisher {
    private static final Logger log = LoggerFactory.getLogger(DlqPublisher.class);
    private final KafkaTemplate<String, String> kafka;
    private final ObjectMapper mapper;
    private final String domainDlqTopic;
    private final String logDlqTopic;
    private final RetryExecutor retry = RetryExecutor.defaults();

    public DlqPublisher(KafkaTemplate<String, String> kafka, ObjectMapper mapper,
                        @Value("${olion.kafka.domain-dlq-topic}") String domainDlqTopic,
                        @Value("${olion.kafka.log-dlq-topic}") String logDlqTopic) {
        this.kafka = kafka;
        this.mapper = mapper;
        this.domainDlqTopic = domainDlqTopic;
        this.logDlqTopic = logDlqTopic;
    }

    public void publishDomainDlq(String originalTopic, String key, String rawValue, String stage, String errorCode, String errorMessage, String traceId) {
        publish(domainDlqTopic, originalTopic, key, rawValue, stage, errorCode, errorMessage, traceId);
    }

    public void publishLogDlq(String originalTopic, String key, String rawValue, String stage, String errorCode, String errorMessage, String traceId) {
        publish(logDlqTopic, originalTopic, key, rawValue, stage, errorCode, errorMessage, traceId);
    }

    private void publish(String dlqTopic, String originalTopic, String key, String rawValue, String stage, String errorCode, String errorMessage, String traceId) {
        try {
            ObjectNode node = mapper.createObjectNode();
            // dlq_id stabil per percobaan publish: retry mengirim ulang pesan
            // yang sama sehingga replay dapat melakukan deduplikasi.
            node.put("dlq_id", UUID.randomUUID().toString());
            node.put("failed_at", Instant.now().toString());
            node.put("original_topic", originalTopic);
            node.put("stage", stage);
            node.put("error_code", errorCode);
            node.put("error_message", truncate(errorMessage, 2000));
            if (traceId != null) node.put("trace_id", traceId);
            node.put("original_message", truncate(rawValue, 15000));
            String payload = mapper.writeValueAsString(node);
            ProducerRecord<String, String> rec = new ProducerRecord<>(dlqTopic, key, payload);
            retry.call("dlq.publish", () -> {
                try {
                    kafka.send(rec).get(5, TimeUnit.SECONDS);
                    return null;
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    throw new IllegalStateException("dlq publish interrupted", e);
                } catch (Exception e) {
                    throw new IllegalStateException("dlq publish failed: " + e.getMessage(), e);
                }
            }, e -> true);
            log.info("DLQ message published topic={} stage={} code={}", dlqTopic, stage, errorCode);
        } catch (Exception e) {
            log.error("failed to publish DLQ message topic={} stage={} err={}", dlqTopic, stage, e.toString());
        }
    }

    private static String truncate(String s, int max) {
        if (s == null) return "";
        return s.length() <= max ? s : s.substring(0, max);
    }
}
