"""Render OLION UTS Data Engineering architecture diagram (300 DPI)."""
from __future__ import annotations
from pathlib import Path
import matplotlib.pyplot as plt
from matplotlib.patches import FancyBboxPatch

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "diagram_arsitektur_uts_de.png"


def box(ax, x, y, w, h, text, fc="#E8F1FB", ec="#2B5B84"):
    p = FancyBboxPatch((x, y), w, h, boxstyle="round,pad=0.02,rounding_size=0.02", linewidth=1.2, edgecolor=ec, facecolor=fc)
    ax.add_patch(p)
    ax.text(x + w/2, y + h/2, text, ha="center", va="center", fontsize=8.5, wrap=True)


def arrow(ax, x1,y1,x2,y2, text=None):
    ax.annotate("", xy=(x2,y2), xytext=(x1,y1), arrowprops=dict(arrowstyle="->", lw=1.2, color="#333"))
    if text:
        ax.text((x1+x2)/2, (y1+y2)/2 + 0.02, text, ha="center", va="bottom", fontsize=7, color="#333")


def main():
    fig, ax = plt.subplots(figsize=(16, 9), dpi=300)
    ax.set_xlim(0, 1)
    ax.set_ylim(0, 1)
    ax.axis('off')
    ax.set_title("OLION — Arsitektur Data Engineering UTS (Medallion + Kafka + DWH + Dashboard + ML)", fontsize=14, fontweight='bold', pad=12)

    # Node labels
    ax.text(0.17, 0.97, "Node 1 (Operational / Person 1)", ha="center", fontsize=10, fontweight='bold')
    ax.text(0.52, 0.97, "Node 2 (Data Platform / Person 2)", ha="center", fontsize=10, fontweight='bold')
    ax.text(0.86, 0.97, "Node 3 (Serving & ML / Person 3)", ha="center", fontsize=10, fontweight='bold')

    # Node 1
    box(ax, 0.03, 0.74, 0.28, 0.17, "OLION Microservices (Go)\nGateway / Auth / Discussion / Moderation\nOutbox Publisher", fc="#F5F9FF")
    box(ax, 0.03, 0.52, 0.13, 0.14, "PostgreSQL\nOperational DB\n(auth/discussion/moderation)")
    box(ax, 0.18, 0.52, 0.13, 0.14, "Kafka/Redpanda\nTopics:\nolion.domain.events.v1\nolion.system.logs.v1\nolion.cdc.audit.v1", fc="#FFF8E6")

    arrow(ax, 0.17, 0.74, 0.10, 0.66, "transaksi")
    arrow(ax, 0.17, 0.74, 0.24, 0.66, "events/logs")
    arrow(ax, 0.10, 0.52, 0.24, 0.52, "CDC/snapshot (opsional)")

    # Node 2 ingestion
    box(ax, 0.37, 0.76, 0.30, 0.14, "Ingestion (consumer group: olion-uts-bronze-loader)\n- domain events consumer\n- system logs consumer\n- CDC/snapshot loader", fc="#EEF9F1")
    arrow(ax, 0.31, 0.59, 0.37, 0.80, "Kafka consume")

    # Medallion
    box(ax, 0.37, 0.56, 0.09, 0.12, "Bronze (MinIO)\nraw JSONL/Parquet\n+ _ingested_at\n+ _source\n+ _batch_id", fc="#FFF3E0")
    box(ax, 0.48, 0.56, 0.09, 0.12, "Silver (MinIO)\nclean/typed\n dedup / valid enum\nmask actor_ref", fc="#E8F5E9")
    box(ax, 0.59, 0.56, 0.08, 0.12, "Gold (MinIO)\nstar schema +\nML features\n(Parquet)", fc="#E3F2FD")
    arrow(ax, 0.46, 0.62, 0.48, 0.62)
    arrow(ax, 0.57, 0.62, 0.59, 0.62)
    arrow(ax, 0.52, 0.76, 0.41, 0.68)
    arrow(ax, 0.52, 0.76, 0.52, 0.68)
    arrow(ax, 0.52, 0.76, 0.63, 0.68)

    # DQ and Airflow
    box(ax, 0.38, 0.38, 0.13, 0.11, "Data Quality Checks (5)\nnull, duplicate, range,\nreferential, freshness\n+ sabotage test", fc="#FDECEC")
    box(ax, 0.53, 0.38, 0.14, 0.11, "Airflow DAG (daily)\ningest>>silver>>dq>>gold>>dwh>>ml\nidempotent per dt", fc="#F3E8FF")
    box(ax, 0.69, 0.38, 0.10, 0.11, "PostgreSQL DWH\nschema gold\n(upsert/replace dt)", fc="#E8F1FB")
    box(ax, 0.69, 0.56, 0.10, 0.12, "ML Scoring (batch)\nIsolationForest\nml_actor_anomaly_scores", fc="#EAF7EA")

    arrow(ax, 0.52, 0.56, 0.45, 0.49, "validate")
    arrow(ax, 0.49, 0.44, 0.53, 0.44)
    arrow(ax, 0.60, 0.49, 0.63, 0.56)
    arrow(ax, 0.67, 0.44, 0.69, 0.44, "load")
    arrow(ax, 0.63, 0.56, 0.69, 0.60)

    # Node 3
    box(ax, 0.82, 0.68, 0.14, 0.12, "Dashboard Web (8501)\nStreamlit\n3 pertanyaan bisnis", fc="#FFF8E6")
    box(ax, 0.82, 0.50, 0.14, 0.12, "ML Anomaly UI (8502)\nStreamlit + IsolationForest\nreal-time scoring", fc="#EAF7EA")
    box(ax, 0.82, 0.34, 0.14, 0.10, "OLION Frontend (opsional)\nNext.js / Gateway API", fc="#F5F5F5")

    arrow(ax, 0.67, 0.62, 0.82, 0.74, "read Gold/DWH")
    arrow(ax, 0.79, 0.44, 0.82, 0.56, "features/scores")
    arrow(ax, 0.31, 0.78, 0.82, 0.39, "API (opsional)")

    # footer notes
    ax.text(0.02, 0.18, "Garis data utama: OLION event/log -> Kafka -> Bronze (raw+metadata) -> Silver (clean/dedup/mask/standardize) -> DQ gate -> Gold (star schema) -> DWH/Dashboard/ML.\nIdempotent per partisi dt=YYYY-MM-DD. DQ gagal => Gold tidak dibangun.", fontsize=8.5, va="top")
    ax.text(0.02, 0.08, "Keamanan: .env tidak di-commit, actor_ref di-hash di Silver/Gold, tidak menyimpan email/IP/teks sensitif, DuckDB pakai API read_parquet/binding parameter (tanpa SQL path interpolation).", fontsize=8.5, va="top")

    fig.tight_layout()
    fig.savefig(OUT, dpi=300, bbox_inches='tight')
    print(OUT)

if __name__ == '__main__':
    main()
