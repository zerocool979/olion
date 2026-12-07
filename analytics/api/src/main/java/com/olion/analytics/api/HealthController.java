package com.olion.analytics.api;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * Health probe Analytics API. Berbeda dari actuator, endpoint ini merupakan
 * kontrak operasional untuk Docker healthcheck dan pengujian 3 node: status
 * 200 hanya keluar bila koneksi Analytics PostgreSQL benar-benar hidup.
 */
@RestController
public class HealthController {
    private static final Logger log = LoggerFactory.getLogger(HealthController.class);
    private final JdbcTemplate jdbc;

    public HealthController(JdbcTemplate jdbc) {
        this.jdbc = jdbc;
    }

    @GetMapping("/healthz")
    public ResponseEntity<Map<String, Object>> healthz() {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("service", "analytics-api");
        body.put("checked_at", Instant.now().toString());
        try {
            Integer one = jdbc.queryForObject("SELECT 1", Integer.class);
            body.put("status", one != null && one == 1 ? "ok" : "degraded");
            body.put("database", one != null && one == 1 ? "up" : "down");
            if (one != null && one == 1) {
                return ResponseEntity.ok(body);
            }
            return ResponseEntity.status(HttpStatus.SERVICE_UNAVAILABLE).body(body);
        } catch (Exception e) {
            log.error("healthz database check failed", e);
            body.put("status", "degraded");
            body.put("database", "down");
            return ResponseEntity.status(HttpStatus.SERVICE_UNAVAILABLE).body(body);
        }
    }
}
