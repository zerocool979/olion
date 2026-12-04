package com.olion.analytics.processor;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.networknt.schema.JsonSchema;
import com.networknt.schema.JsonSchemaFactory;
import com.networknt.schema.SpecVersion;
import com.networknt.schema.ValidationMessage;
import jakarta.annotation.PostConstruct;
import org.springframework.core.io.ClassPathResource;
import org.springframework.stereotype.Component;

import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;

@Component
public class EventSchemaValidator {
    private final ObjectMapper mapper;
    private JsonSchema envelopeSchema;
    private JsonSchema domainSchema;

    public EventSchemaValidator(ObjectMapper mapper) {
        this.mapper = mapper;
    }

    @PostConstruct
    void init() throws Exception {
        String envelope = read("contracts/events/envelope.schema.json");
        String domain = read("contracts/events/domain-events.schema.json");

        // networknt requires absolute $id URIs; normalize relative ids in-memory.
        envelope = envelope.replace("\"$id\": \"envelope.schema.json\"",
                "\"$id\": \"https://olion.local/contracts/events/envelope.schema.json\"");
        domain = domain.replace("\"$id\": \"domain-events.schema.json\"",
                "\"$id\": \"https://olion.local/contracts/events/domain-events.schema.json\"");

        Map<String, String> schemas = new HashMap<>();
        schemas.put("https://olion.local/contracts/events/envelope.schema.json", envelope);
        schemas.put("https://olion.local/contracts/events/domain-events.schema.json", domain);
        schemas.put("envelope.schema.json", envelope);
        schemas.put("domain-events.schema.json", domain);

        JsonSchemaFactory factory = JsonSchemaFactory.builder(JsonSchemaFactory.getInstance(SpecVersion.VersionFlag.V202012))
                .schemaLoaders(loaders -> loaders.schemas(schemas))
                .build();

        envelopeSchema = factory.getSchema(mapper.readTree(envelope));
        domainSchema = factory.getSchema(mapper.readTree(domain));
    }

    public void validate(JsonNode raw) {
        validateWith(envelopeSchema, raw, "envelope");
        validateWith(domainSchema, raw, "domain");
    }

    private void validateWith(JsonSchema schema, JsonNode raw, String label) {
        Set<ValidationMessage> errors = schema.validate(raw);
        if (!errors.isEmpty()) {
            String msg = errors.stream().limit(5).map(ValidationMessage::getMessage).collect(Collectors.joining("; "));
            throw new IllegalArgumentException("schema " + label + " invalid: " + msg);
        }
    }

    private String read(String path) throws Exception {
        try (InputStream in = new ClassPathResource(path).getInputStream()) {
            return new String(in.readAllBytes(), StandardCharsets.UTF_8);
        }
    }
}
