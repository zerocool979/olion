package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;

import java.time.Instant;
import java.util.UUID;

public record EventEnvelope(
        UUID eventId,
        String eventType,
        int schemaVersion,
        Instant occurredAt,
        String producer,
        String aggregateType,
        String aggregateId,
        String actorRef,
        String traceId,
        JsonNode payload,
        JsonNode raw
) {
    public static EventEnvelope parse(String json, ObjectMapper mapper) throws Exception {
        JsonNode root = mapper.readTree(json);
        UUID eventId = UUID.fromString(reqText(root, "event_id"));
        String eventType = reqText(root, "event_type");
        int schemaVersion = root.path("schema_version").asInt(-1);
        Instant occurredAt = Instant.parse(reqText(root, "occurred_at").replace("Z", "Z"));
        String producer = reqText(root, "producer");
        String aggregateType = reqText(root, "aggregate_type");
        String aggregateId = reqText(root, "aggregate_id");
        String actorRef = optText(root, "actor_ref");
        String traceId = optText(root, "trace_id");
        JsonNode payload = root.get("payload");
        if (payload == null || !payload.isObject()) {
            throw new IllegalArgumentException("payload harus object");
        }
        return new EventEnvelope(eventId, eventType, schemaVersion, occurredAt, producer, aggregateType, aggregateId, actorRef, traceId, payload, root);
    }

    private static String reqText(JsonNode root, String field) {
        JsonNode n = root.get(field);
        if (n == null || n.isNull() || !n.isTextual() || n.asText().isBlank()) {
            throw new IllegalArgumentException("field wajib: " + field);
        }
        return n.asText();
    }

    private static String optText(JsonNode root, String field) {
        JsonNode n = root.get(field);
        if (n == null || n.isNull()) return null;
        return n.isTextual() ? n.asText() : null;
    }
}
