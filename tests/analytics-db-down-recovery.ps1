param([string]$EnvFile="$env:TEMP\olion-e2e.env",[string]$Workdir=(Get-Location).Path)
$ErrorActionPreference='Stop'
function Ok($n,$c){ if($c){Write-Host "PASS: $n"} else {throw "FAIL: $n"} }
Push-Location $Workdir
try {
  docker compose --env-file $EnvFile up -d | Out-Null
  Start-Sleep -Seconds 8
  $eventId=[guid]::NewGuid().ToString(); $aggId=[guid]::NewGuid().ToString()
  $evt=@{event_id=$eventId;event_type='discussion.created';schema_version=1;occurred_at='2026-12-02T00:59:32.779Z';producer='discussion-service';aggregate_type='discussion';aggregate_id=$aggId;actor_ref='act_ug4h2q5gztgedyqk6vqo7z6tpy';trace_id='367d0a1ed4e9e7b42f5748fab88b802d';payload=@{discussion_id=$aggId;pseudonym_id='01a23442-45ce-75bd-86f3-0996bbeb7127';category_id='0192f1a4-1111-7a00-8b00-000000000005';category_slug='budaya';mode='INFORMATIF';discipline='BEBAS';title_length=20;content_length=28}} | ConvertTo-Json -Depth 6 -Compress

  docker compose --env-file $EnvFile stop analytics-postgres | Out-Null
  Start-Sleep -Seconds 5
  $evt | docker compose --env-file $EnvFile exec -T redpanda rpk topic produce olion.domain.events.v1 | Out-Null
  Start-Sleep -Seconds 15
  $lag = docker compose --env-file $EnvFile exec -T redpanda rpk group describe olion-analytics-processor 2>&1 | Out-String
  Write-Host "LAG_DURING_DB_DOWN:"; Write-Host $lag
  $lagUp = $lag -match 'TOTAL-LAG\s+([1-9]\d*)'
  Ok "lag increases while analytics DB down (no ack/loss)" $lagUp

  docker compose --env-file $EnvFile up -d analytics-postgres analytics-migrate | Out-Null
  Start-Sleep -Seconds 20
  $ok=$false
  for($i=0;$i -lt 45;$i++){
    $c = docker compose --env-file $EnvFile exec -T analytics-postgres psql -U analytics_writer -d olion_analytics -t -A -c "SELECT COUNT(*) FROM processed_events WHERE event_id='$eventId'::uuid" 2>$null
    if($c -and $c.Trim() -eq '1'){ $ok=$true; break }
    Start-Sleep -Seconds 2
  }
  Ok "event processed after DB recovery" $ok
  $count = docker compose --env-file $EnvFile exec -T analytics-postgres psql -U analytics_writer -d olion_analytics -t -A -c "SELECT COUNT(*) FROM processed_events WHERE event_id='$eventId'::uuid"
  Ok "no double count after recovery" ($count.Trim() -eq '1')
  $lag2 = docker compose --env-file $EnvFile exec -T redpanda rpk group describe olion-analytics-processor 2>&1 | Out-String
  Write-Host "LAG_AFTER_RECOVERY:"; Write-Host $lag2
  Ok "consumer lag returns to 0" ($lag2 -match 'TOTAL-LAG\s+0')
  Write-Host "NOTE: when analytics DB is down, processor cannot persist pipeline_errors in same DB; recordLoadFailure fails and message is not acked (retry/block). This avoids loss but means DB-down load failure is not persisted as pipeline_error row until DB is available."
  Write-Host "ALL PASS"
} finally { Pop-Location }
