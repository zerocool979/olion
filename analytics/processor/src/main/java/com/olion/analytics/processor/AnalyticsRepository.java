package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Repository;

import java.sql.Timestamp;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.UUID;

@Repository
public class AnalyticsRepository {
    private final JdbcTemplate jdbc;
    private final ObjectMapper mapper;

    public AnalyticsRepository(JdbcTemplate jdbc, ObjectMapper mapper) {
        this.jdbc = jdbc;
        this.mapper = mapper;
    }

    /** @return true if inserted, false if duplicate event_id */
    public boolean insertRawEvent(EventEnvelope e) {
        String sql = """
            INSERT INTO raw_events (event_id,event_type,schema_version,occurred_at,producer,aggregate_type,aggregate_id,actor_ref,trace_id,payload,raw_envelope)
            VALUES (?::uuid,?,?,?,?,?,?,?,?::uuid,?::jsonb,?::jsonb)
            ON CONFLICT (event_id) DO NOTHING
            """;
        // trace_id in DB is TEXT in our schema? I defined as TEXT NULL; envelope says 32 hex. Keep TEXT.
        String sqlText = """
            INSERT INTO raw_events (event_id,event_type,schema_version,occurred_at,producer,aggregate_type,aggregate_id,actor_ref,trace_id,payload,raw_envelope)
            VALUES (?::uuid,?,?,?,?,?,?,?,?,?::jsonb,?::jsonb)
            ON CONFLICT (event_id) DO NOTHING
            """;
        int rows = jdbc.update(sqlText,
                e.eventId().toString(), e.eventType(), e.schemaVersion(), Timestamp.from(e.occurredAt()),
                e.producer(), e.aggregateType(), e.aggregateId(), e.actorRef(), e.traceId(),
                toJson(e.payload()), toJson(e.raw()));
        return rows > 0;
    }

    public void insertProcessedEvent(EventEnvelope e) {
        String sql = """
            INSERT INTO processed_events (event_id,event_type,schema_version,event_date,occurred_at,producer,aggregate_type,aggregate_id,actor_ref,trace_id,payload,valid)
            VALUES (?::uuid,?,?,?, ?,?,?,?,?,?,?::jsonb,TRUE)
            ON CONFLICT (event_id) DO NOTHING
            """;
        var date = e.occurredAt().atZone(ZoneOffset.UTC).toLocalDate();
        jdbc.update(sql, e.eventId().toString(), e.eventType(), e.schemaVersion(), date, Timestamp.from(e.occurredAt()),
                e.producer(), e.aggregateType(), e.aggregateId(), e.actorRef(), e.traceId(), toJson(e.payload()));
    }

    public void applyDailyMetrics(EventEnvelope e) {
        var date = e.occurredAt().atZone(ZoneOffset.UTC).toLocalDate();
        jdbc.update("""
            INSERT INTO daily_activity_metrics (metric_date) VALUES (?) ON CONFLICT (metric_date) DO NOTHING
            """, date);
        String col = switch (e.eventType()) {
            case "user.registered" -> "new_users";
            case "user.login_succeeded" -> "login_successes";
            case "discussion.created" -> "discussions_created";
            case "discussion.updated" -> "discussions_updated";
            case "discussion.deleted" -> "discussions_deleted";
            case "comment.created" -> "comments_created";
            case "comment.updated" -> "comments_updated";
            case "comment.deleted" -> "comments_deleted";
            case "vote.cast" -> "votes_cast";
            case "report.submitted" -> "reports_submitted";
            case "moderation.action_recorded" -> "moderation_actions";
            default -> null;
        };
        if (col == null) return;
        jdbc.update("UPDATE daily_activity_metrics SET " + col + " = " + col + " + 1, updated_at = NOW() WHERE metric_date = ?", date);

        if ("report.submitted".equals(e.eventType()) || "moderation.action_recorded".equals(e.eventType())) {
            applyModerationMetrics(e, date);
        }
    }

    private void applyModerationMetrics(EventEnvelope e, java.time.LocalDate date) {
        jdbc.update("INSERT INTO moderation_metrics (metric_date) VALUES (?) ON CONFLICT (metric_date) DO NOTHING", date);
        if ("report.submitted".equals(e.eventType())) {
            jdbc.update("UPDATE moderation_metrics SET reports_submitted = reports_submitted + 1, updated_at = NOW() WHERE metric_date = ?", date);
            return;
        }
        String action = e.payload().path("action_type").asText("");
        String col = switch (action) {
            case "HIDE" -> "hide_actions";
            case "UNHIDE" -> "unhide_actions";
            case "RESOLVE_REPORT" -> "reports_resolved";
            case "DISMISS_REPORT" -> "reports_dismissed";
            default -> null;
        };
        jdbc.update("UPDATE moderation_metrics SET moderation_actions_total = moderation_actions_total + 1, updated_at = NOW() WHERE metric_date = ?", date);
        if (col != null) {
            jdbc.update("UPDATE moderation_metrics SET " + col + " = " + col + " + 1, updated_at = NOW() WHERE metric_date = ?", date);
        }
    }

    public void insertPipelineError(Instant occurredAt, String stage, UUID eventId, String eventType, String topic, Integer partition, Long offset, String traceId, String code, String message, JsonNode preview) {
        jdbc.update("""
            INSERT INTO pipeline_errors (occurred_at,stage,event_id,event_type,source_topic,source_partition,source_offset,trace_id,error_code,error_message,payload_preview)
            VALUES (?,?,?,?,?,?,?,?,?,?,?::jsonb)
            """, Timestamp.from(occurredAt), stage, eventId, eventType, topic, partition, offset, traceId, code, truncate(message, 2000), preview == null ? null : toJson(preview));
    }

    public void insertApplicationLog(UUID logId, Instant loggedAt, String level, String service, String environment, String traceId, String requestId, String message, JsonNode fields) {
        jdbc.update("""
            INSERT INTO application_logs (log_id,logged_at,level,service,environment,trace_id,request_id,message,fields)
            VALUES (?::uuid,?,?,?,?,?,?,?,?::jsonb)
            ON CONFLICT (log_id) DO NOTHING
            """, logId.toString(), Timestamp.from(loggedAt), level, service, environment, traceId, requestId, truncate(message, 2048), toJson(fields == null ? mapper.createObjectNode() : fields));
    }

    /**
     * Menulis audit trail. Tabel berada di schema {@code analytics} dan
     * bersifat append-only; replay event yang sama tidak menambah baris karena
     * audit_id deterministik dan ON CONFLICT DO NOTHING.
     */
    public int insertAuditTrail(UUID auditId, Instant occurredAt, String actorRef, String sourceService,
                                String sourceIpOrOrigin, String action, String targetType, String targetId,
                                JsonNode beforeState, JsonNode afterState, String result,
                                String traceId, String requestId) {
        return jdbc.update("""
            INSERT INTO analytics.audit_trail
              (audit_id,occurred_at,actor_ref,source_service,source_ip_or_origin,action,target_type,target_id,
               before_state,after_state,result,trace_id,request_id)
            VALUES (?::uuid,?,?,?,?,?,?,?,?::jsonb,?::jsonb,?,?,?)
            ON CONFLICT (audit_id) DO NOTHING
            """, auditId.toString(), Timestamp.from(occurredAt), actorRef, sourceService, sourceIpOrOrigin,
                action, targetType, targetId,
                beforeState == null ? null : toJson(beforeState),
                afterState == null ? null : toJson(afterState),
                result, traceId, requestId);
    }

    private String toJson(JsonNode node) {
        try { return mapper.writeValueAsString(node); } catch (Exception e) { return "{}"; }
    }

    private static String truncate(String s, int max) {
        if (s == null) return "";
        return s.length() <= max ? s : s.substring(0, max);
    }
}
