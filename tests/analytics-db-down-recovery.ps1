param(
  [string]$EnvFile = "$env:TEMP\olion-e2e.env",
  [string]$Workdir = (Get-Location).Path
)

$ErrorActionPreference = 'Stop'

function Pass($name, $condition) {
  if (-not $condition) { throw "FAIL: $name" }
  Write-Host "PASS: $name"
}

function Compose {
  param([Parameter(ValueFromRemainingArguments = $true)][string[]]$ComposeArgs)
  & docker compose --env-file $EnvFile @ComposeArgs
  if ($LASTEXITCODE -ne 0) { throw "docker compose $($ComposeArgs -join ' ') failed" }
}

function QueryScalar($sql) {
  $value = (Compose exec -T analytics-postgres psql --username=analytics_writer --dbname=olion_analytics --tuples-only --no-align --command=$sql 2>$null)
  return ($value | Out-String).Trim()
}

function GroupLag {
  $text = (Compose exec -T redpanda rpk group describe olion-analytics-processor 2>&1 | Out-String)
  $match = [regex]::Match($text, 'TOTAL-LAG\s+([0-9]+)')
  if (-not $match.Success) { return -1 }
  return [int]$match.Groups[1].Value
}

Push-Location $Workdir
try {
  Write-Host '=== ensuring the local stack is running ==='
  Compose up --detach | Out-Null
  $dbReady = $false
  for ($i = 0; $i -lt 60; $i++) {
    $ping = (Compose exec -T analytics-postgres pg_isready --username=analytics_writer --dbname=olion_analytics 2>$null | Out-String)
    if ($ping -match 'accepting connections') { $dbReady = $true; break }
    Start-Sleep -Seconds 2
  }
  Pass 'analytics database is reachable before the fault' $dbReady

  $validId = [guid]::NewGuid().ToString()
  $aggregateId = [guid]::NewGuid().ToString()
  $invalidMarker = "not-a-json-event-$([guid]::NewGuid().ToString())"
  $now = [DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ss.fffZ')
  $validEvent = @{
    event_id       = $validId
    event_type     = 'discussion.created'
    schema_version = 1
    occurred_at    = $now
    producer       = 'discussion-service'
    aggregate_type = 'discussion'
    aggregate_id   = $aggregateId
    actor_ref      = 'act_ug4h2q5gztgedyqk6vqo7z6tpy'
    trace_id       = '367d0a1ed4e9e7b42f5748fab88b802d'
    payload        = @{
      discussion_id  = $aggregateId
      pseudonym_id   = '01a23442-45ce-75bd-86f3-0996bbeb7127'
      category_id    = '0192f1a4-1111-7a00-8b00-000000000005'
      category_slug  = 'budaya'
      mode           = 'INFORMATIF'
      discipline     = 'BEBAS'
      title_length   = 20
      content_length = 28
    }
  } | ConvertTo-Json -Depth 6 -Compress

  $errorsBefore = [int](QueryScalar 'SELECT COUNT(*) FROM pipeline_errors')
  $lagBefore = GroupLag
  Write-Host "valid_event_id=$validId"
  Write-Host "invalid_marker=$invalidMarker"
  Write-Host "pipeline_errors_before=$errorsBefore lag_before=$lagBefore"

  Write-Host '=== stopping analytics-postgres (target database unavailable) ==='
  Compose stop analytics-postgres | Out-Null
  Start-Sleep -Seconds 3

  Write-Host '=== producing one valid event and one invalid event while the DB is down ==='
  $validEvent | & docker compose --env-file $EnvFile exec -T redpanda rpk topic produce olion.domain.events.v1 | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'produce valid event failed' }
  $invalidMarker | & docker compose --env-file $EnvFile exec -T redpanda rpk topic produce olion.domain.events.v1 | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'produce invalid event failed' }

  $lagDuring = 0
  for ($i = 0; $i -lt 60; $i++) {
    $lagDuring = GroupLag
    if ($lagDuring -ge 2) { break }
    Start-Sleep -Seconds 1
  }
  Write-Host "lag_during_db_down=$lagDuring"
  Compose logs --no-color --tail=25 analytics-processor | Write-Host
  Pass 'consumer lag grows while the target DB is down (messages are not acked)' ($lagDuring -ge 2)

  Write-Host '=== restarting analytics-postgres and waiting for recovery ==='
  Compose start analytics-postgres | Out-Null
  $dbRecovered = $false
  for ($i = 0; $i -lt 60; $i++) {
    $ping = (Compose exec -T analytics-postgres pg_isready --username=analytics_writer --dbname=olion_analytics 2>$null | Out-String)
    if ($ping -match 'accepting connections') { $dbRecovered = $true; break }
    Start-Sleep -Seconds 2
  }
  Pass 'analytics database is reachable again' $dbRecovered

  $validProcessed = $false
  for ($i = 0; $i -lt 90; $i++) {
    $count = QueryScalar "SELECT COUNT(*) FROM processed_events WHERE event_id='$validId'::uuid"
    if ($count -eq '1') { $validProcessed = $true; break }
    Start-Sleep -Seconds 2
  }
  Pass 'valid event is processed after DB recovery' $validProcessed

  $errorsAfter = [int](QueryScalar 'SELECT COUNT(*) FROM pipeline_errors')
  $invalidPersisted = $false
  for ($i = 0; $i -lt 60; $i++) {
    $errorsAfter = [int](QueryScalar 'SELECT COUNT(*) FROM pipeline_errors')
    if ($errorsAfter -gt $errorsBefore) { $invalidPersisted = $true; break }
    Start-Sleep -Seconds 2
  }
  Write-Host "pipeline_errors_after=$errorsAfter"
  Pass 'invalid event is persisted as a pipeline error after DB recovery' $invalidPersisted

  $validCount = QueryScalar "SELECT COUNT(*) FROM processed_events WHERE event_id='$validId'::uuid"
  Pass 'valid event is stored exactly once (no duplicate after retry)' ($validCount -eq '1')

  $lagAfter = GroupLag
  for ($i = 0; $i -lt 30; $i++) {
    $lagAfter = GroupLag
    if ($lagAfter -eq 0) { break }
    Start-Sleep -Seconds 1
  }
  Write-Host "lag_after_recovery=$lagAfter"
  Pass 'consumer lag returns to zero after recovery' ($lagAfter -eq 0)

  # rpk exits after --num records but blocks when the topic holds fewer, so the
  # container's timeout utility bounds the scan. Long flags avoid PowerShell
  # interpreting short flags such as -o as common parameters.
  $dlq = (& docker compose --env-file $EnvFile exec -T redpanda sh -c "timeout 12 rpk topic consume olion.domain.events.dlq.v1 --offset=start --num=1000 --format '%v' 2>&1" | Out-String)
  Pass 'invalid event is present in the DLQ after recovery' ($dlq.Contains($invalidMarker))

  Write-Host '=== analytics processor log after recovery ==='
  Compose logs --no-color --tail=30 analytics-processor | Write-Host
  Write-Host 'NOTE: while analytics-postgres is down the processor cannot persist pipeline_errors in that same database; recordLoadFailure fails, the offset is not acknowledged, and the message is retried. This proves no-loss/retry behaviour. Pipeline-error persistence is proven above after the DB returns.'
  Write-Host 'ALL PASS'
}
catch {
  Write-Host "FAILURE: $($_.Exception.Message)" -ForegroundColor Red
  Write-Host '=== docker compose status ==='
  & docker compose --env-file $EnvFile ps 2>&1 | Write-Host
  Write-Host '=== analytics processor logs ==='
  & docker compose --env-file $EnvFile logs --no-color --tail=80 analytics-processor 2>&1 | Write-Host
  exit 1
}
finally {
  Pop-Location
}
