package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import org.apache.kafka.clients.consumer.ConsumerConfig;
import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.apache.kafka.clients.consumer.ConsumerRecords;
import org.apache.kafka.clients.consumer.KafkaConsumer;
import org.apache.kafka.common.serialization.StringDeserializer;
import org.junit.jupiter.api.*;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.kafka.core.KafkaTemplate;
import org.springframework.test.context.DynamicPropertyRegistry;
import org.springframework.test.context.DynamicPropertySource;
import org.testcontainers.containers.KafkaContainer;
import org.testcontainers.containers.PostgreSQLContainer;
import org.testcontainers.junit.jupiter.Container;
import org.testcontainers.junit.jupiter.Testcontainers;
import org.testcontainers.utility.DockerImageName;

import java.time.Duration;
import java.time.Instant;
import java.util.*;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.awaitility.Awaitility.await;

@Testcontainers(disabledWithoutDocker = true)
@SpringBootTest
@TestMethodOrder(MethodOrderer.OrderAnnotation.class)
class AnalyticsPipelineIntegrationTest {

    @Container
    static final PostgreSQLContainer<?> postgres = new PostgreSQLContainer<>(DockerImageName.parse("postgres:16-alpine"))
            .withDatabaseName("olion_analytics")
            .withUsername("analytics_writer")
            .withPassword("testpass");

    @Container
    static final KafkaContainer kafka = new KafkaContainer(DockerImageName.parse("confluentinc/cp-kafka:7.6.1"));

    @DynamicPropertySource
    static void props(DynamicPropertyRegistry r) {
        r.add("spring.datasource.url", postgres::getJdbcUrl);
        r.add("spring.datasource.username", postgres::getUsername);
        r.add("spring.datasource.password", postgres::getPassword);
        r.add("spring.kafka.bootstrap-servers", kafka::getBootstrapServers);
        r.add("spring.kafka.consumer.auto-offset-reset", () -> "earliest");
        r.add("olion.kafka.domain-topic", () -> "olion.domain.events.v1");
        r.add("olion.kafka.domain-dlq-topic", () -> "olion.domain.events.dlq.v1");
        r.add("olion.kafka.log-topic", () -> "olion.system.logs.v1");
        r.add("olion.kafka.log-dlq-topic", () -> "olion.system.logs.dlq.v1");
    }

    @Autowired KafkaTemplate<String, String> kafkaTemplate;
    @Autowired JdbcTemplate jdbc;
    @Autowired ObjectMapper mapper;

    @BeforeEach
    void applySchema() {
        jdbc.execute("CREATE EXTENSION IF NOT EXISTS pgcrypto");
        jdbc.execute("""
            CREATE TABLE IF NOT EXISTS raw_events (
                event_id UUID PRIMARY KEY, event_type TEXT NOT NULL, schema_version INTEGER NOT NULL,
                occurred_at TIMESTAMPTZ NOT NULL, received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
                producer TEXT NOT NULL, aggregate_type TEXT NOT NULL, aggregate_id TEXT NOT NULL,
                actor_ref TEXT NULL, trace_id TEXT NULL, payload JSONB NOT NULL, raw_envelope JSONB NOT NULL)
            """);
        jdbc.execute("""
            CREATE TABLE IF NOT EXISTS processed_events (
                event_id UUID PRIMARY KEY REFERENCES raw_events(event_id) ON DELETE CASCADE,
                event_type TEXT NOT NULL, schema_version INTEGER NOT NULL, event_date DATE NOT NULL,
                occurred_at TIMESTAMPTZ NOT NULL, processed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
                producer TEXT NOT NULL, aggregate_type TEXT NOT NULL, aggregate_id TEXT NOT NULL,
                actor_ref TEXT NULL, trace_id TEXT NULL, payload JSONB NOT NULL, valid BOOLEAN NOT NULL DEFAULT TRUE)
            """);
        jdbc.execute("""
            CREATE TABLE IF NOT EXISTS daily_activity_metrics (
                metric_date DATE PRIMARY KEY, new_users INTEGER NOT NULL DEFAULT 0, login_successes INTEGER NOT NULL DEFAULT 0,
                discussions_created INTEGER NOT NULL DEFAULT 0, discussions_updated INTEGER NOT NULL DEFAULT 0,
                discussions_deleted INTEGER NOT NULL DEFAULT 0, comments_created INTEGER NOT NULL DEFAULT 0,
                comments_updated INTEGER NOT NULL DEFAULT 0, comments_deleted INTEGER NOT NULL DEFAULT 0,
                votes_cast INTEGER NOT NULL DEFAULT 0, reports_submitted INTEGER NOT NULL DEFAULT 0,
                moderation_actions INTEGER NOT NULL DEFAULT 0, updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW())
            """);
        jdbc.execute("""
            CREATE TABLE IF NOT EXISTS moderation_metrics (
                metric_date DATE PRIMARY KEY, reports_submitted INTEGER NOT NULL DEFAULT 0, reports_resolved INTEGER NOT NULL DEFAULT 0,
                reports_dismissed INTEGER NOT NULL DEFAULT 0, hide_actions INTEGER NOT NULL DEFAULT 0, unhide_actions INTEGER NOT NULL DEFAULT 0,
                moderation_actions_total INTEGER NOT NULL DEFAULT 0, updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW())
            """);
        jdbc.execute("""
            CREATE TABLE IF NOT EXISTS pipeline_errors (
                id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
                stage TEXT NOT NULL, event_id UUID NULL, event_type TEXT NULL, source_topic TEXT NULL,
                source_partition INTEGER NULL, source_offset BIGINT NULL, trace_id TEXT NULL,
                error_code TEXT NOT NULL, error_message TEXT NOT NULL, payload_preview JSONB NULL)
            """);
        jdbc.execute("""
            CREATE TABLE IF NOT EXISTS application_logs (
                log_id UUID PRIMARY KEY, logged_at TIMESTAMPTZ NOT NULL, received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
                level TEXT NOT NULL, service TEXT NOT NULL, environment TEXT NOT NULL DEFAULT 'development',
                trace_id TEXT NULL, request_id TEXT NULL, message TEXT NOT NULL, fields JSONB NOT NULL DEFAULT '{}'::jsonb)
            """);
        jdbc.execute("CREATE SCHEMA IF NOT EXISTS analytics");
        jdbc.execute("""
            CREATE TABLE IF NOT EXISTS analytics.audit_trail (
                audit_id UUID PRIMARY KEY,
                occurred_at TIMESTAMPTZ NOT NULL,
                actor_ref TEXT NULL,
                source_service TEXT NOT NULL,
                source_ip_or_origin TEXT NOT NULL,
                action TEXT NOT NULL,
                target_type TEXT NOT NULL,
                target_id TEXT NOT NULL,
                before_state JSONB NULL,
                after_state JSONB NULL,
                result TEXT NOT NULL CHECK (result IN ('SUCCESS','FAILED','DENIED')),
                trace_id TEXT NULL,
                request_id TEXT NULL,
                recorded_at TIMESTAMPTZ NOT NULL DEFAULT NOW())
            """);
        jdbc.execute("""
            CREATE OR REPLACE FUNCTION analytics.reject_audit_trail_mutation()
            RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                RAISE EXCEPTION 'analytics.audit_trail bersifat append-only: % tidak diizinkan', TG_OP
                    USING ERRCODE = 'insufficient_privilege';
            END;
            $$""");
        jdbc.execute("DROP TRIGGER IF EXISTS trg_audit_trail_no_update_delete ON analytics.audit_trail");
        jdbc.execute("""
            CREATE TRIGGER trg_audit_trail_no_update_delete
            BEFORE UPDATE OR DELETE ON analytics.audit_trail
            FOR EACH ROW EXECUTE FUNCTION analytics.reject_audit_trail_mutation()
            """);
    }

    @Test
    @Order(1)
    void validEventIsProcessedAndAggregated() throws Exception {
        String eventId = UUID.randomUUID().toString();
        String aggId = UUID.randomUUID().toString();
        kafkaTemplate.send("olion.domain.events.v1", aggId, validDiscussionCreated(eventId, aggId)).get();

        await().atMost(Duration.ofSeconds(30)).untilAsserted(() -> {
            Integer count = jdbc.queryForObject("SELECT COUNT(*) FROM processed_events WHERE event_id=?::uuid", Integer.class, eventId);
            assertThat(count).isEqualTo(1);
        });
        Integer discussionsOnDate = jdbc.queryForObject("SELECT discussions_created FROM daily_activity_metrics WHERE metric_date=DATE '2026-12-02'", Integer.class);
        assertThat(discussionsOnDate).isNotNull();
        assertThat(discussionsOnDate).isGreaterThanOrEqualTo(1);

        // Audit trail ditulis dalam transaksi yang sama dengan raw_events.
        Map<String, Object> audit = jdbc.queryForMap("""
            SELECT action, actor_ref, source_service, target_type, target_id, before_state, after_state, result, trace_id
            FROM analytics.audit_trail WHERE action='DISCUSSION_CREATED' AND target_id=?
            """, aggId);
        assertThat(audit.get("action")).isEqualTo("DISCUSSION_CREATED");
        assertThat(audit.get("source_service")).isEqualTo("discussion-service");
        assertThat(audit.get("target_type")).isEqualTo("discussion");
        assertThat(audit.get("before_state")).isNull();
        assertThat(audit.get("after_state")).isNotNull();
        assertThat(audit.get("result")).isEqualTo("SUCCESS");
        assertThat(audit.get("trace_id")).isEqualTo("367d0a1ed4e9e7b42f5748fab88b802d");
    }

    @Test
    @Order(2)
    void invalidEventGoesToPipelineErrorAndDlq() throws Exception {
        long before = count("pipeline_errors");
        kafkaTemplate.send("olion.domain.events.v1", "k1", "not-a-json-event").get();

        await().atMost(Duration.ofSeconds(30)).untilAsserted(() -> {
            long after = count("pipeline_errors");
            assertThat(after).isGreaterThan(before);
        });
        String stage = jdbc.queryForObject("SELECT stage FROM pipeline_errors ORDER BY id DESC LIMIT 1", String.class);
        assertThat(stage).isEqualTo("PARSE");

        List<String> dlqMessages = drainTopic("olion.domain.events.dlq.v1", Duration.ofSeconds(10));
        assertThat(dlqMessages).anyMatch(m -> m.contains("PARSE_ERROR") || m.contains("PARSE"));
    }

    @Test
    @Order(3)
    void duplicateEventIdIsIdempotentNoDoubleCount() throws Exception {
        String eventId = UUID.randomUUID().toString();
        String aggId = UUID.randomUUID().toString();
        String payload = validDiscussionCreated(eventId, aggId);
        kafkaTemplate.send("olion.domain.events.v1", aggId, payload).get();
        await().atMost(Duration.ofSeconds(30)).untilAsserted(() ->
                assertThat(countWhere("processed_events", "event_id=?::uuid", eventId)).isEqualTo(1L));

        long metricBefore = metricOn("2026-12-02", "discussions_created");
        kafkaTemplate.send("olion.domain.events.v1", aggId, payload).get();
        // wait a bit and ensure no double count
        Thread.sleep(3000);
        await().atMost(Duration.ofSeconds(10)).untilAsserted(() ->
                assertThat(countWhere("processed_events", "event_id=?::uuid", eventId)).isEqualTo(1L));
        long metricAfter = metricOn("2026-12-02", "discussions_created");
        assertThat(metricAfter).isEqualTo(metricBefore);
    }

    @Test
    @Order(4)
    void schemaInvalidEventGoesToDlqAndPipelineError() throws Exception {
        String eventId = UUID.randomUUID().toString();
        String aggId = UUID.randomUUID().toString();
        ObjectNode event = (ObjectNode) mapper.readTree(validDiscussionCreated(eventId, aggId));
        ((ObjectNode) event.get("payload")).remove("title_length");
        long before = count("pipeline_errors");
        kafkaTemplate.send("olion.domain.events.v1", aggId, mapper.writeValueAsString(event)).get();

        await().atMost(Duration.ofSeconds(30)).untilAsserted(() ->
                assertThat(count("pipeline_errors")).isGreaterThan(before));
        String code = jdbc.queryForObject("SELECT error_code FROM pipeline_errors ORDER BY id DESC LIMIT 1", String.class);
        assertThat(code).isEqualTo("SCHEMA_INVALID");
    }

    @Test
    @Order(5)
    void auditTrailRejectsUpdateAndDeleteAtDatabaseLevel() {
        UUID auditId = UUID.randomUUID();
        jdbc.update("""
            INSERT INTO analytics.audit_trail
              (audit_id,occurred_at,actor_ref,source_service,source_ip_or_origin,action,target_type,target_id,
               before_state,after_state,result,trace_id)
            VALUES (?::uuid,NOW(),'act_ug4h2q5gztgedyqk6vqo7z6tpy','discussion-service','kafka://test',
                    'DISCUSSION_DELETED','discussion','agg-1','{"v":1}'::jsonb,NULL,'SUCCESS','367d0a1ed4e9e7b42f5748fab88b802d')
            """, auditId.toString());

        assertThatThrownBy(() -> jdbc.update("UPDATE analytics.audit_trail SET result='FAILED' WHERE audit_id=?::uuid", auditId.toString()))
                .isInstanceOf(org.springframework.dao.DataAccessException.class)
                .hasStackTraceContaining("append-only");
        assertThatThrownBy(() -> jdbc.update("DELETE FROM analytics.audit_trail WHERE audit_id=?::uuid", auditId.toString()))
                .isInstanceOf(org.springframework.dao.DataAccessException.class)
                .hasStackTraceContaining("append-only");

        Integer stillThere = jdbc.queryForObject(
                "SELECT COUNT(*) FROM analytics.audit_trail WHERE audit_id=?::uuid AND result='SUCCESS'",
                Integer.class, auditId.toString());
        assertThat(stillThere).isEqualTo(1);
    }

    private long count(String table) {
        Long v = jdbc.queryForObject("SELECT COUNT(*) FROM " + table, Long.class);
        return v == null ? 0 : v;
    }

    private long countWhere(String table, String where, String arg) {
        Long v = jdbc.queryForObject("SELECT COUNT(*) FROM " + table + " WHERE " + where, Long.class, arg);
        return v == null ? 0 : v;
    }

    private long metricOn(String date, String col) {
        Long v = jdbc.queryForObject("SELECT " + col + " FROM daily_activity_metrics WHERE metric_date=DATE '" + date + "'", Long.class);
        return v == null ? 0 : v;
    }

    private String validDiscussionCreated(String eventId, String aggId) throws Exception {
        ObjectNode root = mapper.createObjectNode();
        root.put("event_id", eventId);
        root.put("event_type", "discussion.created");
        root.put("schema_version", 1);
        root.put("occurred_at", "2026-12-02T00:59:32.779Z");
        root.put("producer", "discussion-service");
        root.put("aggregate_type", "discussion");
        root.put("aggregate_id", aggId);
        root.put("actor_ref", "act_ug4h2q5gztgedyqk6vqo7z6tpy");
        root.put("trace_id", "367d0a1ed4e9e7b42f5748fab88b802d");
        ObjectNode payload = root.putObject("payload");
        payload.put("discussion_id", aggId);
        payload.put("pseudonym_id", "01a23442-45ce-75bd-86f3-0996bbeb7127");
        payload.put("category_id", "0192f1a4-1111-7a00-8b00-000000000005");
        payload.put("category_slug", "budaya");
        payload.put("mode", "INFORMATIF");
        payload.put("discipline", "BEBAS");
        payload.put("title_length", 20);
        payload.put("content_length", 28);
        return mapper.writeValueAsString(root);
    }

    private List<String> drainTopic(String topic, Duration timeout) {
        Properties props = new Properties();
        props.put(ConsumerConfig.BOOTSTRAP_SERVERS_CONFIG, kafka.getBootstrapServers());
        props.put(ConsumerConfig.GROUP_ID_CONFIG, "test-drain-" + UUID.randomUUID());
        props.put(ConsumerConfig.AUTO_OFFSET_RESET_CONFIG, "earliest");
        props.put(ConsumerConfig.KEY_DESERIALIZER_CLASS_CONFIG, StringDeserializer.class.getName());
        props.put(ConsumerConfig.VALUE_DESERIALIZER_CLASS_CONFIG, StringDeserializer.class.getName());
        List<String> out = new ArrayList<>();
        try (KafkaConsumer<String, String> consumer = new KafkaConsumer<>(props)) {
            consumer.subscribe(List.of(topic));
            long end = System.currentTimeMillis() + timeout.toMillis();
            while (System.currentTimeMillis() < end) {
                ConsumerRecords<String, String> records = consumer.poll(Duration.ofMillis(500));
                for (ConsumerRecord<String, String> r : records) out.add(r.value());
            }
        }
        return out;
    }
}
