package com.olion.analytics.api;

import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Repository;

import java.sql.Date;
import java.time.LocalDate;
import java.util.List;
import java.util.Map;

@Repository
public class AnalyticsRepository {
    private final JdbcTemplate jdbc;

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
        Map<String, Object> totals = jdbc.queryForMap(sql, Date.valueOf(from), Date.valueOf(to));
        Long pipelineErrors = jdbc.queryForObject("SELECT COUNT(*) FROM pipeline_errors WHERE occurred_at::date BETWEEN ? AND ?", Long.class, Date.valueOf(from), Date.valueOf(to));
        totals.put("pipeline_errors", pipelineErrors == null ? 0 : pipelineErrors);
        totals.put("from", from.toString());
        totals.put("to", to.toString());
        totals.put("timezone", "UTC");
        return totals;
    }

    public List<Map<String, Object>> dailyActivity(LocalDate from, LocalDate to) {
        return jdbc.queryForList("""
            SELECT metric_date::text AS metric_date, new_users, login_successes, discussions_created, discussions_updated, discussions_deleted,
                   comments_created, comments_updated, comments_deleted, votes_cast, reports_submitted, moderation_actions, updated_at
            FROM daily_activity_metrics WHERE metric_date BETWEEN ? AND ? ORDER BY metric_date ASC
            """, Date.valueOf(from), Date.valueOf(to));
    }

    public List<Map<String, Object>> moderationDaily(LocalDate from, LocalDate to) {
        return jdbc.queryForList("""
            SELECT metric_date::text AS metric_date, reports_submitted, reports_resolved, reports_dismissed, hide_actions, unhide_actions, moderation_actions_total, updated_at
            FROM moderation_metrics WHERE metric_date BETWEEN ? AND ? ORDER BY metric_date ASC
            """, Date.valueOf(from), Date.valueOf(to));
    }

    public List<Map<String, Object>> pipelineErrors(int limit, int offset) {
        return jdbc.queryForList("""
            SELECT id, occurred_at, stage, event_id::text AS event_id, event_type, source_topic, source_partition, source_offset, trace_id, error_code, error_message
            FROM pipeline_errors ORDER BY occurred_at DESC LIMIT ? OFFSET ?
            """, limit, offset);
    }

    public long countPipelineErrors() {
        Long n = jdbc.queryForObject("SELECT COUNT(*) FROM pipeline_errors", Long.class);
        return n == null ? 0 : n;
    }

    public List<Map<String, Object>> logs(String level, String service, int limit, int offset) {
        StringBuilder sql = new StringBuilder("""
            SELECT log_id::text AS log_id, logged_at, level, service, environment, trace_id, request_id, message, fields
            FROM application_logs WHERE 1=1
            """);
        java.util.ArrayList<Object> args = new java.util.ArrayList<>();
        if (level != null && !level.isBlank()) { sql.append(" AND level = ?"); args.add(level.toUpperCase()); }
        if (service != null && !service.isBlank()) { sql.append(" AND service = ?"); args.add(service); }
        sql.append(" ORDER BY logged_at DESC LIMIT ? OFFSET ?");
        args.add(limit); args.add(offset);
        return jdbc.queryForList(sql.toString(), args.toArray());
    }

    public long countLogs(String level, String service) {
        StringBuilder sql = new StringBuilder("SELECT COUNT(*) FROM application_logs WHERE 1=1");
        java.util.ArrayList<Object> args = new java.util.ArrayList<>();
        if (level != null && !level.isBlank()) { sql.append(" AND level = ?"); args.add(level.toUpperCase()); }
        if (service != null && !service.isBlank()) { sql.append(" AND service = ?"); args.add(service); }
        Long n = jdbc.queryForObject(sql.toString(), Long.class, args.toArray());
        return n == null ? 0 : n;
    }
}
