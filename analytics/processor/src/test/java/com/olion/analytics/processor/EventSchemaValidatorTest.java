package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.*;

class EventSchemaValidatorTest {
    private final ObjectMapper mapper = new ObjectMapper();
    private EventSchemaValidator validator;

    @BeforeEach
    void setUp() throws Exception {
        validator = new EventSchemaValidator(mapper);
        validator.init();
    }

    @Test
    void acceptsValidDiscussionCreatedEvent() throws Exception {
        ObjectNode event = validDiscussionCreated();
        assertDoesNotThrow(() -> validator.validate(event));
    }

    @Test
    void rejectsMissingRequiredEnvelopeField() throws Exception {
        ObjectNode event = validDiscussionCreated();
        event.remove("producer");
        IllegalArgumentException ex = assertThrows(IllegalArgumentException.class, () -> validator.validate(event));
        assertTrue(ex.getMessage().contains("schema"));
    }

    @Test
    void rejectsPrivateFieldInPayload() throws Exception {
        ObjectNode event = validDiscussionCreated();
        ((ObjectNode) event.get("payload")).put("email", "leak@example.com");
        IllegalArgumentException ex = assertThrows(IllegalArgumentException.class, () -> validator.validate(event));
        assertTrue(ex.getMessage().contains("schema"));
    }

    @Test
    void rejectsUnknownEventType() throws Exception {
        ObjectNode event = validDiscussionCreated();
        event.put("event_type", "discussion.unknown");
        assertThrows(IllegalArgumentException.class, () -> validator.validate(event));
    }

    private ObjectNode validDiscussionCreated() {
        ObjectNode root = mapper.createObjectNode();
        root.put("event_id", "01a23443-902a-7dda-9869-5c1ca1a191f4");
        root.put("event_type", "discussion.created");
        root.put("schema_version", 1);
        root.put("occurred_at", "2026-12-02T00:59:32.779Z");
        root.put("producer", "discussion-service");
        root.put("aggregate_type", "discussion");
        root.put("aggregate_id", "01a23443-902a-7dc6-9954-cff97c9ab8bc");
        root.put("actor_ref", "act_ug4h2q5gztgedyqk6vqo7z6tpy");
        root.put("trace_id", "367d0a1ed4e9e7b42f5748fab88b802d");
        ObjectNode payload = root.putObject("payload");
        payload.put("discussion_id", "01a23443-902a-7dc6-9954-cff97c9ab8bc");
        payload.put("pseudonym_id", "01a23442-45ce-75bd-86f3-0996bbeb7127");
        payload.put("category_id", "0192f1a4-1111-7a00-8b00-000000000005");
        payload.put("category_slug", "budaya");
        payload.put("mode", "INFORMATIF");
        payload.put("discipline", "BEBAS");
        payload.put("title_length", 20);
        payload.put("content_length", 28);
        return root;
    }
}
