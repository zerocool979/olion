"""Train and score IsolationForest anomaly model on actor_behavior_features (batch CLI)."""
from __future__ import annotations
import argparse, json, os, sys
from pathlib import Path
import pandas as pd
from sklearn.ensemble import IsolationForest

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "src"))
if ROOT not in sys.path:
    sys.path.insert(0, ROOT)
from lakehouse import local_part_dir, validate_pipeline_date

FEATURE_COLS = ["total_events","distinct_event_types","discussions_created","comments_created","votes_cast","reports_submitted","moderation_actions","logins"]


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--dt", default=os.getenv("PIPELINE_DATE", "2026-12-05"))
    p.add_argument("--contamination", type=float, default=0.2)
    args = p.parse_args()
    dt = validate_pipeline_date(args.dt)
    feat_path = local_part_dir("gold", "actor_behavior_features", dt) / "part-000.parquet"
    if not feat_path.exists():
        raise SystemExit(f"missing features: {feat_path}")
    df = pd.read_parquet(feat_path)
    for c in FEATURE_COLS:
        if c not in df.columns:
            df[c] = 0
    X = df[FEATURE_COLS].fillna(0).astype(float)
    model = IsolationForest(n_estimators=200, contamination=args.contamination, random_state=42)
    model.fit(X)
    df["anomaly_score"] = (-model.score_samples(X)).round(6)
    df["is_anomaly"] = (model.predict(X) == -1).astype(int)
    out_dir = local_part_dir("gold", "ml_actor_anomaly_scores", dt)
    out_dir.mkdir(parents=True, exist_ok=True)
    out = out_dir / "part-000.parquet"
    df.to_parquet(out, index=False)
    manifest = {"dt": dt, "rows": int(len(df)), "anomalies": int(df["is_anomaly"].sum()), "output": str(out), "feature_cols": FEATURE_COLS}
    (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    print("ML_RESULT=")
    print(json.dumps(manifest, indent=2))

if __name__ == "__main__":
    main()
