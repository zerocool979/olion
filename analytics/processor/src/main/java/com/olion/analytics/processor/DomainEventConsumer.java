package com.olion.analytics.processor;

import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.kafka.annotation.KafkaListener;
import org.springframework.kafka.support.Acknowledgment;
import org.springframework.stereotype.Component;

import java.time.Duration;

@Component
public class DomainEventConsumer {
    private static final Logger log = LoggerFactory.getLogger(DomainEventConsumer.class);
    private final EventProcessingService service;
    private final DlqPublisher dlq;
    private final String domainTopic;

    public DomainEventConsumer(EventProcessingService service, DlqPublisher dlq,
                               @Value("${olion.kafka.domain-topic}") String domainTopic) {
        this.service = service;
        this.dlq = dlq;
        this.domainTopic = domainTopic;
    }

    @KafkaListener(topics = "${olion.kafka.domain-topic}", groupId = "${spring.kafka.consumer.group-id}")
    public void onMessage(ConsumerRecord<String, String> record, Acknowledgment ack) {
        TraceContext.apply(record);
        String raw = record.value();
        try {
            EventProcessingService.ProcessResult result = service.process(raw, record.topic(), record.partition(), record.offset());
            if (!result.accepted()) {
                dlq.publishDomainDlq(record.topic(), record.key(), raw, result.stage(), result.errorCode(), result.errorMessage(),
                        result.envelope() == null ? null : result.envelope().traceId());
                log.warn("domain event sent to DLQ stage={} code={} offset={} partition={}", result.stage(), result.errorCode(), record.offset(), record.partition());
            } else {
                log.info("domain event processed event_id={} event_type={} duplicate={} offset={} partition={}",
                        result.envelope() == null ? null : result.envelope().eventId(),
                        result.envelope() == null ? null : result.envelope().eventType(),
                        result.duplicate(), record.offset(), record.partition());
            }
            ack.acknowledge();
        } catch (Exception e) {
            log.error("domain event load failure offset={} partition={} err={}", record.offset(), record.partition(), e.toString());
            try {
                EventEnvelope envelope = null;
                try { envelope = EventEnvelope.parse(raw, new com.fasterxml.jackson.databind.ObjectMapper().registerModule(new com.fasterxml.jackson.datatype.jsr310.JavaTimeModule())); } catch (Exception ignored) {}
                service.recordLoadFailure(envelope, record.topic(), record.partition(), record.offset(), e);
            } catch (Exception recordFailureError) {
                // The database is still unavailable. Merely returning without
                // acking would leave the consumer position advanced and rely on
                // a rebalance to retry. Nack instead so the container seeks
                // back to this record and retries after the database recovers.
                log.warn("failure record not persisted; retrying offset={} partition={} err={}",
                        record.offset(), record.partition(), recordFailureError.toString());
                try {
                    ack.nack(Duration.ofSeconds(2));
                } catch (Exception nackError) {
                    log.error("nack failed offset={} partition={} err={}",
                            record.offset(), record.partition(), nackError.toString());
                }
                return;
            }
            dlq.publishDomainDlq(record.topic(), record.key(), raw, "LOAD", "LOAD_ERROR", e.getMessage(), null);
            ack.acknowledge();
        } finally {
            TraceContext.clear();
        }
    }
}
