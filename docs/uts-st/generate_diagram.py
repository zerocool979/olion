#!/usr/bin/env python3
"""Generate the 3-node OLION architecture diagram used in the UTS report.

Run from the repository root:
    python docs/uts-st/generate_diagram.py

Output: docs/uts-st/diagram_arkitektur_uts_3node.png (300 DPI).
Only matplotlib is required; no external service is contacted.
"""
from __future__ import annotations

from pathlib import Path

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.patches import FancyArrowPatch, FancyBboxPatch

OUT = Path(__file__).resolve().parent / "diagram_arkitektur_uts_3node.png"

COLORS = {
    "node1": ("#e8f0fe", "#1a56b8"),
    "node2": ("#e6f4ea", "#136b33"),
    "node3": ("#fef7e0", "#9a5800"),
    "browser": ("#f1f3f4", "#4a4f55"),
}


def box(ax, x, y, w, h, text, fc, ec, fs=8, bold=False, lw=1.4, rounding=1.2, z=2, align="center"):
    patch = FancyBboxPatch(
        (x, y), w, h,
        boxstyle=f"round,pad=0.35,rounding_size={rounding}",
        linewidth=lw, edgecolor=ec, facecolor=fc, zorder=z,
    )
    ax.add_patch(patch)
    ax.text(
        x + w / 2, y + h / 2, text,
        ha=align, va="center", fontsize=fs, color="#1b1f23",
        fontweight="bold" if bold else "normal", zorder=z + 1,
        linespacing=1.35, wrap=True,
    )
    return patch


def arrow(ax, start, end, color="#333333", lw=2.0, style="-|>", rad=0.0, ls="-", z=1):
    ax.add_patch(FancyArrowPatch(
        start, end, arrowstyle=style, mutation_scale=13,
        linewidth=lw, color=color, connectionstyle=f"arc3,rad={rad}",
        shrinkA=2, shrinkB=2, linestyle=ls, zorder=z,
    ))


def main() -> None:
    fig, ax = plt.subplots(figsize=(17, 9.5))
    ax.set_xlim(0, 170)
    ax.set_ylim(0, 95)
    ax.axis("off")
    fig.patch.set_facecolor("white")

    # --- Containers -------------------------------------------------------
    for name, x, w, title in [
        ("node3", 4, 48, "NODE 3 — Web  (Person 3)"),
        ("node1", 60, 46, "NODE 1 — Core API  (Person 1)"),
        ("node2", 118, 48, "NODE 2 — Kafka & Analytics  (Person 2)"),
    ]:
        fc, ec = COLORS[name]
        ax.add_patch(FancyBboxPatch(
            (x, 6), w, 66,
            boxstyle="round,pad=0.5,rounding_size=2.0",
            linewidth=2.0, edgecolor=ec, facecolor=fc, alpha=0.55, zorder=0,
        ))
        ax.text(x + w / 2, 68.6, title, ha="center", va="center",
                fontsize=10.5, fontweight="bold", color=ec, zorder=1)

    # Browser
    box(ax, 6, 80, 28, 10, "Browser pengguna\n(NODE 3 / LAN)", COLORS["browser"][0],
        COLORS["browser"][1], fs=8.5, bold=True)

    # --- NODE 3 -----------------------------------------------------------
    box(ax, 9, 44, 38, 15,
        "Next.js 15 — apps/web\nstandalone server.js\nHTTP :3000",
        "white", COLORS["node3"][1], fs=8)
    box(ax, 9, 26, 38, 12,
        "Client memanggil Gateway\nNEXT_PUBLIC_API_URL\n(fetch + cookie refresh)",
        "white", COLORS["node3"][1], fs=7.5)
    ax.text(28, 15, "Image node:22-alpine\noutput: standalone",
            ha="center", va="center", fontsize=7, color="#5f6368", style="italic")

    # --- NODE 1 -----------------------------------------------------------
    n1 = COLORS["node1"][1]
    box(ax, 64, 56, 38, 7.5, "API Gateway :8080", "white", n1, fs=8, bold=True)
    box(ax, 64, 44.5, 17, 7, "Auth :8081", "white", n1, fs=7.5)
    box(ax, 85, 44.5, 17, 7, "Discussion\n8082 / 8092", "white", n1, fs=7)
    box(ax, 64, 33.5, 17, 7, "Moderation :8083", "white", n1, fs=7)
    box(ax, 85, 33.5, 17, 7, "Outbox :8085", "white", n1, fs=7.5)
    box(ax, 64, 16, 38, 12,
        "PostgreSQL operasional\nauth · discussion\noutbox_events",
        "white", n1, fs=7.5)

    # internal: services -> ops pg, outbox -> ops pg
    arrow(ax, (83, 44.5), (83, 28), color=n1, lw=1.2)
    ax.text(84.2, 36.5, "SQL", fontsize=6.5, rotation=90, va="center", color=n1)
    arrow(ax, (85, 35.5), (81, 28), color=n1, lw=1.2, style="-|>", rad=-0.25)
    ax.text(76.5, 31.4, "poll / ack", fontsize=6.5, color=n1)

    # --- NODE 2 -----------------------------------------------------------
    n2 = COLORS["node2"][1]
    box(ax, 122, 54, 40, 10,
        "Redpanda — Kafka API :19092\ndomain.events.v1 · system.logs.v1\nDLQ *.dlq.v1",
        "white", n2, fs=7.5)
    box(ax, 122, 36, 18, 12,
        "Analytics\nProcessor\n(consumer)",
        "white", n2, fs=7.5, bold=True)
    box(ax, 144, 36, 18, 12,
        "Analytics API\n:8084\n/audit-trail\n/healthz",
        "white", n2, fs=7.2)
    box(ax, 122, 16, 40, 14,
        "Analytics PostgreSQL :5433\nraw_events · application_logs\nanalytics.audit_trail\nappend-only (trigger + REVOKE)",
        "white", n2, fs=7.2)

    arrow(ax, (131, 54), (131, 48), color=n2, lw=1.4)
    ax.text(132.3, 51, "consume", fontsize=6.5, rotation=90, va="center", color=n2)
    arrow(ax, (131, 36), (131, 30), color=n2, lw=1.4)
    ax.text(132.3, 33, "INSERT", fontsize=6.5, rotation=90, va="center", color=n2)
    arrow(ax, (153, 36), (153, 30), color=n2, lw=1.4, style="<|-|>")
    ax.text(154.3, 33, "SELECT", fontsize=6.5, rotation=90, va="center", color=n2)

    # --- Inter-node links --------------------------------------------------
    arrow(ax, (20, 80), (20, 72), color="#4a4f55", lw=2.2)
    ax.text(21.4, 76, "HTTP :3000", fontsize=8, va="center")

    arrow(ax, (34, 86), (78, 72.4), color="#1a56b8", lw=2.2, rad=0.12)
    ax.text(46, 81.5, "REST /api/v1 :8080  (CORS, JWT)", fontsize=8,
            ha="center", color="#1a56b8")

    # Dua kontrak antar-node digambar pada celah antar-container agar tidak
    # menimpa kotak service di dalam node.
    arrow(ax, (107.2, 57), (117.6, 57), color="#136b33", lw=2.4, style="<|-|>")
    ax.text(112.4, 59.4, "Kafka :19092", fontsize=7.5, ha="center", color="#136b33")
    ax.text(112.4, 54.4, "event", fontsize=6.5, ha="center", color="#136b33")

    arrow(ax, (107.2, 46), (117.6, 46), color="#9a5800", lw=2.2, style="<|-|>")
    ax.text(112.4, 48.4, "HTTP :8084", fontsize=7.5, ha="center", color="#9a5800")
    ax.text(112.4, 43.4, "analytics", fontsize=6.5, ha="center", color="#9a5800")

    ax.text(85, 3.0,
            "Panah antar-node hanya dua kontrak: Kafka (event) dan HTTP (query). "
            "Tidak ada service yang membuka koneksi langsung ke PostgreSQL node lain.",
            ha="center", va="center", fontsize=8, color="#3c4043")

    fig.tight_layout(pad=0.3)
    fig.savefig(OUT, dpi=300, facecolor="white", bbox_inches="tight")
    print(f"wrote {OUT}")


if __name__ == "__main__":
    main()
