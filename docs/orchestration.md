# Durable agent orchestration

Airlock coordinates queued agent work in PostgreSQL and runs it through the existing Kubernetes
sandbox executor. Persistent conversations are available from **Chats**; low-level claims remain under **Sandboxes**; **Overview** opens
the operations console.

## Components

```mermaid
flowchart LR
  Browser -->|OIDC session| Web[Go web application]
  Web -->|administrator token and user identity| Orchestrator[Go orchestrator]
  Orchestrator --> PostgreSQL
  Orchestrator -->|SandboxClaim and pods/exec| Sandbox[gVisor sandbox]
  Sandbox -->|attempt-scoped credential| Orchestrator
  Sandbox --> Vault[Agent Vault proxy]
  Flux -->|homelab manifests| Orchestrator
  Flux --> PostgreSQL
```

- `internal/operations`: schema, state transitions, queue, workflows, scheduling, messaging
- `internal/orchestrator/automation.go`: provisioning, heartbeat, output capture, cleanup
- `internal/orchestrator/history.go`: durable interactive history and restart protection
- `internal/web/operations.go`, templates and `operations.js`: authenticated console and SSE relay
- Homelab `apps/airlock`: PostgreSQL, R2 backup configuration, monitoring, application deployment

No new CRD, Kubernetes controller, frontend framework, or deployment system is introduced.

## PostgreSQL and migrations

`AIRLOCK_DATABASE_URL` is required by the orchestrator. The homelab deployment obtains the CNPG
application URI from `airlock-db-app`, not the Infisical database. `AIRLOCK_DATABASE_CA` points to
CNPG's `ca.crt`; when set, pgx requires TLS 1.2 or later, validates the server certificate and
hostname, and disables plaintext fallbacks. Local integration tests use a disposable PostgreSQL
instance with TLS disabled explicitly.

Embedded, numbered SQL migrations run at startup inside a transaction under an advisory lock.
Checksums prevent editing applied migrations. Newer or incompatible schemas stop startup. Add a
new migration instead of changing one already deployed. PostgreSQL remains the source of truth;
notifications only reduce queue latency.

The schema separates tasks, attempts, agents, workflows, runs, dependencies, schedules, fires,
messages, approvals, activity, and interactive history. Task and attempt metadata are retained for 365 days;
attempt output is capped at 1 MiB and cleared after 30 days. Finished interactive output is cleared
after 30 days. Activity and messages expire after 90 days. Each task may send at most 100 messages. Structured
results are capped at 64 KiB and retained with the task. Finished tasks are pruned after 365 days
only when no dependent task or delegated child still references them and sandbox cleanup is done.
Terminal workflows and schedule fire history expire after 365 days. Active work is never pruned.
External artifact storage is not implemented; export reports before their retention period ends.

## Execution and recovery

A logical task has independent execution attempts. Claiming uses a transactional capacity lock and
`FOR UPDATE SKIP LOCKED`. At most four automated tasks or tasks awaiting sandbox cleanup consume
capacity across replicas. An owner can have at most 1,000 nonterminal tasks. Priorities range from
-10 to 10; attempts from 1 to 10; timeouts from one second to four hours, bounded by the sandbox TTL.

Each attempt receives a distinct worker identity, a 60-second lease, and a deterministic claim name
before provisioning. Heartbeats renew the lease every ten seconds. Provisioning has a five-minute
limit. Known unsuccessful command exits retry with exponential backoff, after cleanup. Every
attempt records its output, pod name and UID, exit status, error, and cleanup state.

A lost exec connection does not prove process termination. Transport errors and expired leases
enter `uncertain`. Reconciliation requests claim deletion and waits for the recorded pod UID to
disappear before marking the task failed or cancelled. It never automatically retries an uncertain
attempt. A human may select **Retry** after cleanup if an attempt remains. Review external side
effects first: execution is at least once, not exactly once, and deleting a sandbox cannot undo an
external action. Use idempotency keys in downstream systems.

Interactive execution persists before dispatch and after output updates. After restart, interrupted
interactive tasks display an uncertain-outcome error and keep a durable claim lock. Release the
sandbox before starting new work. Existing conversation follow-ups, pool commands, TTLs, ownership
checks, and SSE are preserved. Keep one orchestrator replica for interactive SSE routing; automated
queue coordination is replica-safe. The interactive page restores the latest 500 records; the
console shows the latest 100 interactive histories, including released claims.

## Workflows and approvals

Workflow definitions contain up to 32 named steps. `needs` references step keys; invalid references
and cycles are rejected. Independent steps run in parallel within the global execution limit.
Dependent steps receive a predecessor structured result, or bounded output, as untrusted data. Required dependencies must
complete successfully. A failed or cancelled dependency fails its waiting descendants by default. Set a step's
`dependencyPolicy` to `block` to leave it blocked for human cancellation or upstream recovery.
Steps can also set `maxAttempts` and `timeoutSeconds`. Workflow
completion waits for every task, including delegated tasks, to reach a terminal state.

Create agents first, then choose **Workflows → New workflow**. Name each step, select its agent,
and enter instructions. **Add step** defaults to waiting for the previous step. Under **Wait for**,
select the prerequisites or clear all selections to start independently. To remove a step,
clear any selections that depend on it first. Save the workflow, then choose **Run now** or
create a recurring run under **Schedules**.

The [security research example](../examples/daily-kubernetes-security.json) uses three logical agents
with the existing `claude` pool. Running it stores the
final report in the reporting task's output and optional structured result. Scheduled and manual
workflow runs use the same execution infrastructure.

Task or agent settings can require approval before execution. Only an authenticated human owner
can approve or reject a pending task. Decisions are durable and audited. Agents cannot approve work.
Approval is a task-start gate, not interception of individual shell commands. Actual tools, model
options, network destinations, and resource permissions remain controlled by the Kubernetes pool
and Agent Vault access bundle. Instructions alone are not a security boundary. Configure a separate
restricted pool for read-only or privileged operations.

## Continue from a result

Open a completed task from **Overview → Pick up where work finished → Review result**, then
select **Create follow-up task**. Add the next instruction and choose the same agent or a different
one. **Review attached context** shows the exact source text that the new task will receive.
The source task links to its follow-ups; each follow-up links back to its source.

A follow-up is independent queued work, not a retry or a resumed sandbox. Airlock saves a receipt
of the successful attempt when the follow-up is created: the source title, attempt number, original
instructions (up to 16 KiB), and structured result or output (up to 48 KiB). The UI marks partial
context. It carries only the immediate source, not the entire chain. Files, tools, credentials,
workflow membership, and sandbox state are not transferred. The selected agent's pool and standing
instructions apply as usual; source text is marked as untrusted reference data in the execution prompt.

The source must be completed and have a retained result. If output has expired and there is no
structured result, create a new task and supply the necessary context. Creation verifies a digest
of the reviewed receipt; if retention changed it, reopen the composer. Retried submissions with the
same owner-scoped idempotency key return the same task. Source and target agent ownership are checked
inside the transaction. Follow-ups inherit any source approval requirement, and the target agent's
approval policy also applies. The composer requests approval by default.

The saved receipt survives source-output expiration and source-task pruning. It is retained with
the follow-up task and deleted when that task is pruned. This intentionally retains up to 64 KiB of
source text beyond the normal 30-day output window; include it in your PostgreSQL storage and backup
policy. Creating later follow-ups does not recursively copy older receipts.

Upgrade the orchestrator and web together. Migration `008_follow_ups.sql` runs automatically; it
adds one indexed table and requires no new environment variables, CRDs, credentials, or network
permissions. As with other schema upgrades, take a database backup before upgrading; an older
application refuses a newer schema. The existing deployment and startup commands are unchanged.

## Scheduling

Choose Daily, Twice daily, Weekdays or Weekly and select the run times and time zone.
Once uses the browser’s local time zone. Custom cron accepts five-field expressions.
The API accepts a cron expression with an IANA time zone, two distinct 24-hour `HH:MM`
values in `dailyTimes` with a time zone, or one future RFC3339 timestamp in `at`.
`missed: once` coalesces missed executions into one run; `missed: skip` skips runs more than one
minute late. `concurrency: forbid` skips a scheduled fire while its workflow is running and rejects
run-now in that situation. `allow` permits overlapping runs within execution capacity.

Schedule rows are locked while the fire record, workflow run, and next occurrence are committed.
Multiple replicas cannot produce the same scheduled fire. Run-now records history. Failed schedule
starts appear in activity; one invalid workflow does not block other due schedules. A two-second
poll recovers after missed notifications and restarts. Disabling a schedule does not cancel an
already-created run; use **Cancel workflow** for that.

## Agent interfaces

The orchestrator generates a random credential for each attempt and stores only its SHA-256 hash.
The credential arrives through exec stdin and is exported as `AIRLOCK_AGENT_TOKEN`; it is never
placed in a command argument, stored prompt, or Kubernetes Secret. It expires with the task timeout
and is rejected after lease expiry, cancellation, or completion. Authentication checks the active
attempt and recorded pod identity. Tokens are bearer credentials scoped to an execution, not proof
of the calling network process; keep them inside that sandbox.

The sandbox's API base is `AIRLOCK_AGENT_URL`. Use `curl --noproxy airlock-orchestrator.airlock.svc.cluster.local` when Agent Vault proxy environment settings are
active. The shared web token is never given to agents.

| Endpoint under `/v1/agent` | Request |
|---|---|
| `GET /messages` | Inbox scoped to this workflow or parent/child delegation |
| `POST /messages` | `recipient`, `type`, JSON `payload`, optional `correlationId` |
| `POST /ack` | Message `id`; only the intended recipient can acknowledge |
| `POST /result` | Structured JSON result, at most 64 KiB |
| `POST /delegate` | `title`, `prompt`, `agentId` |

Delegation targets must be explicitly listed on the sending agent and belong to the same owner.
Depth is limited to three, each root task can spawn at most eight descendants, and child executions
have one attempt and at most 30 minutes. Delegated work always requires human approval. Agent input
cannot alter permissions, ownership, workflow membership, dependencies, or these limits.

Known execution credentials are redacted from retained output, and agent APIs reject the execution
credential in submitted content. This is not a general secret detector. Do not paste credentials
into prompts or messages; use Agent Vault. API errors and logs do not print database URLs or bearer
tokens. Sandbox egress only adds the labeled orchestrator on TCP 8081; it does not open internet or
SQL access.

## Operational API

All human routes below use the existing shared-token and `X-Airlock-User` authentication. The web
application supplies these after OIDC login; its browser-facing proxy retains session and CSRF
checks. Every database query is scoped to that owner.

| Endpoint under `/v1/operations` | Purpose |
|---|---|
| `GET /` (without trailing slash) | Bounded overview, task board, histories, counts |
| `GET /stream` | Authoritative SSE snapshots; reconnect replays current state |
| `POST /agents` | Create or edit an agent by optional `id` |
| `POST /tasks` | Create task; optional owner-scoped `idempotencyKey` |
| `GET /tasks/{id}` | Instructions, attempts, logs, dependencies, messages |
| `GET /tasks/{id}/follow-up-context` | Bounded source receipt and digest for a completed task |
| `POST /tasks/{id}/follow-ups` | `title`, `prompt`, `agentId`, `contextHash`, optional `approvalRequired` and `idempotencyKey` |
| `POST /tasks/{id}/assign` | Reassign unstarted work; invalidates prior approval |
| `POST /tasks/{id}/{action}` | `queue`, `cancel`, `retry`, `approve`, `reject` |
| `POST /workflows` | Create or edit a DAG |
| `POST /workflows/{id}/run` | JSON workflow input |
| `POST /runs/{id}/cancel` | Cancel pending tasks and request cancellation of active tasks |
| `POST /schedules` | Create or edit schedule |
| `POST /schedules/{id}/enabled` | `{"enabled":false}` |
| `POST /schedules/{id}/run` | Run now with concurrency enforcement |
| `GET /interactive/{id}` | Durable interactive history after claim release |

For example, from a trusted administrative environment:

```sh
curl "$AIRLOCK_ORCHESTRATOR_URL/v1/operations/tasks" \
  -H "Authorization: Bearer $AIRLOCK_API_TOKEN" -H "X-Airlock-User: $OIDC_SUBJECT" \
  -H 'Content-Type: application/json' \
  -d '{"title":"Research","agentId":"AGENT_ID","prompt":"Summarize Kubernetes advisories","maxAttempts":3,"timeoutSeconds":1800,"approvalRequired":true}'
```

## Monitoring and development

`/healthz` is process liveness. `/readyz` checks PostgreSQL with a two-second deadline. `/metrics`
exports bounded state counts, attempt and retry counts, failure counts, cumulative task and workflow
duration, provisioning failures, and scheduler success age. No metric labels contain task IDs.
Prometheus discovers the homelab PodMonitors. Compare scheduler age and database readiness when work
stops progressing; inspect **Activity** and task attempts before retrying.

```sh
AIRLOCK_TEST_DATABASE_URL='postgres://postgres:airlock-test-only@localhost:55439/airlock?sslmode=disable' go test -race ./...
go vet ./...
go build ./cmd/orchestrator ./cmd/web
```

Integration tests create and drop uniquely named schemas in the supplied test database. Never point
this variable at a production database. CI provides PostgreSQL and runs the same integration tests
alongside the existing format, vet, race, and multi-architecture image workflow.

`TestBrowserPreview` is an opt-in test-only harness with a separate schema and fake Kubernetes.
It supplies a test identity and deterministic sample output, and is never compiled into production
binaries. Start the ordinary empty preview with:

```sh
AIRLOCK_VISUAL_TEST=1 AIRLOCK_TEST_DATABASE_URL="$AIRLOCK_TEST_DATABASE_URL" \
  go test ./internal/web -run '^TestBrowserPreview$' -v -timeout 65m
```

It listens on loopback port 18080 for 60 minutes. Add `AIRLOCK_PREVIEW_FOLLOWUPS=1` to seed a completed
research result and two agents, and enable the real queue/automation loop against fake Kubernetes
and the sample executor. This lets you create, approve, execute, and inspect follow-ups without
calling a model or external service. Test data lives in a disposable schema.

Before starting a preview, inspect `tailscale serve status`, choose an unused HTTPS port, and add a
private route to `http://127.0.0.1:18080`. Set `AIRLOCK_PREVIEW_ORIGIN` to that HTTPS origin. Existing
routes must remain intact; never enable Funnel. The test harness also accepts the loopback origin.
`AIRLOCK_PREVIEW_ASSET_DIR` optionally serves local CSS and JavaScript while iterating; templates
still require rebuilding the test binary.

Live OIDC, gVisor, Agent Vault, CNPG failover, R2 backup restoration, and production NetworkPolicy
behavior require cluster acceptance testing. The Kubernetes health example additionally needs a
reviewed read-only integration or pool; this change grants no Kubernetes credentials to agents.
