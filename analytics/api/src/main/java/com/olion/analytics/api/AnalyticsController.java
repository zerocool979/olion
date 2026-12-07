package com.olion.analytics.api;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;

import java.time.Instant;
import java.time.LocalDate;
import java.time.OffsetDateTime;
import java.time.format.DateTimeParseException;
import java.util.Map;

@RestController
@RequestMapping("/api/v1/analytics")
public class AnalyticsController {
    private static final Logger log = LoggerFactory.getLogger(AnalyticsController.class);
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

    /**
     * Audit trail read-only. Endpoint ini tidak memiliki pasangan POST/PUT/
     * DELETE: satu-satunya penulis tabel adalah analytics-processor, dan
     * PostgreSQL menolak UPDATE/DELETE lewat privilege + trigger.
     */
    @GetMapping("/audit-trail")
    public ResponseEntity<?> auditTrail(@RequestParam(required = false) String actor_ref,
                                        @RequestParam(required = false) String action,
                                        @RequestParam(required = false) String target_type,
                                        @RequestParam(required = false) String target_id,
                                        @RequestParam(required = false) String trace_id,
                                        @RequestParam(required = false) String from,
                                        @RequestParam(required = false) String to,
                                        @RequestParam(defaultValue = "20") int limit,
                                        @RequestParam(defaultValue = "0") int offset,
                                        @RequestHeader(value = "X-Request-ID", required = false) String requestId,
                                        @RequestHeader(value = "X-Trace-ID", required = false) String traceId) {
        limit = Math.max(1, Math.min(limit, 100));
        offset = Math.max(0, offset);
        try {
            Instant fromInstant = parseInstant(from, false);
            Instant toInstant = parseInstant(to, true);
            if (fromInstant != null && toInstant != null && fromInstant.isAfter(toInstant)) {
                throw new IllegalArgumentException("from harus <= to");
            }
            long total = repo.countAuditTrail(actor_ref, action, target_type, target_id, trace_id, fromInstant, toInstant);
            var items = repo.auditTrail(actor_ref, action, target_type, target_id, trace_id, fromInstant, toInstant, limit, offset);
            boolean hasMore = offset + items.size() < total;
            String next = hasMore ? String.valueOf(offset + limit) : null;
            Map<String, Object> body = ApiResponse.page(items, requestId, limit, next, hasMore);
            Map<String, Object> meta = (Map<String, Object>) body.get("meta");
            meta.put("total", total);
            meta.put("trace_id", traceId == null ? "" : traceId);
            log.debug("audit trail returned rows={} total={} trace_id={}", items.size(), total, traceId);
            return ResponseEntity.ok(body);
        } catch (DateTimeParseException | IllegalArgumentException e) {
            return badRequest(e, requestId, traceId);
        } catch (Exception e) {
            log.error("audit trail query failed", e);
            return ResponseEntity.status(HttpStatus.INTERNAL_SERVER_ERROR)
                    .body(ApiResponse.error("INTERNAL_ERROR", "Gagal membaca audit trail", requestId, traceId));
        }
    }

    private Instant parseInstant(String value, boolean endOfDay) {
        if (value == null || value.isBlank()) {
            return null;
        }
        String v = value.trim();
        try {
            return Instant.parse(v);
        } catch (DateTimeParseException ignored) {
            // lanjut ke format berikutnya
        }
        try {
            return OffsetDateTime.parse(v).toInstant();
        } catch (DateTimeParseException ignored) {
            // lanjut ke tanggal saja
        }
        LocalDate date = LocalDate.parse(v);
        return endOfDay
                ? date.plusDays(1).atStartOfDay(java.time.ZoneOffset.UTC).toInstant().minusNanos(1)
                : date.atStartOfDay(java.time.ZoneOffset.UTC).toInstant();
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
