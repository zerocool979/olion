package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.JsonNode;

import java.nio.charset.StandardCharsets;
import java.util.Locale;
import java.util.Set;
import java.util.UUID;

/**
 * Pemetaan domain event menjadi baris audit trail.
 *
 * <p>Kontrak event tidak selalu membawa pre-image. {@code before_state} hanya
 * diisi bila event memang menyatakan objek yang dihapus; untuk event lain
 * nilainya NULL dan after_state memuat payload event. Nilai ini tidak
 * direkayasa agar audit tetap dapat dipertanggungjawabkan.</p>
 */
public final class AuditTrailMapper {
    private static final Set<String> EXPLICIT_EVENTS = Set.of(
            "user.registered",
            "user.login_succeeded",
            "pseudonym.changed",
            "moderation.action_recorded"
    );

    private AuditTrailMapper() {
    }

    public static boolean isAudited(String eventType) {
        if (eventType == null) {
            return false;
        }
        return EXPLICIT_EVENTS.contains(eventType)
                || eventType.startsWith("discussion.")
                || eventType.startsWith("comment.");
    }

    public static String action(String eventType) {
        return eventType.replace('.', '_').toUpperCase(Locale.ROOT);
    }

    /**
     * audit_id deterministik: replay event yang sama menghasilkan id yang
     * sama sehingga {@code ON CONFLICT (audit_id) DO NOTHING} menjaga
     * idempotensi tanpa bergantung pada urutan pengiriman.
     */
    public static UUID auditId(EventEnvelope envelope) {
        String seed = "olion-audit:" + envelope.eventId() + ":" + action(envelope.eventType());
        return UUID.nameUUIDFromBytes(seed.getBytes(StandardCharsets.UTF_8));
    }

    public static JsonNode beforeState(EventEnvelope envelope) {
        return envelope.eventType().endsWith(".deleted") ? envelope.payload() : null;
    }

    public static JsonNode afterState(EventEnvelope envelope) {
        return envelope.eventType().endsWith(".deleted") ? null : envelope.payload();
    }

    public static String sourceOrigin(String topic) {
        return topic == null || topic.isBlank() ? "kafka://unknown" : "kafka://" + topic;
    }
}
