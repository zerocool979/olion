#!/usr/bin/env python3
"""Fail CI when the Testcontainers integration suite was skipped.

The Maven build itself succeeds when Docker is unavailable because the suite
uses @Testcontainers(disabledWithoutDocker = true). This guard makes a skipped
run a CI failure instead of a false green build.
"""

import sys
import xml.etree.ElementTree as ET

EXPECTED_TESTS = 4


def main() -> int:
    if len(sys.argv) != 2:
        print("usage: assert_testcontainers_ran.py <surefire-report.xml>", file=sys.stderr)
        return 2

    root = ET.parse(sys.argv[1]).getroot()
    tests = int(root.get("tests", "0"))
    skipped = int(root.get("skipped", "0"))
    failures = int(root.get("failures", "0"))
    errors = int(root.get("errors", "0"))
    print(
        f"integration tests={tests} skipped={skipped} "
        f"failures={failures} errors={errors}"
    )
    if tests != EXPECTED_TESTS or skipped != 0 or failures != 0 or errors != 0:
        print("Testcontainers integration test did not execute cleanly", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
