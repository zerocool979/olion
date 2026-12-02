package com.olion.analytics.api;

import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;

import java.time.LocalDate;
import java.util.Map;

@RestController
@RequestMapping("/api/v1/analytics")
public class AnalyticsController {
    private final AnalyticsRepository repo;

    public AnalyticsController(AnalyticsRepository repo) {
        this.repo = repo;
    }

    @GetMapping("/overview")
    public ResponseEntity<?> overview(@RequestParam(required = false) String from,
                                      @RequestParam(required = false) String to,
                                      @RequestHeader(value = "X-Request-ID", required = false) String requestId,
                                      @RequestHeader(value = "X-Trace-ID", required = false) String traceId) {
        try {
            LocalDate[] range = range(from, to);
            return ResponseEntity.ok(ApiResponse.ok(repo.overview(range[0], range[1]), requestId));
        } catch (Exception e) {
            return badRequest(e, requestId, traceId);
        }
    }

    @GetMapping("/activity/daily")
    public ResponseEntity<?> daily(@RequestParam(required = false) String from,
                                   @RequestParam(required = false) String to,
                                   @RequestHeader(value = "X-Request-ID", required = false) String requestId,
                                   @RequestHeader(value = "X-Trace-ID", required = false) String traceId) {
        try {
            LocalDate[] range = range(from, to);
            return ResponseEntity.ok(ApiResponse.ok(repo.dailyActivity(range[0], range[1]), requestId));
        } catch (Exception e) {
            return badRequest(e, requestId, traceId);
        }
    }

    @GetMapping("/moderation/daily")
    public ResponseEntity<?> moderationDaily(@RequestParam(required = false) String from,
                                             @RequestParam(required = false) String to,
                                             @RequestHeader(value = "X-Request-ID", required = false) String requestId,
                                             @RequestHeader(value = "X-Trace-ID", required = false) String traceId) {
        try {
            LocalDate[] range = range(from, to);
            return ResponseEntity.ok(ApiResponse.ok(repo.moderationDaily(range[0], range[1]), requestId));
        } catch (Exception e) {
            return badRequest(e, requestId, traceId);
        }
    }

    @GetMapping("/pipeline/errors")
    public ResponseEntity<?> pipelineErrors(@RequestParam(defaultValue = "20") int limit,
                                            @RequestParam(defaultValue = "0") int offset,
                                            @RequestHeader(value = "X-Request-ID", required = false) String requestId) {
        limit = Math.max(1, Math.min(limit, 100));
        offset = Math.max(0, offset);
        long total = repo.countPipelineErrors();
        var items = repo.pipelineErrors(limit, offset);
        boolean hasMore = offset + items.size() < total;
        String next = hasMore ? String.valueOf(offset + limit) : null;
        Map<String, Object> body = ApiResponse.page(items, requestId, limit, next, hasMore);
        ((Map<String, Object>) body.get("meta")).put("total", total);
        return ResponseEntity.ok(body);
    }

    @GetMapping("/logs")
    public ResponseEntity<?> logs(@RequestParam(required = false) String level,
                                  @RequestParam(required = false) String service,
                                  @RequestParam(defaultValue = "20") int limit,
                                  @RequestParam(defaultValue = "0") int offset,
                                  @RequestHeader(value = "X-Request-ID", required = false) String requestId) {
        limit = Math.max(1, Math.min(limit, 100));
        offset = Math.max(0, offset);
        long total = repo.countLogs(level, service);
        var items = repo.logs(level, service, limit, offset);
        boolean hasMore = offset + items.size() < total;
        String next = hasMore ? String.valueOf(offset + limit) : null;
        Map<String, Object> body = ApiResponse.page(items, requestId, limit, next, hasMore);
        ((Map<String, Object>) body.get("meta")).put("total", total);
        return ResponseEntity.ok(body);
    }

    private LocalDate[] range(String from, String to) {
        LocalDate end = (to == null || to.isBlank()) ? LocalDate.now() : LocalDate.parse(to);
        LocalDate start = (from == null || from.isBlank()) ? end.minusDays(30) : LocalDate.parse(from);
        if (start.isAfter(end)) throw new IllegalArgumentException("from harus <= to");
        return new LocalDate[]{start, end};
    }

    private ResponseEntity<?> badRequest(Exception e, String requestId, String traceId) {
        return ResponseEntity.status(HttpStatus.BAD_REQUEST).body(ApiResponse.error("BAD_REQUEST", "Parameter tidak valid: " + e.getMessage(), requestId, traceId));
    }
}
