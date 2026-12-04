package com.olion.analytics.processor;

import org.apache.kafka.clients.consumer.ConsumerRecord;
import org.junit.jupiter.api.Test;
import org.springframework.kafka.support.Acknowledgment;

import java.time.Duration;

import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

class DomainEventConsumerTest {

    private final EventProcessingService service = mock(EventProcessingService.class);
    private final DlqPublisher dlq = mock(DlqPublisher.class);
    private final Acknowledgment ack = mock(Acknowledgment.class);
    private final DomainEventConsumer consumer =
            new DomainEventConsumer(service, dlq, "olion.domain.events.v1");

    private static ConsumerRecord<String, String> record(String value) {
        return new ConsumerRecord<>("olion.domain.events.v1", 2, 17L, "key", value);
    }

    @Test
    void dbOutageRequeuesRecordInsteadOfAcking() {
        ConsumerRecord<String, String> rec = record("{\"event_id\":\"bad\"}");
        when(service.process(anyString(), anyString(), anyInt(), anyLong()))
                .thenThrow(new RuntimeException("db down"));
        doThrow(new RuntimeException("db down")).when(service)
                .recordLoadFailure(isNull(), anyString(), anyInt(), anyLong(), any(Exception.class));

        consumer.onMessage(rec, ack);

        verify(service).recordLoadFailure(isNull(), eq("olion.domain.events.v1"), eq(2), eq(17L), any(Exception.class));
        verify(ack).nack(Duration.ofSeconds(2));
        verify(ack, never()).acknowledge();
    }

    @Test
    void loadFailureIsRecordedAndAckedWhenDbIsAvailable() {
        ConsumerRecord<String, String> rec = record("{\"event_id\":\"bad\"}");
        when(service.process(anyString(), anyString(), anyInt(), anyLong()))
                .thenThrow(new RuntimeException("boom"));

        consumer.onMessage(rec, ack);

        verify(service).recordLoadFailure(isNull(), eq("olion.domain.events.v1"), eq(2), eq(17L), any(Exception.class));
        verify(dlq).publishDomainDlq(eq("olion.domain.events.v1"), eq("key"), anyString(),
                eq("LOAD"), eq("LOAD_ERROR"), anyString(), isNull());
        verify(ack).acknowledge();
        verify(ack, never()).nack(any());
    }

    @Test
    void acceptedEventIsAcknowledgedWithoutDlq() {
        ConsumerRecord<String, String> rec = record("{}");
        when(service.process(anyString(), anyString(), anyInt(), anyLong()))
                .thenReturn(new EventProcessingService.ProcessResult(true, false, null, null, null, null));

        consumer.onMessage(rec, ack);

        verify(ack).acknowledge();
        verify(ack, never()).nack(any());
        verifyNoInteractions(dlq);
    }

    @Test
    void rejectedEventGoesToDlqAndIsAcknowledged() {
        ConsumerRecord<String, String> rec = record("{}");
        when(service.process(anyString(), anyString(), anyInt(), anyLong()))
                .thenReturn(new EventProcessingService.ProcessResult(false, false,
                        "PARSE", "PARSE_ERROR", "bad", null));

        consumer.onMessage(rec, ack);

        verify(dlq).publishDomainDlq(eq("olion.domain.events.v1"), eq("key"), eq("{}"),
                eq("PARSE"), eq("PARSE_ERROR"), eq("bad"), isNull());
        verify(ack).acknowledge();
        verify(ack, never()).nack(any());
    }
}
