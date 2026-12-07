package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

import java.time.Instant;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class EventProcessingServiceTest {
    private final ObjectMapper mapper = new ObjectMapper();
    private EventSchemaValidator validator;
    private AnalyticsRepository repo;
    private EventProcessingService service;

    @BeforeEach
    void setUp() throws Exception {
        validator = new EventSchemaValidator(mapper);
        validator.init();
        repo = mock(AnalyticsRepository.class);
        service = new EventProcessingService(mapper, validator, repo);
    }

    @Test
    void invalidJsonGoesToPipelineErrorAsParse() {
        EventProcessingService.ProcessResult result = service.process("not-json", "olion.domain.events.v1", 0, 1L);
        assertFalse(result.accepted());
        assertEquals("PARSE", result.stage());
        verify(repo).insertPipelineError(any(Instant.class), eq("PARSE"), isNull(), isNull(), eq("olion.domain.events.v1"), eq(0), eq(1L), isNull(), eq("PARSE_ERROR"), anyString(), isNull());
        verifyNoMoreInteractions(repo);
    }

    @Test
    void schemaInvalidGoesToPipelineErrorAsValidate() {
        ObjectNode event = validDiscussionCreated();
        ((ObjectNode) event.get("payload")).remove("title_length"); // parseable, but schema-invalid
        EventProcessingService.ProcessResult result = service.process(event.toString(), "olion.domain.events.v1", 1, 2L);
        assertFalse(result.accepted());
        assertEquals("VALIDATE", result.stage());
        assertEquals("SCHEMA_INVALID", result.errorCode());
        verify(repo).insertPipelineError(any(Instant.class), eq("VALIDATE"), any(), eq("discussion.created"), eq("olion.domain.events.v1"), eq(1), eq(2L), anyString(), eq("SCHEMA_INVALID"), anyString(), any());
        verify(repo, never()).insertRawEvent(any());
    }

    @Test
    void duplicateEventIsAcceptedButNotProcessedAgain() {
        when(repo.insertRawEvent(any())).thenReturn(false);
        EventProcessingService.ProcessResult result = service.process(validDiscussionCreated().toString(), "olion.domain.events.v1", 0, 3L);
        assertTrue(result.accepted());
        assertTrue(result.duplicate());
        verify(repo).insertRawEvent(any());
        verify(repo, never()).insertProcessedEvent(any());
        verify(repo, never()).applyDailyMetrics(any());
    }

    @Test
    void validEventIsStoredAndAggregated() {
        when(repo.insertRawEvent(any())).thenReturn(true);
        EventProcessingService.ProcessResult result = service.process(validDiscussionCreated().toString(), "olion.domain.events.v1", 0, 4L);
        assertTrue(result.accepted());
        assertFalse(result.duplicate());
        verify(repo).insertRawEvent(any());
        verify(repo).insertProcessedEvent(any());
        verify(repo).applyDailyMetrics(any());
        verify(repo).insertAuditTrail(any(), any(), any(), eq("discussion-service"),
                eq("kafka://olion.domain.events.v1"), eq("DISCUSSION_CREATED"), eq("discussion"),
                anyString(), isNull(), any(), eq("SUCCESS"), anyString(), isNull());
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
