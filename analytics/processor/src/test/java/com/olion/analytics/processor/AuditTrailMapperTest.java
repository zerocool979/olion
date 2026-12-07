package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;

import java.util.UUID;

import static org.junit.jupiter.api.Assertions.*;

class AuditTrailMapperTest {
    private final ObjectMapper mapper = new ObjectMapper();

    private EventEnvelope envelope(String eventType) throws Exception {
        String json = """
            {"event_id":"01a23443-902a-7dda-9869-5c1ca1a191f4",
             "event_type":"%s","schema_version":1,"occurred_at":"2026-12-02T00:59:32.779Z",
             "producer":"discussion-service","aggregate_type":"discussion",
             "aggregate_id":"01a23443-902a-7dc6-9954-cff97c9ab8bc",
             "actor_ref":"act_ug4h2q5gztgedyqk6vqo7z6tpy",
             "trace_id":"367d0a1ed4e9e7b42f5748fab88b802d","payload":{"x":1}}
            """.formatted(eventType);
        return EventEnvelope.parse(json, mapper);
    }

    @Test
    void auditedEventTypesCoverPerson2Contract() {
        assertTrue(AuditTrailMapper.isAudited("user.registered"));
        assertTrue(AuditTrailMapper.isAudited("user.login_succeeded"));
        assertTrue(AuditTrailMapper.isAudited("pseudonym.changed"));
        assertTrue(AuditTrailMapper.isAudited("discussion.created"));
        assertTrue(AuditTrailMapper.isAudited("comment.deleted"));
        assertTrue(AuditTrailMapper.isAudited("moderation.action_recorded"));
        assertFalse(AuditTrailMapper.isAudited("vote.cast"));
        assertFalse(AuditTrailMapper.isAudited(null));
    }

    @Test
    void auditIdIsDeterministicPerEventAndAction() throws Exception {
        EventEnvelope e = envelope("discussion.created");
        UUID first = AuditTrailMapper.auditId(e);
        UUID second = AuditTrailMapper.auditId(e);
        assertEquals(first, second);
        assertEquals("DISCUSSION_CREATED", AuditTrailMapper.action(e.eventType()));
        assertEquals("kafka://olion.domain.events.v1", AuditTrailMapper.sourceOrigin("olion.domain.events.v1"));
    }

    @Test
    void deletedEventKeepsPayloadAsBeforeState() throws Exception {
        EventEnvelope deleted = envelope("discussion.deleted");
        assertNotNull(AuditTrailMapper.beforeState(deleted));
        assertNull(AuditTrailMapper.afterState(deleted));

        EventEnvelope created = envelope("discussion.created");
        assertNull(AuditTrailMapper.beforeState(created));
        assertNotNull(AuditTrailMapper.afterState(created));
    }
}
