"""Compare registered HTTP routes with the OpenAPI contracts.

Usage:
    python tests/contracts/check_routes.py [repository_root]
"""

from __future__ import annotations

import re
import sys
from pathlib import Path

import yaml

METHODS = {"GET", "POST", "PUT", "PATCH", "DELETE"}


def main() -> int:
    root = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else Path(__file__).resolve().parents[2]

    gateway = (root / "services" / "gateway" / "gateway.go").read_text(encoding="utf-8")
    gateway_main = (root / "services" / "gateway" / "main.go").read_text(encoding="utf-8")
    registered = {
        (method or "ANY", path)
        for method, path in re.findall(r'add\("(GET|POST|PUT|PATCH|DELETE)? ?([^"]+)"', gateway)
    }
    registered.update(
        re.findall(r'root\.Handle\("(GET|POST|PUT|PATCH|DELETE) ([^"]+)"', gateway_main)
    )

    public_spec = yaml.safe_load(
        (root / "contracts" / "openapi" / "public.v1.yaml").read_text(encoding="utf-8")
    )
    documented = {
        (method.upper(), path)
        for path, item in public_spec["paths"].items()
        for method in item
        if method.lower() in {m.lower() for m in METHODS}
    }

    documented_paths = {path for _, path in documented}
    missing = sorted(
        (method, path)
        for method, path in registered
        if (method, path) not in documented
        and not (method == "ANY" and path in documented_paths)
    )
    extra = sorted(
        (method, path)
        for method, path in documented
        if (method, path) not in registered and ("ANY", path) not in registered
    )

    print(f"registered public routes: {len(registered)}")
    print(f"documented public operations: {len(documented)}")
    print("MISSING FROM SPEC:", missing or "none")
    print("EXTRA IN SPEC:", extra or "none")

    discussion = (root / "services" / "discussion" / "handlers.go").read_text(encoding="utf-8")
    internal_registered = set(
        re.findall(r'mux\.HandleFunc\("(GET|PUT|PATCH|POST|DELETE) (/internal/[^"]+)"', discussion)
    )
    internal_spec = yaml.safe_load(
        (root / "contracts" / "openapi" / "internal.v1.yaml").read_text(encoding="utf-8")
    )
    internal_documented = {
        (method.upper(), path)
        for path, item in internal_spec["paths"].items()
        for method in item
        if method.lower() in {m.lower() for m in METHODS}
    }
    print("INTERNAL REGISTERED:", sorted(internal_registered))
    print("INTERNAL DOCUMENTED:", sorted(internal_documented))
    print("INTERNAL MATCH:", internal_registered == internal_documented)

    if missing or extra or internal_registered != internal_documented:
        return 1
    print("\nROUTE/CONTRACT SYNC PASSED")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
