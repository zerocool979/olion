package com.olion.analytics.api;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.slf4j.MDC;
import org.springframework.core.Ordered;
import org.springframework.core.annotation.Order;
import org.springframework.stereotype.Component;
import org.springframework.web.filter.OncePerRequestFilter;

import java.io.IOException;
import java.util.UUID;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Meneruskan korelasi HTTP ke seluruh log dan respons Analytics API.
 *
 * <p>Nilai diambil dari {@code X-Trace-Id} (atau {@code traceparent} W3C),
 * {@code X-Request-Id}, lalu diterbitkan ulang pada respons agar satu
 * transaksi dapat dilacak dari Gateway sampai Analytics DB.</p>
 */
@Component
@Order(Ordered.HIGHEST_PRECEDENCE)
public class CorrelationFilter extends OncePerRequestFilter {
    public static final String TRACE_HEADER = "X-Trace-Id";
    public static final String REQUEST_HEADER = "X-Request-Id";
    private static final Pattern TRACE_ID = Pattern.compile("^[0-9a-f]{32}$");
    private static final Pattern TRACEPARENT = Pattern.compile("^[0-9a-f]{2}-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$");

    @Override
    protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response, FilterChain chain)
            throws ServletException, IOException {
        String traceId = normalizeTrace(request.getHeader(TRACE_HEADER));
        if (traceId == null) {
            traceId = traceFromTraceparent(request.getHeader("traceparent"));
        }
        if (traceId == null) {
            traceId = UUID.randomUUID().toString().replace("-", "");
        }
        String requestId = blankToNull(request.getHeader(REQUEST_HEADER));
        if (requestId == null) {
            requestId = UUID.randomUUID().toString();
        }
        MDC.put("trace_id", traceId);
        MDC.put("request_id", requestId);
        response.setHeader(TRACE_HEADER, traceId);
        response.setHeader(REQUEST_HEADER, requestId);
        try {
            chain.doFilter(request, response);
        } finally {
            MDC.remove("trace_id");
            MDC.remove("request_id");
        }
    }

    private static String normalizeTrace(String value) {
        if (value == null) {
            return null;
        }
        String v = value.trim().toLowerCase();
        return TRACE_ID.matcher(v).matches() ? v : null;
    }

    private static String traceFromTraceparent(String value) {
        if (value == null) {
            return null;
        }
        Matcher m = TRACEPARENT.matcher(value.trim().toLowerCase());
        return m.matches() ? m.group(1) : null;
    }

    private static String blankToNull(String value) {
        return value == null || value.isBlank() ? null : value.trim();
    }
}
