package com.olion.analytics.api;

import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Repository;

import java.sql.Date;
import java.sql.Timestamp;
import java.time.Instant;
import java.time.LocalDate;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

@Repository
public class AnalyticsRepository {
    private final JdbcTemplate jdbc;
    private final RetryExecutor retry = RetryExecutor.defaults();

    public AnalyticsRepository(JdbcTemplate jdbc) {
        this.jdbc = jdbc;
    }

    public Map<String, Object> overview(LocalDate from, LocalDate to) {
        String sql = """
            SELECT
              COALESCE(SUM(new_users),0) AS new_users,
              COALESCE(SUM(login_successes),0) AS login_successes,
              COALESCE(SUM(discussions_created),0) AS discussions_created,
              COALESCE(SUM(comments_created),0) AS comments_created,
              COALESCE(SUM(votes_cast),0) AS votes_cast,
              COALESCE(SUM(reports_submitted),0) AS reports_submitted,
              COALESCE(SUM(moderation_actions),0) AS moderation_actions
            FROM daily_activity_metrics WHERE metric_date BETWEEN ? AND ?
            """;
        Map<String, Object> totals = retry.call("overview.totals",
                () -> jdbc.queryForMap(sql, Date.valueOf(from), Date.valueOf(to)));
        Long pipelineErrors = retry.call("overview.pipeline_errors",
                () -> jdbc.queryForObject("SELECT COUNT(*) FROM pipeline_errors WHERE occurred_at::date BETWEEN ? AND ?", Long.class, Date.valueOf(from), Date.valueOf(to)));
        totals.put("pipeline_errors", pipelineErrors == null ? 0 : pipelineErrors);
        totals.put("from", from.toString());
        totals.put("to", to.toString());
        totals.put("timezone", "UTC");
        return totals;
    }

    public List<Map<String, Object>> dailyActivity(LocalDate from, LocalDate to) {
        return retry.call("daily_activity", () -> jdbc.queryForList("""
            SELECT metric_date::text AS metric_date, new_users, login_successes, discussions_created, discussions_updated, discussions_deleted,
                   comments_created, comments_updated, comments_deleted, votes_cast, reports_submitted, moderation_actions, updated_at
            FROM daily_activity_metrics WHERE metric_date BETWEEN ? AND ? ORDER BY metric_date ASC
            """, Date.valueOf(from), Date.valueOf(to)));
    }

    public List<Map<String, Object>> moderationDaily(LocalDate from, LocalDate to) {
        return retry.call("moderation_daily", () -> jdbc.queryForList("""
            SELECT metric_date::text AS metric_date, reports_submitted, reports_resolved, reports_dismissed, hide_actions, unhide_actions, moderation_actions_total, updated_at
            FROM moderation_metrics WHERE metric_date BETWEEN ? AND ? ORDER BY metric_date ASC
            """, Date.valueOf(from), Date.valueOf(to)));
    }

    public List<Map<String, Object>> pipelineErrors(int limit, int offset) {
        return retry.call("pipeline_errors", () -> jdbc.queryForList("""
            SELECT id, occurred_at, stage, event_id::text AS event_id, event_type, source_topic, source_partition, source_offset, trace_id, error_code, error_message
            FROM pipeline_errors ORDER BY occurred_at DESC LIMIT ? OFFSET ?
            """, limit, offset));
    }

    public long countPipelineErrors() {
        Long n = retry.call("pipeline_errors.count",
                () -> jdbc.queryForObject("SELECT COUNT(*) FROM pipeline_errors", Long.class));
        return n == null ? 0 : n;
    }

    public List<Map<String, Object>> logs(String level, String service, int limit, int offset) {
        StringBuilder sql = new StringBuilder("""
            SELECT log_id::text AS log_id, logged_at, level, service, environment, trace_id, request_id, message, fields
            FROM application_logs WHERE 1=1
            """);
        ArrayList<Object> args = new ArrayList<>();
        if (level != null && !level.isBlank()) { sql.append(" AND level = ?"); args.add(level.toUpperCase()); }
        if (service != null && !service.isBlank()) { sql.append(" AND service = ?"); args.add(service); }
        sql.append(" ORDER BY logged_at DESC LIMIT ? OFFSET ?");
        args.add(limit); args.add(offset);
        return retry.call("logs", () -> jdbc.queryForList(sql.toString(), args.toArray()));
    }

    public long countLogs(String level, String service) {
        StringBuilder sql = new StringBuilder("SELECT COUNT(*) FROM application_logs WHERE 1=1");
        ArrayList<Object> args = new ArrayList<>();
        if (level != null && !level.isBlank()) { sql.append(" AND level = ?"); args.add(level.toUpperCase()); }
        if (service != null && !service.isBlank()) { sql.append(" AND service = ?"); args.add(service); }
        Long n = retry.call("logs.count", () -> jdbc.queryForObject(sql.toString(), Long.class, args.toArray()));
        return n == null ? 0 : n;
    }

    /**
     * Membaca audit trail. Hanya SELECT: tidak ada jalur tulis dari API.
     */
    public List<Map<String, Object>> auditTrail(String actorRef, String action, String targetType,
                                                String targetId, String traceId,
                                                Instant from, Instant to, int limit, int offset) {
        StringBuilder sql = new StringBuilder("""
            SELECT audit_id::text AS audit_id, occurred_at, actor_ref, source_service,
                   source_ip_or_origin, action, target_type, target_id, before_state,
                   after_state, result, trace_id, request_id, recorded_at
            FROM analytics.audit_trail WHERE 1=1
            """);
        ArrayList<Object> args = new ArrayList<>();
        appendAuditFilters(sql, args, actorRef, action, targetType, targetId, traceId, from, to);
        sql.append(" ORDER BY occurred_at DESC, audit_id DESC LIMIT ? OFFSET ?");
        args.add(limit);
        args.add(offset);
        return retry.call("audit_trail", () -> jdbc.queryForList(sql.toString(), args.toArray()));
    }

    public long countAuditTrail(String actorRef, String action, String targetType,
                                String targetId, String traceId, Instant from, Instant to) {
        StringBuilder sql = new StringBuilder("SELECT COUNT(*) FROM analytics.audit_trail WHERE 1=1");
        ArrayList<Object> args = new ArrayList<>();
        appendAuditFilters(sql, args, actorRef, action, targetType, targetId, traceId, from, to);
        Long n = retry.call("audit_trail.count", () -> jdbc.queryForObject(sql.toString(), Long.class, args.toArray()));
        return n == null ? 0 : n;
    }

    private static void appendAuditFilters(StringBuilder sql, List<Object> args,
                                           String actorRef, String action, String targetType,
                                           String targetId, String traceId, Instant from, Instant to) {
        if (actorRef != null && !actorRef.isBlank()) { sql.append(" AND actor_ref = ?"); args.add(actorRef); }
        if (action != null && !action.isBlank()) { sql.append(" AND action = ?"); args.add(action.toUpperCase()); }
        if (targetType != null && !targetType.isBlank()) { sql.append(" AND target_type = ?"); args.add(targetType); }
        if (targetId != null && !targetId.isBlank()) { sql.append(" AND target_id = ?"); args.add(targetId); }
        if (traceId != null && !traceId.isBlank()) { sql.append(" AND trace_id = ?"); args.add(traceId); }
        if (from != null) { sql.append(" AND occurred_at >= ?"); args.add(Timestamp.from(from)); }
        if (to != null) { sql.append(" AND occurred_at <= ?"); args.add(Timestamp.from(to)); }
    }
}
