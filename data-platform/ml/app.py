"""OLION ML Anomaly Service + UI (IsolationForest on actor_behavior_features)."""
from __future__ import annotations
import os
from pathlib import Path
import duckdb
import pandas as pd
import plotly.express as px
import streamlit as st
from sklearn.ensemble import IsolationForest

st.set_page_config(page_title="OLION ML Anomaly Detection", layout="wide")
st.title("OLION — Service ML Deteksi Anomali Aktivitas (Bonus)")
st.caption("Model: IsolationForest (scikit-learn) pada fitur perilaku aktor dari Gold `actor_behavior_features`.")

PIPELINE_DATE = os.getenv("PIPELINE_DATE", "2026-12-05")
LOCAL_DATA_DIR = os.getenv("LOCAL_DATA_DIR", "/app/.lake")
DWH_HOST = os.getenv("DWH_HOST", "postgres-dwh")
DWH_PORT = os.getenv("DWH_PORT", "5432")
DWH_DB = os.getenv("DWH_DB", "olion_dwh")
DWH_USER = os.getenv("DWH_USER", "olion_dwh")
DWH_PASSWORD = os.getenv("DWH_PASSWORD", "olion_dwh")
DWH_SCHEMA = os.getenv("DWH_SCHEMA", "gold")
FEATURE_COLS = ["total_events","distinct_event_types","discussions_created","comments_created","votes_cast","reports_submitted","moderation_actions","logins"]


def load_features_from_lake(dt: str) -> pd.DataFrame:
    p = Path(LOCAL_DATA_DIR) / "gold" / "actor_behavior_features" / f"dt={dt}" / "part-000.parquet"
    if not p.exists():
        return pd.DataFrame()
    con = duckdb.connect()
    df = con.read_parquet(str(p)).df()
    con.close()
    return df


def load_features_from_dwh(dt: str) -> pd.DataFrame:
    import psycopg2
    try:
        conn = psycopg2.connect(host=DWH_HOST, port=DWH_PORT, dbname=DWH_DB, user=DWH_USER, password=DWH_PASSWORD)
        # parameterized query
        df = pd.read_sql_query(f'SELECT * FROM {DWH_SCHEMA}."actor_behavior_features" WHERE dt = %s', conn, params=(dt,))
        conn.close()
        return df
    except Exception:
        return pd.DataFrame()


def score(df: pd.DataFrame, contamination: float) -> tuple[pd.DataFrame, IsolationForest]:
    work = df.copy()
    for c in FEATURE_COLS:
        if c not in work.columns:
            work[c] = 0
    X = work[FEATURE_COLS].fillna(0).astype(float)
    model = IsolationForest(n_estimators=200, contamination=contamination, random_state=42)
    model.fit(X)
    # higher score = more anomalous for UI
    work["anomaly_score"] = (-model.score_samples(X))
    work["is_anomaly"] = (model.predict(X) == -1)
    work["risk_level"] = pd.cut(work["anomaly_score"], bins=[-1, 0.45, 0.55, 10], labels=["normal", "waspada", "anomali"])
    return work.sort_values(["is_anomaly", "anomaly_score"], ascending=False), model


with st.sidebar:
    st.header("Konfigurasi")
    dt = st.text_input("Tanggal partisi (dt)", PIPELINE_DATE)
    source = st.radio("Sumber fitur", ["Lake (MinIO/Parquet)", "Data Warehouse (PostgreSQL)"], index=0)
    contamination = st.slider("Contamination (proporsi anomali)", 0.05, 0.40, 0.20, 0.05)
    st.caption("Fitur: total_events, distinct_event_types, discussions_created, comments_created, votes_cast, reports_submitted, moderation_actions, logins")

features = load_features_from_dwh(dt) if source.startswith("Data Warehouse") else load_features_from_lake(dt)
if features.empty:
    st.error(f"Fitur actor_behavior_features untuk dt={dt} belum ditemukan. Jalankan pipeline/DAG dulu.")
    st.stop()

scored, model = score(features, contamination)

c1, c2, c3, c4 = st.columns(4)
c1.metric("Aktor (baris fitur)", len(scored))
c2.metric("Terdeteksi Anomali", int(scored["is_anomaly"].sum()))
c3.metric("Skor Anomali Maks", f"{scored['anomaly_score'].max():.4f}")
c4.metric("Rata-rata Total Event", f"{scored['total_events'].mean():.2f}")

st.subheader("Daftar aktor & skor anomali")
st.dataframe(scored[["dt","actor_ref","anomaly_score","is_anomaly","risk_level"] + FEATURE_COLS], use_container_width=True)

colA, colB = st.columns(2)
with colA:
    fig = px.scatter(scored, x="total_events", y="votes_cast", color="is_anomaly", size="comments_created", hover_data=["actor_ref","anomaly_score","risk_level"], title="Distribusi perilaku aktor (warna = anomali)")
    st.plotly_chart(fig, use_container_width=True)
with colB:
    fig2 = px.histogram(scored, x="anomaly_score", color="is_anomaly", nbins=20, title="Distribusi skor anomali")
    st.plotly_chart(fig2, use_container_width=True)

st.subheader("Simulasi prediksi real-time (manual input)")
st.caption("Masukkan fitur aktivitas aktor untuk mendapatkan skor anomali langsung dari model yang dilatih pada partisi Gold.")
with st.form("predict_form"):
    i1, i2, i3, i4 = st.columns(4)
    total_events = i1.number_input("total_events", min_value=0, value=3)
    distinct_event_types = i2.number_input("distinct_event_types", min_value=0, value=2)
    discussions_created = i3.number_input("discussions_created", min_value=0, value=0)
    comments_created = i4.number_input("comments_created", min_value=0, value=1)
    j1, j2, j3, j4 = st.columns(4)
    votes_cast = j1.number_input("votes_cast", min_value=0, value=1)
    reports_submitted = j2.number_input("reports_submitted", min_value=0, value=0)
    moderation_actions = j3.number_input("moderation_actions", min_value=0, value=0)
    logins = j4.number_input("logins", min_value=0, value=0)
    submitted = st.form_submit_button("Prediksi Anomali")

if submitted:
    sample = pd.DataFrame([{ 
        "total_events": total_events,
        "distinct_event_types": distinct_event_types,
        "discussions_created": discussions_created,
        "comments_created": comments_created,
        "votes_cast": votes_cast,
        "reports_submitted": reports_submitted,
        "moderation_actions": moderation_actions,
        "logins": logins,
    }])
    pred_score = float(-model.score_samples(sample[FEATURE_COLS])[0])
    pred_flag = int(model.predict(sample[FEATURE_COLS])[0] == -1)
    label = "ANOMALI" if pred_flag else "NORMAL"
    st.success(f"Hasil prediksi: **{label}** | anomaly_score={pred_score:.6f}")
    st.json({"input": sample.to_dict(orient='records')[0], "anomaly_score": pred_score, "is_anomaly": bool(pred_flag)})

st.divider()
st.caption("Catatan: model bersifat demo batch untuk mendeteksi pola aktivitas tidak wajar (spam/vote burst) dari fitur agregat Gold. Tidak menggunakan data PII; actor_ref telah di-mask/hash pada layer Silver/Gold.")
