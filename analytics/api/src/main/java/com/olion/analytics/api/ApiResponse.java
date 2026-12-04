package com.olion.analytics.api;

import java.util.Map;

public class ApiResponse {
    public static Map<String, Object> ok(Object data, String requestId) {
        return Map.of("data", data, "meta", Map.of("request_id", requestId == null ? "" : requestId));
    }
    public static Map<String, Object> page(Object data, String requestId, int limit, String nextCursor, boolean hasMore) {
        java.util.HashMap<String, Object> page = new java.util.HashMap<>();
        page.put("limit", limit);
        page.put("has_more", hasMore);
        if (nextCursor != null) page.put("next_cursor", nextCursor);
        java.util.HashMap<String, Object> meta = new java.util.HashMap<>();
        meta.put("request_id", requestId == null ? "" : requestId);
        meta.put("page", page);
        java.util.HashMap<String, Object> body = new java.util.HashMap<>();
        body.put("data", data);
        body.put("meta", meta);
        return body;
    }
    public static Map<String, Object> error(String code, String message, String requestId, String traceId) {
        java.util.HashMap<String, Object> err = new java.util.HashMap<>();
        err.put("code", code);
        err.put("message", message);
        err.put("details", java.util.List.of());
        err.put("request_id", requestId == null ? "" : requestId);
        err.put("trace_id", traceId == null ? "" : traceId);
        return Map.of("error", err);
    }
}
