import json, os
from lakehouse import query_gold, run_gold
dt = os.getenv('PIPELINE_DATE','2026-12-05')
d1,m1 = query_gold(dt)
run_gold(dt)
d2,m2 = query_gold(dt)
def norm(df): return df.sort_values(list(df.columns)).reset_index(drop=True)
same_daily = norm(d1).equals(norm(d2))
same_mod = norm(m1).equals(norm(m2))
res = {'dt':dt,'same_daily_activity_summary':same_daily,'same_moderation_summary':same_mod,
       'daily_run1':d1.to_dict('records'),'daily_run2':d2.to_dict('records'),
       'moderation_run1':m1.to_dict('records'),'moderation_run2':m2.to_dict('records')}
print(json.dumps(res, indent=2, default=str))
print('IDENTICAL=', same_daily and same_mod)
