param(
  [string]$EnvFile = "$env:TEMP\olion-e2e.env",
  [string]$Workdir = (Get-Location).Path
)
$ErrorActionPreference = 'Stop'
function Assert-Equal($name,$actual,$expected){ if($actual -ne $expected){ throw "FAIL: $name expected=$expected actual=$actual" } else { Write-Host "PASS: $name" } }
function Assert-True($name,$cond){ if(-not $cond){ throw "FAIL: $name" } else { Write-Host "PASS: $name" } }

Push-Location $Workdir
try {
  docker compose --env-file $EnvFile up -d | Out-Null
  Start-Sleep -Seconds 5

  # valid event
  $eventId = [guid]::NewGuid().ToString()
  $aggId = [guid]::NewGuid().ToString()
  $evt = @{event_id=$eventId;event_type='discussion.created';schema_version=1;occurred_at='2026-12-02T00:59:32.779Z';producer='discussion-service';aggregate_type='discussion';aggregate_id=$aggId;actor_ref='act_ug4h2q5gztgedyqk6vqo7z6tpy';trace_id='367d0a1ed4e9e7b42f5748fab88b802d';payload=@{discussion_id=$aggId;pseudonym_id='01a23442-45ce-75bd-86f3-0996bbeb7127';category_id='0192f1a4-1111-7a00-8b00-000000000005';category_slug='budaya';mode='INFORMATIF';discipline='BEBAS';title_length=20;content_length=28}} | ConvertTo-Json -Depth 6 -Compress
  $evt | docker compose --env-file $EnvFile exec -T redpanda rpk topic produce olion.domain.events.v1 | Out-Null
  $ok=$false
  for($i=0;$i -lt 30;$i++){ $c = docker compose --env-file $EnvFile exec -T analytics-postgres psql -U analytics_writer -d olion_analytics -t -A -c "SELECT COUNT(*) FROM processed_events WHERE event_id='$eventId'::uuid"; if($c.Trim() -eq '1'){ $ok=$true; break }; Start-Sleep -Seconds 2 }
  Assert-True "valid event processed" $ok

  # duplicate
  $beforeMetric = docker compose --env-file $EnvFile exec -T analytics-postgres psql -U analytics_writer -d olion_analytics -t -A -c "SELECT discussions_created FROM daily_activity_metrics WHERE metric_date=DATE '2026-12-02'"
  $evt | docker compose --env-file $EnvFile exec -T redpanda rpk topic produce olion.domain.events.v1 | Out-Null
  Start-Sleep -Seconds 5
  $dupCount = docker compose --env-file $EnvFile exec -T analytics-postgres psql -U analytics_writer -d olion_analytics -t -A -c "SELECT COUNT(*) FROM processed_events WHERE event_id='$eventId'::uuid"
  Assert-Equal "duplicate event_id not double stored" $dupCount.Trim() '1'
  $afterMetric = docker compose --env-file $EnvFile exec -T analytics-postgres psql -U analytics_writer -d olion_analytics -t -A -c "SELECT discussions_created FROM daily_activity_metrics WHERE metric_date=DATE '2026-12-02'"
  Assert-Equal "duplicate not double counted" $afterMetric.Trim() $beforeMetric.Trim()

  # invalid
  $errBefore = [int](docker compose --env-file $EnvFile exec -T analytics-postgres psql -U analytics_writer -d olion_analytics -t -A -c "SELECT COUNT(*) FROM pipeline_errors").Trim()
  'not-a-json-event' | docker compose --env-file $EnvFile exec -T redpanda rpk topic produce olion.domain.events.v1 | Out-Null
  $ok=$false
  for($i=0;$i -lt 30;$i++){ $errAfter = [int](docker compose --env-file $EnvFile exec -T analytics-postgres psql -U analytics_writer -d olion_analytics -t -A -c "SELECT COUNT(*) FROM pipeline_errors").Trim(); if($errAfter -gt $errBefore){ $ok=$true; break }; Start-Sleep -Seconds 2 }
  Assert-True "invalid event creates pipeline error" $ok

  # DLQ
  $dlq = docker compose --env-file $EnvFile exec -T redpanda rpk topic consume olion.domain.events.dlq.v1 -n 1 -o start -n 1 --format '%v\n' 2>&1
  Assert-True "dlq has message" ($dlq -match 'PARSE_ERROR' -or $dlq -match 'dlq_id')

  # consumer lag recovery (check group)
  $lag = docker compose --env-file $EnvFile exec -T redpanda rpk group describe olion-analytics-processor 2>&1 | Out-String
  Assert-True "consumer group described" ($lag -match 'TOTAL-LAG')

  Write-Host "ALL PASS"
} finally { Pop-Location }
