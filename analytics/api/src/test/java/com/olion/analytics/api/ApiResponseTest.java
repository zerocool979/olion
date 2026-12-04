package com.olion.analytics.api;

import org.junit.jupiter.api.Test;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;

class ApiResponseTest {
    @Test
    void pageResponseIsMutableAndContainsMeta() {
        Map<String, Object> body = ApiResponse.page(List.of("a"), "req-1", 20, "20", true);
        assertEquals(List.of("a"), body.get("data"));
        @SuppressWarnings("unchecked")
        Map<String, Object> meta = (Map<String, Object>) body.get("meta");
        assertEquals("req-1", meta.get("request_id"));
        @SuppressWarnings("unchecked")
        Map<String, Object> page = (Map<String, Object>) meta.get("page");
        assertEquals(20, page.get("limit"));
        assertEquals(true, page.get("has_more"));
        assertEquals("20", page.get("next_cursor"));
        // Regression: previous Map.of caused UnsupportedOperationException in controllers.
        assertDoesNotThrow(() -> body.put("extra", "ok"));
        assertDoesNotThrow(() -> meta.put("x", "y"));
    }

    @Test
    void okResponseContainsRequestId() {
        Map<String, Object> body = ApiResponse.ok(Map.of("k", "v"), "req-2");
        @SuppressWarnings("unchecked")
        Map<String, Object> meta = (Map<String, Object>) body.get("meta");
        assertEquals("req-2", meta.get("request_id"));
    }
}
