package com.olion.analytics.api;

import org.junit.jupiter.api.Test;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;

import java.time.Instant;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class AnalyticsControllerAuditTrailTest {
    private final AnalyticsRepository repo = mock(AnalyticsRepository.class);
    private final AnalyticsController controller = new AnalyticsController(repo);

    @Test
    void returnsPagedAuditTrailWithTraceMetadata() {
        when(repo.countAuditTrail(any(), any(), any(), any(), any(), any(), any())).thenReturn(1L);
        when(repo.auditTrail(any(), any(), any(), any(), any(), any(), any(), anyInt(), anyInt()))
                .thenReturn(List.of(Map.of("action", "DISCUSSION_CREATED", "trace_id", "abc")));

        ResponseEntity<?> response = controller.auditTrail(null, "discussion_created", null, null, null,
                "2026-12-01", "2026-12-07", 20, 0, "req-1", "abc");

        assertEquals(HttpStatus.OK, response.getStatusCode());
        @SuppressWarnings("unchecked")
        Map<String, Object> body = (Map<String, Object>) response.getBody();
        @SuppressWarnings("unchecked")
        Map<String, Object> meta = (Map<String, Object>) body.get("meta");
        assertEquals(1L, meta.get("total"));
        assertEquals("abc", meta.get("trace_id"));
        assertEquals("req-1", meta.get("request_id"));
        verify(repo).countAuditTrail(isNull(), eq("discussion_created"), isNull(), isNull(), isNull(),
                eq(Instant.parse("2026-12-01T00:00:00Z")), any());
    }

    @Test
    void rejectsInvertedRangeWithoutQueryingDatabase() {
        ResponseEntity<?> response = controller.auditTrail(null, null, null, null, null,
                "2026-12-07", "2026-12-01", 20, 0, "req-2", "abc");

        assertEquals(HttpStatus.BAD_REQUEST, response.getStatusCode());
        verifyNoInteractions(repo);
    }

    @Test
    void clampsLimitToMaximumOneHundred() {
        when(repo.countAuditTrail(any(), any(), any(), any(), any(), any(), any())).thenReturn(0L);
        when(repo.auditTrail(any(), any(), any(), any(), any(), any(), any(), eq(100), eq(0)))
                .thenReturn(List.of());

        ResponseEntity<?> response = controller.auditTrail(null, null, null, null, null,
                null, null, 5000, -10, null, null);

        assertEquals(HttpStatus.OK, response.getStatusCode());
    }
}
