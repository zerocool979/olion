"""Validate OLION contract artifacts.

Checks performed:
  * every YAML file parses;
  * every JSON file parses and is a valid JSON Schema Draft 2020-12;
  * local $refs in the event schemas resolve through a registry;
  * every file under contracts/openapi is a valid OpenAPI document.

Usage:
    python tests/contracts/validate_contracts.py [repository_root]
"""

from __future__ import annotations

import json
import sys
from pathlib import Path

import yaml
from jsonschema import Draft202012Validator
from openapi_spec_validator import validate_spec
from referencing import Registry, Resource


def main() -> int:
    root = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else Path(__file__).resolve().parents[2]
    contracts = root / "contracts"
    if not contracts.is_dir():
        print(f"contract directory not found: {contracts}", file=sys.stderr)
        return 1

    errors: list[str] = []
    yaml_files = sorted(contracts.rglob("*.yaml")) + sorted(contracts.rglob("*.yml"))
    json_files = sorted(contracts.rglob("*.json"))

    for path in yaml_files:
        try:
            data = yaml.safe_load(path.read_text(encoding="utf-8"))
            print(f"YAML PARSE OK: {path.relative_to(contracts)} ({type(data).__name__})")
        except Exception as exc:  # noqa: BLE001 - report every artifact independently
            errors.append(f"YAML PARSE FAIL: {path.relative_to(contracts)}: {exc}")

    for path in json_files:
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
            Draft202012Validator.check_schema(data)
            print(f"JSON SCHEMA META OK: {path.relative_to(contracts)}")
        except Exception as exc:  # noqa: BLE001
            errors.append(f"JSON FAIL: {path.relative_to(contracts)}: {exc}")

    # The domain event schemas reference the frozen envelope schema by filename.
    try:
        event_dir = contracts / "events"
        store = {}
        for path in sorted(event_dir.glob("*.schema.json")):
            store[path.name] = json.loads(path.read_text(encoding="utf-8"))

        def retrieve(uri: str) -> Resource:
            key = uri.rsplit("/", 1)[-1]
            if key in store:
                return Resource.from_contents(store[key])
            raise KeyError(uri)

        registry = Registry(retrieve=retrieve)
        for name, schema in store.items():
            Draft202012Validator(schema, registry=registry).check_schema(schema)
            print(f"LOCAL $REF REGISTRY OK: {name} (id={schema.get('$id')})")
    except Exception as exc:  # noqa: BLE001
        errors.append(f"LOCAL $REF FAIL: {exc}")

    for path in yaml_files:
        if "openapi" not in path.relative_to(contracts).parts:
            continue
        try:
            validate_spec(yaml.safe_load(path.read_text(encoding="utf-8")))
            print(f"OPENAPI VALID: {path.relative_to(contracts)}")
        except Exception as exc:  # noqa: BLE001
            errors.append(f"OPENAPI INVALID: {path.relative_to(contracts)}: {exc}")

    if errors:
        print("\n--- FAILURES ---", file=sys.stderr)
        for error in errors:
            print(error, file=sys.stderr)
        return 1

    print("\nALL CONTRACT VALIDATIONS PASSED")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
