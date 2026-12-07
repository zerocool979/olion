package com.olion.analytics.api;

import org.junit.jupiter.api.Test;
import org.springframework.dao.QueryTimeoutException;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;

import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class HealthControllerTest {
    private final JdbcTemplate jdbc = mock(JdbcTemplate.class);

    @Test
    void returnsOkWhenDatabaseAnswers() {
        when(jdbc.queryForObject("SELECT 1", Integer.class)).thenReturn(1);
        ResponseEntity<Map<String, Object>> response = new HealthController(jdbc).healthz();
        assertEquals(HttpStatus.OK, response.getStatusCode());
        assertEquals("ok", response.getBody().get("status"));
        assertEquals("up", response.getBody().get("database"));
    }

    @Test
    void returnsServiceUnavailableWhenDatabaseIsDown() {
        when(jdbc.queryForObject("SELECT 1", Integer.class)).thenThrow(new QueryTimeoutException("db down"));
        ResponseEntity<Map<String, Object>> response = new HealthController(jdbc).healthz();
        assertEquals(HttpStatus.SERVICE_UNAVAILABLE, response.getStatusCode());
        assertEquals("degraded", response.getBody().get("status"));
        assertEquals("down", response.getBody().get("database"));
    }

    @Test
    void retryExecutorRetriesTransientFailureOnly() {
        AtomicInteger attempts = new AtomicInteger();
        String value = RetryExecutor.defaults().call("unit", () -> {
            if (attempts.incrementAndGet() < 3) {
                throw new QueryTimeoutException("transient");
            }
            return "ok";
        });
        assertEquals("ok", value);
        assertEquals(3, attempts.get());
        verifyNoInteractions(jdbc);
    }
}
