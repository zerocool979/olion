"""Validation helpers for filesystem partition path components."""

from datetime import date


def validate_pipeline_date(value: str) -> str:
    """Accept only a canonical YYYY-MM-DD date for partition naming."""
    if not isinstance(value, str):
        raise ValueError("pipeline date must be a string in YYYY-MM-DD format")

    try:
        parsed = date.fromisoformat(value)
    except ValueError as exc:
        raise ValueError("pipeline date must be a valid YYYY-MM-DD date") from exc

    if parsed.isoformat() != value:
        raise ValueError("pipeline date must use canonical YYYY-MM-DD format")

    return value
