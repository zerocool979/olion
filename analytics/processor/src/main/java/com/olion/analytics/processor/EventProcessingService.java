package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.ObjectMapper;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.time.Instant;
import java.util.UUID;

@Service
public class EventProcessingService {
    private static final Logger log = LoggerFactory.getLogger(EventProcessingService.class);
    private final ObjectMapper mapper;
    private final EventSchemaValidator validator;
    private final AnalyticsRepository repo;

    public EventProcessingService(ObjectMapper mapper, EventSchemaValidator validator, AnalyticsRepository repo) {
        this.mapper = mapper;
        this.validator = validator;
        this.repo = repo;
    }

    public record ProcessResult(boolean accepted, boolean duplicate, String stage, String errorCode, String errorMessage, EventEnvelope envelope) {
        static ProcessResult ok(EventEnvelope e, boolean duplicate) { return new ProcessResult(true, duplicate, null, null, null, e); }
        static ProcessResult fail(String stage, String code, String msg, EventEnvelope e) { return new ProcessResult(false, false, stage, code, msg, e); }
    }

    @Transactional
    public ProcessResult process(String rawJson, String sourceTopic, Integer partition, Long offset) {
        EventEnvelope envelope = null;
        try {
            envelope = EventEnvelope.parse(rawJson, mapper);
        } catch (Exception e) {
            repo.insertPipelineError(Instant.now(), "PARSE", null, null, sourceTopic, partition, offset, null, "PARSE_ERROR", e.getMessage(), null);
            return ProcessResult.fail("PARSE", "PARSE_ERROR", e.getMessage(), null);
        }

        try {
            validator.validate(envelope.raw());
        } catch (Exception e) {
            repo.insertPipelineError(Instant.now(), "VALIDATE", envelope.eventId(), envelope.eventType(), sourceTopic, partition, offset, envelope.traceId(), "SCHEMA_INVALID", e.getMessage(), envelope.raw());
            return ProcessResult.fail("VALIDATE", "SCHEMA_INVALID", e.getMessage(), envelope);
        }

        try {
            boolean inserted = repo.insertRawEvent(envelope);
            if (!inserted) {
                log.debug("duplicate event ignored event_id={}", envelope.eventId());
                return ProcessResult.ok(envelope, true);
            }
            repo.insertProcessedEvent(envelope);
            repo.applyDailyMetrics(envelope);
            return ProcessResult.ok(envelope, false);
        } catch (Exception e) {
            // transaction will roll back; caller records pipeline error outside tx
            throw new RuntimeException("LOAD_ERROR: " + e.getMessage(), e);
        }
    }

    @Transactional
    public void recordLoadFailure(EventEnvelope envelope, String sourceTopic, Integer partition, Long offset, Exception e) {
        UUID eventId = envelope == null ? null : envelope.eventId();
        String eventType = envelope == null ? null : envelope.eventType();
        String traceId = envelope == null ? null : envelope.traceId();
        repo.insertPipelineError(Instant.now(), "LOAD", eventId, eventType, sourceTopic, partition, offset, traceId, "LOAD_ERROR", e.getMessage(), envelope == null ? null : envelope.raw());
    }
}
