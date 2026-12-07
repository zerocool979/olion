package com.olion.analytics.api;

import ch.qos.logback.classic.spi.ILoggingEvent;
import ch.qos.logback.classic.spi.IThrowableProxy;
import ch.qos.logback.classic.spi.StackTraceElementProxy;
import ch.qos.logback.core.encoder.EncoderBase;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;

import java.nio.charset.StandardCharsets;

/**
 * Encoder log JSON minimal tanpa dependensi tambahan. Setiap baris memuat
 * trace_id/request_id dari MDC sehingga log container dapat dikorelasikan
 * dengan respons HTTP dan tabel application_logs.
 */
public class JsonLogEncoder extends EncoderBase<ILoggingEvent> {
    private static final ObjectMapper MAPPER = new ObjectMapper();
    private String service = "analytics";

    /** Diisi dari {@code <service>...</service>} pada logback-spring.xml. */
    public void setService(String service) {
        this.service = service;
    }

    @Override
    public byte[] encode(ILoggingEvent event) {
        ObjectNode node = MAPPER.createObjectNode();
        node.put("timestamp", event.getInstant().toString());
        node.put("level", event.getLevel().toString());
        node.put("logger", event.getLoggerName());
        node.put("thread", event.getThreadName());
        node.put("message", event.getFormattedMessage());
        node.put("service", service);
        putIfPresent(node, "trace_id", event.getMDCPropertyMap().get("trace_id"));
        putIfPresent(node, "request_id", event.getMDCPropertyMap().get("request_id"));
        IThrowableProxy throwable = event.getThrowableProxy();
        if (throwable != null) {
            node.put("exception", throwable.getClassName() + ": " + throwable.getMessage());
            node.put("stacktrace", stackTrace(throwable));
        }
        try {
            return (MAPPER.writeValueAsString(node) + "\n").getBytes(StandardCharsets.UTF_8);
        } catch (JsonProcessingException e) {
            return ("{\"level\":\"ERROR\",\"message\":\"log encode failed\"}\n").getBytes(StandardCharsets.UTF_8);
        }
    }

    @Override
    public byte[] headerBytes() {
        return null;
    }

    @Override
    public byte[] footerBytes() {
        return null;
    }

    private static void putIfPresent(ObjectNode node, String key, String value) {
        if (value != null && !value.isBlank()) {
            node.put(key, value);
        }
    }

    private static String stackTrace(IThrowableProxy throwable) {
        StringBuilder sb = new StringBuilder();
        for (StackTraceElementProxy element : throwable.getStackTraceElementProxyArray()) {
            sb.append(element.getSTEAsString()).append('\n');
        }
        return sb.toString();
    }
}
