"""Check that every config key read by Go has an .env.example entry.

Usage:
    python tests/contracts/check_env.py [repository_root]
"""

from __future__ import annotations

import re
import sys
from pathlib import Path


def main() -> int:
    root = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else Path(__file__).resolve().parents[2]

    config_paths = list((root / "services").rglob("config.go"))
    config_paths.append(root / "pkg" / "config" / "config.go")
    keys: set[str] = set()
    for path in config_paths:
        keys.update(
            re.findall(r'config\.(?:String|Int|Bool|Duration|List|Required)\("([A-Z0-9_]+)"', path.read_text(encoding="utf-8"))
        )

    shared_config = (root / "pkg" / "config" / "config.go").read_text(encoding="utf-8")
    keys.update(re.findall(r'(?:LookupEnv|Getenv)\("([A-Z0-9_]+)"', shared_config))

    example: dict[str, str] = {}
    for line in (root / ".env.example").read_text(encoding="utf-8").splitlines():
        match = re.match(r"^([A-Z0-9_]+)=", line)
        if match:
            example[match.group(1)] = line.split("=", 1)[1]

    # Injected by docker-compose/Dockerfile or read through a shared helper.
    compose_only = {
        "POSTGRES_DB", "POSTGRES_USER", "POSTGRES_PASSWORD", "HEALTHCHECK_URL",
        "AUTH_DB_PASSWORD", "DISCUSSION_DB_PASSWORD", "MODERATION_DB_PASSWORD",
        "OUTBOX_DB_PASSWORD", "GATEWAY_PORT", "APP_ENV", "ENVIRONMENT",
        "JWT_PRIVATE_KEY_PEM", "JWT_PRIVATE_KEY_FILE", "ACTOR_REF_SECRET",
        "ACTOR_REF_SECRET_FILE",
        # Analytics processor/API environment is consumed by Java services,
        # not by Go config readers scanned above.
        "ANALYTICS_POSTGRES_DB", "ANALYTICS_POSTGRES_USER", "ANALYTICS_POSTGRES_PASSWORD",
        "ANALYTICS_WRITER_DB_PASSWORD", "ANALYTICS_READER_DB_PASSWORD", "ANALYTICS_DATABASE_URL",
        "ANALYTICS_DB_USER", "ANALYTICS_DB_PASSWORD", "ANALYTICS_API_DB_USER",
        "ANALYTICS_API_DB_PASSWORD", "ANALYTICS_CONSUMER_GROUP", "ANALYTICS_HTTP_PORT",
    }

    missing = sorted(key for key in keys if key not in example)
    unclassified = sorted(key for key in example if key not in keys and key not in compose_only)

    print(f"config keys found: {len(keys)}")
    print(f".env.example keys: {len(example)}")
    print("MISSING IN .env.example:", missing or "none")
    print("UNCLASSIFIED EXTRA:", unclassified or "none")

    if missing or unclassified:
        return 1
    print("\nENV EXAMPLE SYNC PASSED")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
