import os

from lakehouse import query_gold


def main():
    dt = os.getenv("PIPELINE_DATE", "2026-12-05")
    daily, moderation = query_gold(dt)
    print("=== daily_activity_summary ===")
    print(daily.to_string(index=False))
    print()
    print("=== moderation_summary ===")
    print(moderation.to_string(index=False))


if __name__ == "__main__":
    main()
