"""OLION UTS Dashboard - reads Gold (MinIO/local lake parquet via DuckDB; optional DWH)."""
from __future__ import annotations
import os
from pathlib import Path
import duckdb
import pandas as pd
import plotly.express as px
import streamlit as st

st.set_page_config(page_title="OLION Data Engineering Dashboard", layout="wide")
st.title("OLION — Dashboard Analitik Data Platform (UTS Data Engineering)")
st.caption("Sumber: Gold layer (MinIO/Lakehouse) & PostgreSQL DWH. Pipeline: Kafka -> Bronze -> Silver -> DQ -> Gold.")

PIPELINE_DATE = os.getenv("PIPELINE_DATE", "2026-12-05")
LOCAL_DATA_DIR = os.getenv("LOCAL_DATA_DIR", "/app/.lake")
DWH_HOST = os.getenv("DWH_HOST", "postgres-dwh")
DWH_PORT = os.getenv("DWH_PORT", "5432")
DWH_DB = os.getenv("DWH_DB", "olion_dwh")
DWH_USER = os.getenv("DWH_USER", "olion_dwh")
DWH_PASSWORD = os.getenv("DWH_PASSWORD", "olion_dwh")
DWH_SCHEMA = os.getenv("DWH_SCHEMA", "gold")

GOLD_TABLES = [
    "dim_category", "dim_event_type", "fact_daily_activity",
    "fact_moderation_daily", "fact_service_health_audit", "actor_behavior_features",
]


def load_from_lake(dt: str) -> dict[str, pd.DataFrame]:
    out = {}
    root = Path(LOCAL_DATA_DIR)
    con = duckdb.connect()
    for t in GOLD_TABLES:
        p = root / "gold" / t / f"dt={dt}" / "part-000.parquet"
        if p.exists():
            out[t] = con.read_parquet(str(p)).df()
        else:
            out[t] = pd.DataFrame()
    con.close()
    return out


def load_from_dwh() -> dict[str, pd.DataFrame]:
    import psycopg2
    out = {}
    try:
        conn = psycopg2.connect(host=DWH_HOST, port=DWH_PORT, dbname=DWH_DB, user=DWH_USER, password=DWH_PASSWORD)
        for t in GOLD_TABLES:
            try:
                out[t] = pd.read_sql_query(f'SELECT * FROM {DWH_SCHEMA}."{t}"', conn)
            except Exception:
                out[t] = pd.DataFrame()
        conn.close()
    except Exception as e:
        st.warning(f"DWH belum tersedia ({e}). Menggunakan Gold dari lake.")
        return {}
    return out


with st.sidebar:
    st.header("Filter")
    dt = st.text_input("Tanggal partisi (dt)", PIPELINE_DATE)
    source = st.radio("Sumber data", ["Lake (MinIO/Parquet)", "Data Warehouse (PostgreSQL)"], index=0)
    st.markdown("---")
    st.write("**Topik Kafka:**")
    st.code("olion.domain.events.v1\nolion.system.logs.v1\nolion.cdc.audit.v1", language="text")
    st.write("**Gold grain (ringkas):**")
    st.caption("fact_daily_activity: 1 baris per tanggal x kategori")
    st.caption("fact_moderation_daily: 1 baris per tanggal x action x reason x target")
    st.caption("fact_service_health_audit: 1 baris per tanggal x service x level")

if source.startswith("Data Warehouse"):
    data = load_from_dwh()
    if not data:
        data = load_from_lake(dt)
else:
    data = load_from_lake(dt)

fact_daily = data.get("fact_daily_activity", pd.DataFrame())
fact_mod = data.get("fact_moderation_daily", pd.DataFrame())
fact_health = data.get("fact_service_health_audit", pd.DataFrame())
dim_cat = data.get("dim_category", pd.DataFrame())
actor_feat = data.get("actor_behavior_features", pd.DataFrame())

if fact_daily.empty and fact_mod.empty and fact_health.empty:
    st.error(f"Data Gold untuk dt={dt} belum ditemukan. Jalankan DAG Airflow / pipeline terlebih dahulu.")
    st.stop()

# KPI row
c1, c2, c3, c4, c5 = st.columns(5)
total_events = int(fact_daily["total_events"].sum()) if not fact_daily.empty else 0
new_users = int(fact_daily["new_users"].sum()) if not fact_daily.empty and "new_users" in fact_daily.columns else 0
discussions = int(fact_daily["discussions_created"].sum()) if not fact_daily.empty else 0
reports = int(fact_daily["reports_submitted"].sum()) if not fact_daily.empty else 0
errors = int(fact_health["error_count"].sum()) if not fact_health.empty else 0
c1.metric("Total Event", f"{total_events}")
c2.metric("User Baru", f"{new_users}")
c3.metric("Diskusi Baru", f"{discussions}")
c4.metric("Laporan Masuk", f"{reports}")
c5.metric("Error Log", f"{errors}")

st.divider()

# Q1
st.subheader("1) Tren volume aktivitas harian & kategori terpopuler")
st.caption("Pertanyaan bisnis: Bagaimana tren volume diskusi, komentar, vote, dan pengguna baru per hari serta kategori terpopuler?")
if not fact_daily.empty:
    q1 = fact_daily.copy()
    for col in ["discussions_created","comments_created","votes_cast","new_users","logins","reports_submitted"]:
        if col not in q1.columns: q1[col] = 0
    agg = q1.groupby("dt", as_index=False)[["discussions_created","comments_created","votes_cast","new_users","logins"]].sum()
    melt = agg.melt(id_vars=["dt"], var_name="metric", value_name="count")
    fig1 = px.bar(melt, x="dt", y="count", color="metric", barmode="group", title="Volume Aktivitas per Hari (dt)")
    st.plotly_chart(fig1, use_container_width=True)

    cat = q1[q1["category_slug"] != "__no_category__"].groupby("category_slug", as_index=False)[["discussions_created","comments_created","votes_cast","total_events"]].sum()
    if not cat.empty:
        cat = cat.sort_values("total_events", ascending=False)
        fig1b = px.bar(cat, x="category_slug", y=["discussions_created","comments_created","votes_cast"], barmode="stack", title="Kategori Terpopuler (berdasarkan aktivitas)")
        st.plotly_chart(fig1b, use_container_width=True)
    st.dataframe(q1, use_container_width=True)
else:
    st.info("fact_daily_activity kosong.")

# Q2
st.subheader("2) Efektivitas moderasi")
st.caption("Pertanyaan bisnis: Bagaimana efektivitas moderasi (laporan masuk vs ditindak/ditolak, rasio HIDE/UNHIDE, alasan pelanggaran terbanyak)?")
if not fact_mod.empty:
    q2 = fact_mod.copy()
    for col in ["reports_submitted","hide_actions","unhide_actions","resolve_actions","dismiss_actions","moderation_actions"]:
        if col not in q2.columns: q2[col] = 0
    totals = q2[["reports_submitted","hide_actions","unhide_actions","resolve_actions","dismiss_actions","moderation_actions"]].sum().reset_index()
    totals.columns = ["metric", "count"]
    fig2 = px.bar(totals, x="metric", y="count", title="Ringkasan Aksi Moderasi")
    st.plotly_chart(fig2, use_container_width=True)

    reason = q2.groupby("reason_code", as_index=False)[["reports_submitted","hide_actions","dismiss_actions","moderation_actions"]].sum()
    reason = reason.sort_values(["reports_submitted","moderation_actions"], ascending=False)
    fig2b = px.bar(reason, x="reason_code", y=["reports_submitted","hide_actions","dismiss_actions"], barmode="group", title="Alasan Laporan / Moderasi Terbanyak")
    st.plotly_chart(fig2b, use_container_width=True)

    hide = int(q2["hide_actions"].sum())
    unhide = int(q2["unhide_actions"].sum())
    ratio = (hide / unhide) if unhide > 0 else None
    m1, m2, m3 = st.columns(3)
    m1.metric("HIDE", hide)
    m2.metric("UNHIDE", unhide)
    m3.metric("Rasio HIDE/UNHIDE", f"{ratio:.2f}" if ratio is not None else "N/A (UNHIDE=0)")
    st.dataframe(q2, use_container_width=True)
else:
    st.info("fact_moderation_daily kosong.")

# Q3
st.subheader("3) Kesehatan layanan & audit aktivitas mencurigakan")
st.caption("Pertanyaan bisnis: Layanan microservice mana yang menghasilkan log error/latency tertinggi dan aktor mana yang menunjukkan pola aktivitas audit mencurigakan?")
if not fact_health.empty:
    q3 = fact_health.copy()
    svc = q3.groupby("service", as_index=False)[["log_count","error_count","warn_count","suspicious_actor_count","max_actor_event_count"]].sum()
    svc["avg_duration_ms"] = q3.groupby("service")["avg_duration_ms"].mean().values
    svc["p95_duration_ms"] = q3.groupby("service")["p95_duration_ms"].max().values
    svc = svc.sort_values(["error_count","p95_duration_ms"], ascending=False)
    fig3 = px.bar(svc, x="service", y=["error_count","warn_count"], barmode="group", title="Error/Warn per Service")
    st.plotly_chart(fig3, use_container_width=True)
    fig3b = px.bar(svc, x="service", y="p95_duration_ms", title="p95 Duration (ms) per Service")
    st.plotly_chart(fig3b, use_container_width=True)
    st.dataframe(svc, use_container_width=True)

if not actor_feat.empty:
    st.markdown("**Aktor dengan aktivitas tertinggi (basis audit/anomali):**")
    af = actor_feat.copy()
    af["risk_signal"] = af["total_events"] + af["votes_cast"]*2 + af["comments_created"]
    af = af.sort_values(["risk_signal","total_events"], ascending=False)
    st.dataframe(af.head(20), use_container_width=True)

st.divider()
st.caption("OLION UTS Data Engineering — Gold grain: fact_daily_activity (dt x category_slug), fact_moderation_daily (dt x action_type x reason_code x target_type), fact_service_health_audit (dt x service x level), actor_behavior_features (dt x actor_ref).")
