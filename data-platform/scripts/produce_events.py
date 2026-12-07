import json, os
from lakehouse import produce_sample_events
dt = os.getenv('PIPELINE_DATE','2026-12-05')
print(json.dumps(produce_sample_events(dt), indent=2))
